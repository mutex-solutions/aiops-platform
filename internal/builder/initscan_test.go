// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

// fixtureEnv is the environment of the scan of testdata/inits, a module of its own that
// reaches nothing outside it.
func fixtureEnv() []string {
	return append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
}

// scan returns, by main package of testdata/inits/cmd, the findings in the functions of
// that package or of the module's fixture registries reached from its init.
func scan(t testing.TB) map[string][]Finding {
	t.Helper()
	fs, err := ScanInits(context.Background(), filepath.Join("testdata", "inits"), fixtureEnv(), "./cmd/...")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]Finding{}
	for _, f := range fs {
		main := strings.TrimPrefix(f.From, "example.test/inits/cmd/")
		out[main] = append(out[main], f)
	}
	return out
}

// The deny-list (ADR-044 decisions 11, 12, 24 and 25): per kind, a registration from
// init fails, in the main package or in the package that declares the registry; a
// registration reached through an interface method and one through a function value
// fail, on the call graph of vta, and so does one in a function that init hands on as a
// value, which the runtime may call (time.AfterFunc) or run as a coroutine
// (iter.Pull); a mux of its own is no default mux. The default mux and the default
// registry count however init reaches them: through an interface value, a method
// value, a variable that holds them, a parameter, or a factory of promauto; the
// default mux used after init does not, and gRPC's gzip compressor is a global codec.
// The exceptions table, keyed by package and version, admits gRPC's proto codec at its
// pin and gob's own registration, which fail without it (ADR-044 decision 21; ADR-020
// decision 27).
func TestInitDenyList(t *testing.T) {
	got := scan(t)
	const mux, reg = "a default-mux handler: net/http.DefaultServeMux in example.test/inits/cmd/", "a default-registry collector: github.com/prometheus/client_golang/prometheus.DefaultRegisterer in example.test/inits/cmd/"
	for main, want := range map[string]string{
		"sqldriver":   "a database/sql driver: database/sql.Register in example.test/inits/cmd/sqldriver.init#1",
		"mux":         "a default-mux handler: net/http.HandleFunc in example.test/inits/cmd/mux.init#1",
		"defaultmux":  mux + "defaultmux.init#1",
		"promauto":    "a default-registry collector: github.com/prometheus/client_golang/prometheus/promauto.NewCounter in example.test/inits/cmd/promauto.init",
		"iface":       "a database/sql driver: database/sql.Register in (example.test/inits/cmd/iface.viaMethod).do",
		"funcval":     "a database/sql driver: database/sql.Register in example.test/inits/cmd/funcval.viaValue",
		"afterfunc":   "a default-mux handler: net/http.HandleFunc in example.test/inits/cmd/afterfunc.init",
		"sqlafter":    "a database/sql driver: database/sql.Register in example.test/inits/cmd/sqlafter.register",
		"pull":        "a database/sql driver: database/sql.Register in example.test/inits/cmd/pull.init",
		"ifacemux":    mux + "ifacemux.init#1",
		"methodvalue": mux + "methodvalue.init",
		"aliasmux":    mux + "aliasmux.init",
		"parammux":    mux + "parammux.init#1",
		"aliasreg":    reg + "aliasreg.init",
		"promwith":    reg + "promwith.init",
		// ADR-044 decision 36: gRPC's gzip compressor registers itself from init, a
		// global codec that no exception names. The table holds RegisterCompressor
		// already, so the case is a guard (ADR-044 decision 37, note of 2026-11-30).
		"google.golang.org/grpc/encoding/gzip": "a global codec: google.golang.org/grpc/encoding.RegisterCompressor in google.golang.org/grpc/encoding/gzip.init",
	} {
		if !slices.ContainsFunc(got[main], func(f Finding) bool { return strings.HasPrefix(f.String(), want) }) {
			t.Errorf("%s: %v, want %q", main, got[main], want)
		}
	}
	if own := got["github.com/prometheus/client_golang/prometheus"]; len(own) != 1 || own[0].Call != "github.com/prometheus/client_golang/prometheus.MustRegister" {
		t.Errorf("the Prometheus client's own registration: %v", own)
	}
	for _, main := range []string{"clean", "gobown", "codec", "encoding/gob", "google.golang.org/grpc/encoding/proto"} {
		if len(got[main]) > 0 {
			t.Errorf("%s: %v", main, got[main])
		}
	}
	// An exception admits the call at the version it was reviewed at only: at another,
	// it needs a new review (owner, 2026-11-25).
	reviewed, moved := exceptions, []exception(nil)
	defer func() { exceptions = reviewed }()
	for _, x := range reviewed {
		x.version += "-another"
		moved = append(moved, x)
	}
	for name, table := range map[string][]exception{"without its exception": nil, "with its exception at another version": moved} {
		exceptions = table
		got = scan(t)
		for _, from := range []string{"encoding/gob", "google.golang.org/grpc/encoding/proto"} {
			if len(got[from]) != 1 {
				t.Errorf("%s %s: %v", from, name, got[from])
			}
		}
	}
}

// A server reaches the code of net/http that serves the default mux where it has no handler,
// and registers nothing, so that load is no finding, at any version of net/http and of
// golang.org/x/net. A load that init can register on is one (TestInitDenyList), and the
// whole program of cmd/aiops, which links http-server, holds none (TestGRPCNeedsTheTag).
func TestAServerIsNoDefaultMuxHandler(t *testing.T) {
	for _, fs := range scan(t) {
		for _, f := range fs {
			if f.Call == "net/http.DefaultServeMux" && !strings.Contains(f.In, "example.test/inits/") {
				t.Errorf("the default mux in the server's own code: %v", f)
			}
		}
	}
}

// A registration that an exception names at another version than the build links is
// reported with the version the exception was read at and the one the build links, since
// a site cannot raise gRPC, which carries the first-party wire (ADR-044 decisions 21, 36
// and 37). A registration that no exception names is reported without them.
func TestFindingNamesTheVersionReadAt(t *testing.T) {
	reviewed := exceptions
	defer func() { exceptions = reviewed }()
	exceptions = nil
	for _, x := range reviewed {
		if x.module == "google.golang.org/grpc" {
			x.version = "v1.82.0"
		}
		exceptions = append(exceptions, x)
	}
	got := scan(t)["google.golang.org/grpc/encoding/proto"]
	want := "; the exception names it at google.golang.org/grpc v1.82.0, the version it was read at, and this build links v1.82.1 (ADR-044 decisions 21 and 36)"
	if len(got) != 1 || !strings.HasSuffix(got[0].String(), want) {
		t.Errorf("the codec of a moved pin: %v, want a finding that ends with %q", got, want)
	}
	exceptions = nil
	if got := scan(t)["google.golang.org/grpc/encoding/proto"]; len(got) != 1 || strings.Contains(got[0].String(), "read at") {
		t.Errorf("the codec with no exception: %v", got)
	}
}

// Each exception holds the version it was reviewed at as a literal, so a bump of a pin,
// the toolchain's among them, leaves the row behind and the scan refuses the call again
// until a review moves the row (owner, 2026-11-25; ADR-044 decision 21). A row that
// names a constant, as ToolchainVersion, follows the pin unreviewed: the scan stamps the
// standard library with the same constant, so TestInitDenyList passes at any pin.
func TestExceptionsHoldReviewedVersions(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "initscan.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || vs.Names[0].Name != "exceptions" {
			return true
		}
		for _, e := range vs.Values[0].(*ast.CompositeLit).Elts {
			row := e.(*ast.CompositeLit).Elts
			if _, lit := row[2].(*ast.BasicLit); !lit {
				t.Errorf("the exception of %s holds its version as %s, not as the literal it was reviewed at", types.ExprString(row[0]), types.ExprString(row[2]))
			}
			rows++
		}
		return false
	})
	if rows != len(exceptions) {
		t.Errorf("read %d rows of exceptions in initscan.go, and the table holds %d", rows, len(exceptions))
	}
}

// A binary that links gRPC v1.82.1 fails on the default-mux kind without the tag
// grpcnotrace, through the init of golang.org/x/net/trace, and passes with it and the
// encoding/proto exception (ADR-044 decision 14; ADR-020 decision 27). It loads the
// whole program of cmd/aiops twice, so -short skips it.
func TestGRPCNeedsTheTag(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the program of cmd/aiops twice; the CI job builder runs it")
	}
	root, ctx := filepath.Join("..", ".."), context.Background()
	fs, err := ScanInits(ctx, root, append(os.Environ(), "GOFLAGS=-mod=readonly"), "./cmd/aiops")
	if err != nil || len(fs) > 0 {
		t.Fatalf("with the tag: %v, %v", err, fs)
	}
	defer func(f []string) { plugingen.BuildFlags = f }(plugingen.BuildFlags)
	plugingen.BuildFlags = nil
	fs, err = ScanInits(ctx, root, append(os.Environ(), "GOFLAGS=-mod=readonly"), "./cmd/aiops")
	if err != nil || !slices.ContainsFunc(fs, func(f Finding) bool { return f.From == tracePackage && f.Call == "net/http.HandleFunc" }) {
		t.Errorf("without the tag: %v, %v", err, fs)
	}
}
