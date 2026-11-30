package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The wire of the remote protocol in the register (ADR-054 decisions 26, 27, 35, 36 and
// 44), which lands in the commit that first imports gRPC or Protocol Buffers: the item of
// the exception gives the tokens grpc, protobuf and protocol-buffers the directories of
// the remote modules, of the proxy plugin, of the adapter generator and of the check
// runner, python/ and row 1 of 00 §2.1, and nowhere else, so a definition package, its
// fake and its suite and sdk/kernel hold neither (U1, U3). The entries grpc-go and
// protobuf-go list the two remote modules and the generator as importers, and a name
// that one entry alone carries stands in its importers only. U7 holds a build list of
// any module of the repository to each pin, which the contains of sigstore-go already
// does, so that case stands as a guard.
func TestRemoteWire(t *testing.T) {
	marks := expectfail.Set{
		"the token of the item in a definition package": "the register holds no entry of gRPC or Protocol Buffers before the first import of either (ADR-054 decision 26)",
		"the token of the item in a fake":               "the register holds no entry of gRPC or Protocol Buffers before the first import of either (ADR-054 decision 26)",
		"the token of the item in sdk/kernel":           "the register holds no entry of gRPC or Protocol Buffers before the first import of either (ADR-054 decision 26)",
		"a name of one entry outside its importers":     "the register holds no entry of gRPC or Protocol Buffers before the first import of either (ADR-054 decision 26)",
		"the two entries and their importers":           "the register holds no entry of gRPC or Protocol Buffers before the first import of either (ADR-054 decision 26)",
	}
	data, err := os.ReadFile(filepath.Join("..", "..", registerFile))
	if err != nil {
		t.Fatal(err)
	}
	r, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	finds := func(t testing.TB, key, text, want string) {
		t.Helper()
		bad := lint(r, []place{{key + ":1", key, text}})
		if !slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, want) }) {
			t.Errorf("%s holding %q: U1 and U3 find %q, want %q", key, text, bad, want)
		}
	}
	for _, tc := range []struct {
		name string
		body func(t testing.TB)
	}{
		{"the token of the item in a definition package", func(t testing.TB) {
			finds(t, "sdk/def/x/v0/x.go", "// the gRPC wire", `sdk/def/x/v0/x.go:1: U1: "grpc" is a name of the register entry grpc-go`)
			finds(t, "sdk/def/x/v0/x.proto", "// a protobuf message", `sdk/def/x/v0/x.proto:1: U1: "protobuf" is a name of the register entry protobuf-go`)
		}},
		{"the token of the item in a fake", func(t testing.TB) {
			finds(t, "sdk/def/x/v0/fake/fake.go", "// protocol-buffers", `U3: "protocol-buffers" is a name of the register entry protobuf-go`)
		}},
		{"the token of the item in sdk/kernel", func(t testing.TB) {
			finds(t, "sdk/kernel/x.go", "// over gRPC", `U1: "grpc" is a name of the register entry grpc-go`)
			finds(t, "boot/x.go", "// protobuf", `U1: "protobuf" is a name of the register entry protobuf-go`)
		}},
		{"a name of one entry outside its importers", func(t testing.TB) {
			finds(t, "sdk/plugin/x.go", "// grpc-go", `U1: "grpc-go" is a name of the register entry grpc-go`)
			finds(t, "loader/x.go", "// protoc-gen-go", `U1: "protoc-gen-go" is a name of the register entry protobuf-go`)
		}},
		{"the tokens in their places", func(t testing.TB) {
			for _, key := range []string{"sdk/remote/handshake/handshake.proto", "sdk/remotehost/doc.go", "plugins/remote/plugin.go",
				"tools/adaptergen/main.go", "internal/remotesuite/run.go", "python/aiops_sdk/serve.py", "00 §2.1 row 1"} {
				if bad := lint(r, []place{{key, key, "gRPC, protobuf and protocol-buffers"}}); len(bad) > 0 {
					t.Errorf("%s: %q", key, bad)
				}
			}
			for key, text := range map[string]string{"sdk/remote/handshake/handshake.pb.go": "grpc-go, protobuf-go and protoc-gen-go",
				"sdk/remotehost/host.go": "grpc-go and protobuf-go"} {
				if bad := lint(r, []place{{key, key, text}}); len(bad) > 0 {
					t.Errorf("%s: %q", key, bad)
				}
			}
		}},
		{"the two entries and their importers", func(t testing.TB) {
			for id, want := range map[string]entry{
				"grpc-go": {Names: []string{"grpc", "grpc-go"}, Form: "library", Behind: "none", Modules: []string{"google.golang.org/grpc"},
					Pin: "v1.82.1", Licence: "Apache-2.0", Verdict: "ok-with-conditions", Modes: []string{"link"}, Mark: "needs-approval"},
				"protobuf-go": {Names: []string{"protobuf", "protocol-buffers", "protobuf-go", "protoc-gen-go"}, Form: "library", Behind: "none",
					Modules: []string{"google.golang.org/protobuf"}, Pin: "v1.36.11", Licence: "BSD-3-Clause", Verdict: "ok", Modes: []string{"link", "tool"},
					Mark: "needs-approval"},
			} {
				i := slices.IndexFunc(r.Entries, func(e entry) bool { return e.ID == id })
				if i < 0 {
					t.Errorf("no entry %s", id)
					continue
				}
				e := r.Entries[i]
				got := entry{Names: e.Names, Form: e.Form, Behind: e.Behind, Modules: e.Modules, Pin: e.Pin, Licence: e.Licence, Verdict: e.Verdict,
					Modes: e.Modes, Mark: e.Mark}
				if !slices.Equal(got.Names, want.Names) || !slices.Equal(got.Modules, want.Modules) || !slices.Equal(got.Modes, want.Modes) ||
					got.Form != want.Form || got.Behind != want.Behind || got.Pin != want.Pin || got.Licence != want.Licence ||
					got.Verdict != want.Verdict || got.Mark != want.Mark || e.Default == nil || *e.Default {
					t.Errorf("the entry %s reads %+v, want %+v and default false", id, got, want)
				}
				for _, dir := range []string{"sdk/remote", "sdk/remotehost", "tools/adaptergen"} {
					if !slices.ContainsFunc(e.Importers, func(im importer) bool { return im.Dir == dir && !im.Tests && im.Decision != "" }) {
						t.Errorf("the entry %s lists no importer %s with its decision", id, dir)
					}
				}
			}
		}},
		{"a build that selects another version than the pin", func(t testing.TB) {
			in := inputs{graph: map[string]string{"google.golang.org/grpc": "v1.82.1", "google.golang.org/protobuf": "v1.36.11"},
				builds: map[string][]string{"google.golang.org/grpc": {"v1.82.1", "v1.81.0"}, "google.golang.org/protobuf": {"v1.36.11", "v1.36.6"}}}
			bad := check(r, in)
			for _, want := range []string{"google.golang.org/grpc: the build selects v1.81.0, the pin is v1.82.1",
				"google.golang.org/protobuf: the build selects v1.36.6, the pin is v1.36.11"} {
				if !slices.ContainsFunc(bad, func(b string) bool { return strings.HasPrefix(b, want) }) {
					t.Errorf("U7 finds %q, want %q", bad, want)
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { marks.Run(t, tc.name, tc.body) })
	}
}
