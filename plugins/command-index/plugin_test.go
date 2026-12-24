// SPDX-License-Identifier: Apache-2.0

package commandindex_test

import (
	"bytes"
	"cmp"
	"context"
	"flag"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-index"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// info is the document that the stub answers.
func info() operations.IndexInfo {
	return operations.IndexInfo{Name: "project", Serial: 7, Expires: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), Plugins: 3}
}

// stub provides operations: each method of an index records its request with no caller, and answers
// err; compose answers findings beside it.
type stub struct {
	operations.Operations
	findings []launch.Diagnostic
	err      error

	mu   sync.Mutex
	last any
}

func (s *stub) took(ctx context.Context, c operations.Caller, r any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last = r; c.Env == nil || c.Progress == nil {
		return fmt.Errorf("the request %+v holds no caller", r)
	}
	return cmp.Or(ctx.Err(), s.err)
}

func (s *stub) AddIndex(ctx context.Context, r operations.IndexRequest) (operations.Change, error) {
	c := r.Caller
	r.Caller = operations.Caller{}
	return operations.Change{Written: []string{r.Home + "/trust.yaml"}, Notes: []string{"restored"}, Outcome: operations.NotRunning}, s.took(ctx, c, r)
}

func (s *stub) ComposeIndex(ctx context.Context, r operations.ComposeIndexRequest) (operations.ComposedIndex, error) {
	c := r.Caller
	r.Caller = operations.Caller{}
	out := operations.ComposedIndex{Findings: s.findings, Index: info()}
	if !r.Check {
		out.Paths = []string{r.Out}
	}
	return out, s.took(ctx, c, r)
}

func (s *stub) SignIndex(ctx context.Context, r operations.SignIndexRequest) (operations.Written, error) {
	c := r.Caller
	r.Caller = operations.Caller{}
	return operations.Written{Paths: []string{r.Document + ".sigstore.json"}}, s.took(ctx, c, r)
}

func (s *stub) VerifyIndex(ctx context.Context, r operations.VerifyIndexRequest) (operations.IndexInfo, error) {
	c := r.Caller
	r.Caller = operations.Caller{}
	return info(), s.took(ctx, c, r)
}

// mountRow mounts s as the provider of operations and the row on a root of its own.
func mountRow(t *testing.T, s *stub) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/operations", Provides: []kernel.AnyKey{operations.Key},
		Apply: func(c *kernel.Context, _ any) error { return operations.Key.Provide(c, s) }}))
	return root, root.Plugin(row.Plugin, nil)
}

// MountCommands mounts the row on a root of its own for the obligations of commands,
// as step 5 of plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root, f := mountRow(t, &stub{findings: []launch.Diagnostic{{Check: "source", File: "plugins/acme/x.yaml", Text: "the entry states no source", Warning: true}}})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061
// decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decisions 30 and 88).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// dispatch runs argv on the row over s, in the working directory /work with the home /site.
func dispatch(t *testing.T, s *stub, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, s)
	rec, p := fake.New()
	rec.Dir, rec.Home = "/work", "/site"
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{Out: &o, Err: &e})
	return code, o.String(), e.String()
}

// Each command calls its method with every path resolved against the working directory, a URL and
// the word release as written, and the lists of its flags.
func TestCommandsMapToTheirRequests(t *testing.T) {
	const url = "https://plugins.example.org/index.json"
	for _, c := range []struct {
		argv     []string
		want     any
		out, err string
	}{
		{[]string{"index", "add", "project", url, "--key", "release", "--ids", "aiops/*,contrib/*"},
			operations.IndexRequest{Home: "/site", Name: "project", URL: url, KeyFile: operations.Release, IDs: []string{"aiops/*", "contrib/*"}},
			"", "restored\nwrote /site/trust.yaml\nnot-running\n"},
		{[]string{"index", "add", "acme", url, "--key", "./release", "--ids", "acme/*", "--require-attestations", "https://example.com/a,https://example.com/b"},
			operations.IndexRequest{Home: "/site", Name: "acme", URL: url, KeyFile: "/work/release", IDs: []string{"acme/*"}, RequireAttestations: []string{"https://example.com/a", "https://example.com/b"}},
			"", "restored\nwrote /site/trust.yaml\nnot-running\n"},
		{[]string{"index", "compose"}, operations.ComposeIndexRequest{Dir: "/work", Out: "/work/index.json"},
			"", "index project: serial 7, expires 2027-01-02T03:04:05Z, 3 plugins\nwrote /work/index.json\n"},
		{[]string{"index", "compose", "repo", "--check", "--previous", url, "--key", "index.pub", "--against", "0.2.0=new/dist.yaml", "--against", "0.1.0=/old/dist.yaml"},
			operations.ComposeIndexRequest{Dir: "/work/repo", Previous: url, Key: "/work/index.pub", Check: true,
				Against: []operations.IndexRelease{{Version: "0.2.0", Manifest: "/work/new/dist.yaml"}, {Version: "0.1.0", Manifest: "/old/dist.yaml"}}},
			"", "index project: serial 7, expires 2027-01-02T03:04:05Z, 3 plugins\n"},
		{[]string{"index", "compose", "--previous", "old.json", "--key", "release", "--out", "new.json"},
			operations.ComposeIndexRequest{Dir: "/work", Out: "/work/new.json", Previous: "/work/old.json", Key: operations.Release},
			"", "index project: serial 7, expires 2027-01-02T03:04:05Z, 3 plugins\nwrote /work/new.json\n"},
		{[]string{"index", "sign", "index.json", "--key", "release"}, operations.SignIndexRequest{Document: "/work/index.json", Key: "/work/release"},
			"", "wrote /work/index.json.sigstore.json\n"},
		{[]string{"index", "verify", url, "--key", "index.pub", "--name", "project"}, operations.VerifyIndexRequest{Document: url, Key: "/work/index.pub", Name: "project"},
			"index project: serial 7, expires 2027-01-02T03:04:05Z, 3 plugins\n", ""},
		{[]string{"index", "verify", "index.json", "--key", "release"}, operations.VerifyIndexRequest{Document: "/work/index.json", Key: operations.Release},
			"index project: serial 7, expires 2027-01-02T03:04:05Z, 3 plugins\n", ""},
	} {
		s := &stub{}
		code, out, errOut := dispatch(t, s, c.argv...)
		if code != 0 || out != c.out || errOut != c.err {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want stdout %q and stderr %q", c.argv, code, out, errOut, c.out, c.err)
		}
		if !reflect.DeepEqual(s.last, c.want) {
			t.Errorf("%q: request %+v, want %+v", c.argv, s.last, c.want)
		}
	}
}

// compose prints every finding on stdout, a warning as one, and what an entry holds as no terminal
// runs it; a refusal exits 1 with them and says of no document. A usage error exits 2.
func TestComposePrintsTheFindings(t *testing.T) {
	s := &stub{err: fmt.Errorf("%w: 1 findings refuse the index", operations.ErrRefused), findings: []launch.Diagnostic{
		{Check: "mark", File: "plugins/acme/x.yaml", Text: "the title \x1b[2K holds the mark", Warning: true},
		{Check: "path", File: "plugins/acme/y.yaml", Text: "the entry of acme/z is the file plugins/acme/z.yaml"}}}
	code, out, errOut := dispatch(t, s, "index", "compose")
	want := "\"warning: plugins/acme/x.yaml: mark: the title \\x1b[2K holds the mark\"\nplugins/acme/y.yaml: path: the entry of acme/z is the file plugins/acme/z.yaml\n"
	if code != 1 || out != want || !strings.Contains(errOut, "1 findings refuse the index") || strings.Contains(errOut, "serial") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, against := range []string{"dist.yaml", "=dist.yaml", "0.1.0="} {
		if code, _, errOut := dispatch(t, &stub{}, "index", "compose", "--against", against); code != 2 || !strings.Contains(errOut, "is not <version>=<dist.yaml>") {
			t.Errorf("--against %s: exit %d, %q", against, code, errOut)
		}
	}
	for err, want := range map[error]int{operations.ErrUsage: 2, operations.ErrRefused: 1} {
		if code, out, _ := dispatch(t, &stub{err: err}, "index", "verify", "index.json", "--key", "k.pub"); code != want || out != "" {
			t.Errorf("%v: exit %d, stdout %q; want %d", err, code, out, want)
		}
	}
}
