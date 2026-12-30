// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

// Document references for plugin vet.
const (
	docVet    = "plugin-system-2026-11.md §14 (T0 Static); 08-profiles-roadmap-adrs.md:1256"
	docGo     = "plugin-system-2026-11.md §14 (bare go); 07-c4-plugin-sdk.md:37 (signals are boot's)"
	docListen = "ADR-062 decision 13"
	docDial   = "ADR-061 decision 38; ADR-062 decision 14"
	docWhen   = "07-c4-plugin-sdk.md section 3.5; ADR-065 decision 5"
)

// forbiddenCalls maps an import path to the selectors that may not be used.
// A "!" entry names the only permitted selector of the package. kernel.WithCommit
// gives a Plugin the hand-off that runs at every commit, which only sdk/plugin may
// give (ADR-034 G13). kernel.New makes a root with binding maps of its maker, on which plugin
// code provides any bound key to itself, and NewForTest one with none; boot makes the root of
// the process.
var forbiddenCalls = map[string][]string{
	"time":      {"Sleep"},
	"os/signal": {"Notify", "NotifyContext"},
	"os":        {"Setenv", "Exit"},
	"log":       {"Fatal", "Fatalf", "Fatalln"},
	"net/http":  {"DefaultServeMux", "Handle", "HandleFunc"},
	"github.com/prometheus/client_golang/prometheus":          {"DefaultRegisterer", "DefaultGatherer", "MustRegister", "Register", "Unregister"},
	"github.com/prometheus/client_golang/prometheus/promhttp": {"Handler"},
	"github.com/prometheus/client_golang/prometheus/promauto": {"!With"},
	"github.com/mutex-solutions/aiops-platform/sdk/kernel":    {"WithCommit", "New", "NewForTest"},
}

// listenFuncs are the functions that open a listening socket or bind a socket to an
// address, by import path, and listenMethods the methods that do, by the full name
// the type check gives them (ADR-062 decision 13). A listener is a way into the
// process past the identities and authz checks of http-server (03-c3-kernel.md:109),
// so plugin code calls one only where listenAllow names its plugin.
var listenFuncs = map[string][]string{
	"net": {"Listen", "ListenPacket", "ListenTCP", "ListenUDP", "ListenIP", "ListenUnix", "ListenUnixgram",
		"ListenMulticastUDP", "FileListener", "FilePacketConn"},
	"crypto/tls":        {"Listen"},
	"net/http":          {"ListenAndServe", "ListenAndServeTLS"},
	"net/http/httptest": {"NewServer", "NewTLSServer", "NewUnstartedServer"},
	// A raw syscall can be bind(2) or listen(2), named by a constant or a number.
	"syscall":               {"Listen", "Bind", "Syscall", "Syscall6", "RawSyscall", "RawSyscall6"},
	"golang.org/x/sys/unix": {"Listen", "Bind", "Syscall", "Syscall6", "RawSyscall", "RawSyscall6"},
}

var listenMethods = map[string]bool{
	"(*net.ListenConfig).Listen": true, "(*net.ListenConfig).ListenPacket": true,
	"(*net/http.Server).ListenAndServe": true, "(*net/http.Server).ListenAndServeTLS": true,
	"(*net/http/httptest.Server).Start": true, "(*net/http/httptest.Server).StartTLS": true,
}

// listenerTypes are the types that have the listenMethods, as pointers: a call of a
// method of an interface or of a type parameter that one of them implements reaches
// that type's method, so it is refused as that method is.
var listenerTypes = sync.OnceValue(func() []types.Type {
	var out []types.Type
	for _, t := range [][2]string{{"net", "ListenConfig"}, {"net/http", "Server"}, {"net/http/httptest", "Server"}} {
		if p, err := stdImporter.Import(t[0]); err == nil {
			out = append(out, types.NewPointer(p.Scope().Lookup(t[1]).Type()))
		}
	}
	return out
})

// listenMethod returns the full name of the method of listenMethods that the selection
// s of fn reaches: fn itself, or for a method of an interface or a type parameter the
// method of a listener type that implements it; "" when it reaches none.
func listenMethod(s *types.Selection, fn *types.Func) string {
	if listenMethods[fn.FullName()] {
		return fn.FullName()
	}
	iface, ok := s.Recv().Underlying().(*types.Interface)
	if !ok {
		return ""
	}
	for _, t := range listenerTypes() {
		sel := types.NewMethodSet(t).Lookup(nil, fn.Name())
		if sel == nil {
			continue
		}
		if m := sel.Obj().(*types.Func); listenMethods[m.FullName()] && types.Implements(t, iface) {
			return m.FullName()
		}
	}
	return ""
}

// dialFuncs are the names that open a connection to an address or are an HTTP client, by
// import path; one that ends in * is every name that begins so. Plugin code reaches an
// address through the dialer key, whose provider refuses the ranges of its row, so it names
// one of these only where listenAllow names its plugin (ADR-061 decision 38). The type
// *http.Client is what dialer.Client returns and is no call. Vet reads names and not what a
// library does: a client that a library makes is for the review of its register entry.
var dialFuncs = map[string][]string{
	"net":                   {"Dial*"},
	"crypto/tls":            {"Dial*"},
	"net/http":              {"Client", "Transport", "DefaultClient", "DefaultTransport", "Get", "Head", "Post", "PostForm"},
	"net/http/httputil":     {"ReverseProxy", "NewSingleHostReverseProxy"},
	"net/smtp":              {"Dial", "SendMail"},
	"net/textproto":         {"Dial"},
	"net/rpc":               {"Dial*"},
	"net/rpc/jsonrpc":       {"Dial"},
	"log/syslog":            {"Dial", "New", "NewLogger"},
	"syscall":               {"Connect"},
	"golang.org/x/sys/unix": {"Connect"},
	// The two dials that the exceptions of the rule name: the database driver, and the kernel
	// side of the remote protocol (ADR-041 decision 45).
	"github.com/jackc/pgx/v5":          {"Connect", "ConnectConfig", "ConnectWithOptions"},
	"github.com/jackc/pgx/v5/pgconn":   {"Connect", "ConnectConfig", "ConnectWithOptions"},
	"github.com/jackc/pgx/v5/pgxpool":  {"New", "NewWithConfig"},
	modPath + "/sdk/remote/kernelside": {"Dial"},
}

// dials reports whether name of the package at path is one of dialFuncs.
func dials(path, name string) bool {
	return slices.ContainsFunc(dialFuncs[path], func(f string) bool {
		prefix, all := strings.CutSuffix(f, "*")
		return name == f || all && strings.HasPrefix(name, prefix)
	})
}

// listenAllow is the one list of ADR-062 decisions 13 and 14: each plugin id, under
// the reserved owner aiops that no third party carries (ADR-048 decision 14), with
// the listeners and the dials it may name, as "<import path>.<name>" or by a method's
// full name. Vet reads the id from the plugin.yaml of the plugin that holds the file, so a
// file with no manifest above it matches no entry. aiopsctl plugin check uses the
// same list through Module, in the package both share (ADR-060 decision 23).
var listenAllow = map[string][]string{
	// The provider of http, whose listeners are the way in that the identities and authz
	// checks stand on (ADR-064 decision 17; ADR-062 decision 21, note of 2026-12-22).
	"aiops/http-server": {"net.Listen"},
	// The provider of dialer, and the exceptions of the dial rule: endpoints that the operator
	// names in a row or a site file, none that a tenant supplies (ADR-062 decision 14, its
	// addition of 2026-12-23).
	"aiops/dialer-guarded": {"net.Dialer"},
	"aiops/sql-postgres":   {"github.com/jackc/pgx/v5/pgxpool.NewWithConfig"},
	"aiops/sql-platform":   {"github.com/jackc/pgx/v5/pgxpool.NewWithConfig"},
	"aiops/blob-s3":        {"net.Dialer", "net/http.Client", "net/http.Transport"},
	// The process harness-sidecar, at the address that sidecars names: a harness may not use dialer
	// (ADR-051 decision 10).
	"aiops/harness-external": {"net.Dialer", "net/http.Client", "net/http.Transport"},
	// The client of an OCI registry, and that of the plugin manager of the site, on the loopback of the
	// host and by its pinned certificate (ADR-067 decision 10).
	"aiops/operations": {"net.Dialer", "net/http.Client", "net/http.DefaultTransport", "net/http.Transport"},
	"aiops/remote":     {modPath + "/sdk/remote/kernelside.Dial"},
}

// barred reports whether the list refuses call, one of listenFuncs, listenMethods or
// dialFuncs, to the plugin id.
func barred(id, call string) bool { return !slices.Contains(listenAllow[id], call) }

// listenViolation reports a listener at where that the list does not allow id.
func listenViolation(where, call, id string) string {
	return fmt.Sprintf("%s: %s opens a listener or binds a socket, which the list of plugin vet does not allow %s (%s)", where, call, holder(id), docListen)
}

// holder names the plugin id in a report.
func holder(id string) string { return cmp.Or(id, "a directory with no plugin.yaml") }

// manifestID returns the id of the plugin that holds dir, a directory under root, the
// directory given to vet: the id of the plugin.yaml at the root of that plugin, which
// is root when it holds one and otherwise the directory under root that holds dir. It
// returns "" when that manifest is missing or does not read. A plugin.yaml further
// down names no plugin, so a directory of a plugin cannot claim another id.
func manifestID(dir, root string) string {
	b, err := os.ReadFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		rel, _ := filepath.Rel(root, dir)
		first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		b, err = os.ReadFile(filepath.Join(root, first, "plugin.yaml"))
	}
	var m struct{ ID string }
	if err != nil || yaml.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.ID
}

// goFuncs start an untracked goroutine like a bare go statement does. Plugin
// code may not call them; boot may, with an allow-go comment.
var goFuncs = map[string]string{"time": "AfterFunc", "context": "AfterFunc"}

// muxImports register handlers on http.DefaultServeMux in their init, so even a
// blank import serves them on any listener of the default mux.
var muxImports = map[string]bool{"net/http/pprof": true, "expvar": true}

// goMethods start an untracked goroutine too. Matching one needs the type of
// the receiver, so plugin code is type-checked per directory (vetMethods).
var goMethods = map[string]bool{"(*sync.WaitGroup).Go": true}

// serveHandler gives the handler argument of the functions that serve
// http.DefaultServeMux when that argument is nil.
var serveHandler = map[string]int{
	"net/http.Serve": 1, "net/http.ServeTLS": 1, "net/http.ListenAndServe": 1, "net/http.ListenAndServeTLS": 3,
	"net/http/fcgi.Serve": 1, "net/http/cgi.Serve": 0,
}

func isNil(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "nil" }

// stdOnly imports the standard library and fails any other path: plugin vet
// needs no type of the SDK or of a third party to find a goMethods call.
type stdOnly struct{ types.Importer }

func (s stdOnly) Import(p string) (*types.Package, error) {
	if !isStd(p) {
		return nil, fmt.Errorf("%s: not type-checked by plugin vet", p)
	}
	return s.Importer.Import(p)
}

var stdImporter = stdOnly{importer.Default()}

// Std is the go command whose export data plugin vet type-checks the standard library
// with: Go names its binary, "go" on PATH where empty, Env its environment, the
// process's where nil, and Dir where it runs. The builder passes its pinned toolchain
// with its own environment and scratch module (ADR-044 decisions 2 and 16), never what
// build.Default.GOROOT names, which is empty in a binary built with -trimpath.
type Std struct {
	Go  string
	Env []string
	Dir string
}

// importer returns an importer of the standard library from the export data that
// go list -export of s writes, each package listed once with its dependencies.
func (s Std) importer() types.Importer {
	exports := map[string]string{}
	return stdOnly{importer.ForCompiler(token.NewFileSet(), "gc", func(p string) (io.ReadCloser, error) {
		if _, ok := exports[p]; !ok {
			cmd := exec.Command(cmp.Or(s.Go, "go"), "list", "-export", "-deps", "-f", "{{.ImportPath}} {{.Export}}", p)
			cmd.Env, cmd.Dir = s.Env, s.Dir
			out, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("%s list -export %s: %w", cmd.Path, p, err)
			}
			for _, l := range strings.Split(string(out), "\n") {
				if path, file, ok := strings.Cut(l, " "); ok {
					exports[path] = file
				}
			}
		}
		if exports[p] == "" {
			return nil, fmt.Errorf("%s: no export data", p)
		}
		return os.Open(exports[p])
	})}
}

// treeImporter imports the standard library with std and the packages of the vetted
// tree, type-checked from their source, so that a WaitGroup reached through a type or a
// function of another package of the plugin has its type. An import path names a
// package of the tree when it holds "/<base of root>/"; what follows is its directory
// under root. Any other import fails, as with stdOnly.
type treeImporter struct {
	root string
	pkgs map[string]*types.Package
	std  types.Importer
}

func (t *treeImporter) Import(p string) (*types.Package, error) {
	_, rest, ok := strings.Cut(p, "/"+filepath.Base(t.root)+"/")
	if isStd(p) || !ok {
		return t.std.Import(p)
	}
	if pkg, ok := t.pkgs[p]; ok {
		return pkg, nil
	}
	dir := filepath.Join(t.root, filepath.FromSlash(rest))
	fset := token.NewFileSet()
	var files []*ast.File
	names, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, n := range names {
		if f, err := parser.ParseFile(fset, n, nil, parser.SkipObjectResolution); err == nil && !strings.HasSuffix(n, "_test.go") {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s: no Go files in %s", p, dir)
	}
	conf := types.Config{Importer: t, Error: func(error) {}}
	pkg, _ := conf.Check(p, fset, files, nil)
	t.pkgs[p] = pkg
	return pkg, nil
}

// vetMethods type-checks the files of one directory of the plugin id, given as path
// to report name, and reports each use of a goMethods method (untracked) and of a
// listenMethods method that the list does not allow id. Type errors are expected, as
// imports outside the standard library and the tree stay unresolved; they are
// ignored.
func vetMethods(files map[string]string, imp types.Importer, boot bool, id string) (vetResult, error) {
	var r vetResult
	fset := token.NewFileSet()
	var parsed []*ast.File
	byPath := map[string]*ast.File{}
	for p := range files {
		f, err := parser.ParseFile(fset, p, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return r, err
		}
		parsed, byPath[p] = append(parsed, f), f
	}
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	conf := types.Config{Importer: imp, Error: func(error) {}}
	_, _ = conf.Check("p", fset, parsed, info)
	for sel, s := range info.Selections {
		if sel.Sel.Name == "Apply" { // of a type of the tree: those of the SDK have none here
			pos := fset.PositionFor(sel.Pos(), false)
			r.others = append(r.others, fmt.Sprintf("%s:%d", files[pos.Filename], pos.Line))
		}
		fn, ok := s.Obj().(*types.Func)
		if !ok {
			continue
		}
		pos := fset.PositionFor(sel.Sel.Pos(), false)
		if goMethods[fn.FullName()] {
			r.untracked(fset, byPath[pos.Filename], files[pos.Filename], sel.Sel.Pos(), fn.FullName()+" starts an untracked goroutine", boot)
		}
		if m := listenMethod(s, fn); m != "" && barred(id, m) {
			r.violations = append(r.violations, listenViolation(fmt.Sprintf("%s:%d", files[pos.Filename], pos.Line), m, id))
		}
	}
	return r, nil
}

type vetResult struct {
	violations []string
	exemptions []string
	root       bool     // the file is in the package of the plugin, whose manifest is beside it
	specs      []string // where the file has a kernel.Plugin or a plugin.Spec outside Apply
	filled     []string // where the file sets the Apply of one outside its literal, and outside Apply
	others     []string // where an Apply is one of another type
	named      []string // where the file gives the type of one another name
	applied    []string // where one of specs has an Apply
	deps       []depUse
}

// depUse is a key that a call of kernel.Need, NeedWith, NeedKey or Want takes, "<import
// path>.<name>", or "" for one that the call does not name. in is "Spec" where it stands in the
// Inject of a literal of specs, "When" in the list of a When, and "" anywhere else, as in a
// child plugin. It is "Of" for the method of a key that reads it, called there or held.
type depUse struct{ where, call, key, text, in string }

// whenAllow is the list of the keys that a plugin takes in a When and lists nowhere: under ""
// those of durable, which any stateful plugin takes there to declare its kinds, and by plugin
// id the provider-bound keys that a first-party plugin runs without, since a Want of such a
// key is refused: those of the committer (ADR-065 decision 9), those of tenant-directory for
// http-server, whose listeners outlive it (ADR-066, the addition on P04), http for the route of
// audit-chain, on which every stateful row rests (ADR-066, the addition on P09), http and executors for
// the routes of change-hub, whose restart voids every open token and whose ledger the provider of
// executors needs (ADR-066, the addition on the routes of change-hub), and pii, without which the words of an
// executor stay in its log (ADR-066, the addition on why an executor refuses), and that of auth
// for identity-service-token, which refuses every token without it (ADR-068 decision 38).
// identity-oidc vouches for people with no listener, and takes http for the route that says how they sign in
// (ADR-071 decision 13).
// compliance keeps the findings and the score with no floor, and refuses a decision that nobody
// could sign (ADR-018 decision 17). chat takes harnesses for its questions alone, which wait where agent-runs
// is not (ADR-051 decision 5). casefile opens incidents while no agent, no ledger and no listener
// is there, and router says whose an incident is while no notice can leave (03-c3-kernel.md section
// 10, A16 and A24), and sends one while no action can be asked for (ADR-066, the addition on the notices of an incident). paging asks for a page while no listener is there (ADR-055, as built). context-pack says in its footer that nobody looked for a change where no ledger is
// (ADR-030 decision 29). plugin-index is a row of aiops-core,
// which no profile with a dialer has to list, and refuses to reach an index without one (ADR-067
// decision 4). plugin-manager is the other, and refuses a purge where nothing can approve it (ADR-067
// decisions 4 and 12). command-audit takes the dialer for audit export, beside audit verify, which needs none. content serves
// the texts of the bundles without the two, and says that it cannot read a repository (ADR-053 decision 41).
// stack-provisioning does its work while no notice can leave (ADR-068, the addition of 2026-12-29).
// web shows the rest of a page where no ticket, no change and no audit chain can be read and no agent runs (ADR-072
// decision 12). Trust says so where no manager is in the process (ADR-073 decision 24).
// plugin-manager and web take secretsAdmin for the operator's write of a secret, which they serve only where the key
// is provided, so the feature can be unavailable without disabling the whole row (ADR-073 decisions 15 and 16).
// operations needs the registry of
// agent compose in the composition of an agent host, which the launcher boots for it on a root
// of its own. The proxy, aiops/remote, takes what the manifest of its row names, which the gate
// judges under the plugin of that row, and so does the loader what the row states in inject. tenant-trees
// reads the process keys as the copy that asks for a bound view, whose inject has them, and never as
// itself. on-call-provider-external and harness-external wait for sidecars in the When that takes the bound view with the name of the
// process, as a copy waits for the key below each bound view that its Spec needs (ADR-055, the external provider as built).
var whenAllow = map[string][]string{
	"":                                {modPath + "/sdk/def/durable/v0.Key", modPath + "/sdk/def/durable/v0.PurgeKey"},
	"aiops/reload":                    {modPath + "/sdk/def/sql/v0.PlatformKey", modPath + "/sdk/def/audit/v0.Key"},
	"aiops/casefile":                  {modPath + "/sdk/def/harnesses/v0.Key", modPath + "/sdk/def/changes/v0.Key", modPath + "/sdk/def/http/v0.Key"},
	"aiops/compliance":                {modPath + "/sdk/def/approval/v0.Key"},
	"aiops/chat":                      {modPath + "/sdk/def/harnesses/v0.Key"},
	"aiops/context-pack":              {modPath + "/sdk/def/changes/v0.Key"},
	"aiops/identity-oidc":             {modPath + "/sdk/def/http/v0.Key"},
	"aiops/identity-service-token":    {modPath + "/sdk/def/tokens/v0.Key"},
	"aiops/http-server":               {modPath + "/sdk/def/tenants/v0.Key", modPath + "/sdk/def/tenants/v0.AuthzKey"},
	"aiops/audit-chain":               {modPath + "/sdk/def/http/v0.Key"},
	"aiops/change-hub":                {modPath + "/sdk/def/http/v0.Key", modPath + "/sdk/def/executors/v0.Key", modPath + "/sdk/def/pii/v0.Key"},
	"aiops/plugin-manager":            {modPath + "/sdk/def/dialer/v0.Key", modPath + "/sdk/def/approval/v0.Key", modPath + "/sdk/def/secrets/v0.AdminKey"},
	"aiops/annotator":                 {modPath + "/sdk/def/changes/v0.Key"},
	"aiops/router":                    {modPath + "/sdk/def/notifiers/v0.Key", modPath + "/sdk/def/executors/v0.Key"},
	"aiops/paging":                    {modPath + "/sdk/def/http/v0.Key"},
	"aiops/on-call-provider-external": {modPath + "/sdk/def/sidecars/v0.Key"},
	"aiops/harness-external":          {modPath + "/sdk/def/sidecars/v0.Key"},
	"aiops/tenant-trees":              {modPath + "/sdk/def/audit/v0.Key", modPath + "/sdk/def/blob/v0.Key", modPath + "/sdk/def/kv/v0.Key", modPath + "/sdk/def/secrets/v0.Key", modPath + "/sdk/def/sql/v0.Key"},
	"aiops/operations":                {modPath + "/sdk/def/fleettemplates/v0.Key"},
	"aiops/plugin-inventory":          {modPath + "/sdk/def/harnesses/v0.Key"},
	"aiops/plugin-index":              {modPath + "/sdk/def/dialer/v0.Key"},
	"aiops/command-audit":             {modPath + "/sdk/def/dialer/v0.Key"},
	"aiops/stack-provisioning":        {modPath + "/sdk/def/notifiers/v0.Key"},
	"aiops/web":                       {modPath + "/sdk/def/approval/v0.Key", modPath + "/sdk/def/changes/v0.Key", modPath + "/sdk/def/audit/v0.Key", modPath + "/sdk/def/harnesses/v0.Key", modPath + "/sdk/def/pluginmanager/v0.Key", modPath + "/sdk/def/secrets/v0.AdminKey"},
	"aiops/content":                   {modPath + "/sdk/def/dialer/v0.Key", modPath + "/sdk/def/secrets/v0.Key"},
}

// unlisted reports each key that the plugin id takes outside the Inject of its Spec, in a When
// or in a child plugin, and that this Inject does not list, but for whenAllow: its manifest does
// not say that it uses the key, and gate checks 7 and 8 judge what the manifest says. The Spec is
// the one literal of its kind in the package of the plugin outside Apply, so a second one there,
// which could be a child plugin, is reported too, and so is a value that gets its Apply later
// in any package, beside which the one literal would be a child plugin, and one with an Apply in a
// package below. A read of a key that none of these takes is reported as well: the kernel refuses it,
// but not in the tree of a tenant, whose copies also have the process key below each bound view. Vet
// reads names and no types, so a key that is put into a variable or handed to a function, and read
// there, is not seen: nothing in a name tells a key from what else a definition calls so.
func unlisted(id string, files []vetResult) []string {
	if id == "aiops/remote" || id == "aiops/loader" {
		return nil
	}
	allowed, out, specs := slices.Concat(whenAllow[""], whenAllow[id]), []string(nil), []string(nil)
	var others []string
	taken := map[string]bool{} // in a When or a child plugin, where each has a report of its own
	for _, f := range files {
		others = append(others, f.others...)
		for _, d := range f.deps {
			taken[d.key] = taken[d.key] || d.in != "Of"
		}
	}
	for _, f := range files {
		for _, what := range f.named {
			out = append(out, fmt.Sprintf("%s is another name of kernel.Plugin or plugin.Spec, under which vet does not know one; write the type itself (%s)", what, docWhen))
		}
		for _, where := range f.filled {
			if slices.Contains(others, where) {
				continue
			}
			out = append(out, fmt.Sprintf("%s: the Apply of a plugin is set outside its literal; write the Spec as one literal in the package of the plugin (%s)", where, docWhen))
		}
		if !f.root {
			for _, where := range f.applied {
				out = append(out, fmt.Sprintf("%s: a kernel.Plugin or plugin.Spec with an Apply stands below the package of the plugin; write the Spec there (%s)", where, docWhen))
			}
			continue
		}
		specs = append(specs, f.specs...)
		for _, d := range f.deps {
			if d.in == "Spec" {
				allowed = append(allowed, d.key)
			}
		}
	}
	for i := 1; i < len(specs); i++ {
		out = append(out, fmt.Sprintf("%s: a second kernel.Plugin or plugin.Spec beside that of the plugin; write a child plugin in the function that mounts it (%s)", specs[i], docWhen))
	}
	for _, f := range files {
		for _, d := range f.deps {
			if d.in == "Of" {
				if !slices.Contains(allowed, d.key) && !taken[d.key] {
					out = append(out, fmt.Sprintf("%s: %s.Of reads a key that Spec.Inject does not list (%s)", d.where, d.text, docWhen))
				}
				continue
			}
			what := d.call + " outside Spec.Inject takes"
			if d.in == "When" {
				what = "a When takes"
			}
			switch {
			case d.in == "Spec" && f.root || d.key != "" && slices.Contains(allowed, d.key):
			case d.key == "":
				out = append(out, fmt.Sprintf("%s: %s a key that vet cannot name; write kernel.Need(<definition>.Key) in the call (%s)", d.where, what, docWhen))
			default:
				out = append(out, fmt.Sprintf("%s: %s %s, which Spec.Inject does not list; list it with kernel.Want, or kernel.Need (%s)", d.where, what, d.text, docWhen))
			}
		}
	}
	return out
}

// generic returns e without its type arguments.
func generic(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.IndexExpr:
		return x.X
	case *ast.IndexListExpr:
		return x.X
	}
	return e
}

// depFunc reports whether e is kernel.Need, NeedWith, NeedKey or Want.
func depFunc(e ast.Expr, imports map[string]string) bool {
	sel, _ := generic(e).(*ast.SelectorExpr)
	if sel == nil {
		return false
	}
	pkg, _ := sel.X.(*ast.Ident)
	return pkg != nil && isKernel(imports[pkg.Name]) && slices.Contains([]string{"Need", "NeedWith", "NeedKey", "Want"}, sel.Sel.Name)
}

// bare returns e without brackets, and without the star of a pointer.
func bare(e ast.Expr) ast.Expr {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return bare(x.X)
	case *ast.StarExpr:
		return bare(x.X)
	}
	return e
}

// readDeps records each depUse of f and each literal of specs. The function that gets a
// *kernel.Context mounts what it makes, so a literal in its body is that of a child plugin, but
// for one that returns a plugin. A
// function of depFunc that is not called where it is named would take a key unseen.
func (r *vetResult) readDeps(f *ast.File, imports map[string]string, at func(token.Pos) string) {
	in, called := map[ast.Node]string{}, map[ast.Node]bool{}
	is := func(e ast.Expr, of func(string) bool, name string) bool {
		sel, _ := generic(e).(*ast.SelectorExpr)
		if sel == nil || sel.Sel.Name != name {
			return false
		}
		pkg, _ := sel.X.(*ast.Ident)
		return pkg != nil && of(imports[pkg.Name])
	}
	isSpec := func(e ast.Expr) bool { return is(bare(e), isKernel, "Plugin") || is(bare(e), isSDKPlugin, "Spec") }
	elided := map[ast.Expr]ast.Expr{} // the type of a literal that leaves it to the list around it
	fills := func(e ast.Expr) {
		if sel, ok := bare(e).(*ast.SelectorExpr); ok && sel.Sel.Name == "Apply" {
			r.filled = append(r.filled, at(sel.Pos()))
		}
	}
	var visit func(mounts bool) func(ast.Node) bool
	visit = func(mounts bool) func(ast.Node) bool {
		// body reads the body of a function in place of its caller where it gets a context.
		body := func(t *ast.FuncType, b *ast.BlockStmt) bool {
			if mounts || b == nil || !slices.ContainsFunc(t.Params.List, func(p *ast.Field) bool {
				star, _ := p.Type.(*ast.StarExpr)
				return star != nil && is(star.X, isKernel, "Context")
			}) || t.Results != nil && slices.ContainsFunc(t.Results.List, func(p *ast.Field) bool { return isSpec(p.Type) }) {
				return true
			}
			ast.Inspect(b, visit(true))
			return false
		}
		return func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				return body(x.Type, x.Body)
			case *ast.FuncLit:
				return body(x.Type, x.Body)
			case *ast.TypeSpec:
				if isSpec(x.Type) {
					r.named = append(r.named, at(x.Pos())+": "+x.Name.Name)
				}
			case *ast.CompositeLit:
				typ := cmp.Or(x.Type, elided[x])
				var elem ast.Expr
				switch l := bare(typ).(type) {
				case *ast.ArrayType:
					elem = l.Elt
				case *ast.MapType:
					elem = l.Value
				}
				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						e = kv.Value
					}
					elided[e] = elem
				}
				if mounts || len(x.Elts) == 0 || !isSpec(typ) {
					return true
				}
				r.specs = append(r.specs, at(x.Pos()))
				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Inject" {
							ast.Inspect(kv.Value, func(n ast.Node) bool { in[n] = "Spec"; return true })
						} else if ok && k.Name == "Apply" {
							r.applied = append(r.applied, at(x.Pos()))
						}
					}
				}
			case *ast.AssignStmt:
				for _, l := range x.Lhs {
					if !mounts {
						fills(l)
					}
				}
			case *ast.UnaryExpr:
				if x.Op == token.AND && !mounts {
					fills(x.X)
				}
			case *ast.CallExpr:
				fun, _ := generic(x.Fun).(*ast.SelectorExpr)
				if fun == nil {
					return true
				}
				if fun.Sel.Name == "When" && len(x.Args) == 2 { // of kernel.Context
					deps := []ast.Expr{x.Args[0]}
					if l, ok := x.Args[0].(*ast.CompositeLit); ok {
						deps = l.Elts
					}
					for _, d := range deps {
						in[d] = "When"
						if c, _ := d.(*ast.CallExpr); c != nil && depFunc(c.Fun, imports) {
							continue // read as a call, below
						}
						r.deps = append(r.deps, depUse{where: at(x.Pos()), in: "When"})
					}
				}
				if depFunc(fun, imports) {
					called[fun] = true
					u := depUse{where: at(x.Pos()), call: "kernel." + fun.Sel.Name, in: in[x]}
					if len(x.Args) > 0 {
						if arg, ok := x.Args[0].(*ast.SelectorExpr); ok {
							if pkg, ok := arg.X.(*ast.Ident); ok && imports[pkg.Name] != "" {
								u.key, u.text = imports[pkg.Name]+"."+arg.Sel.Name, pkg.Name+"."+arg.Sel.Name
							}
						}
					}
					r.deps = append(r.deps, u)
				}
			case *ast.SelectorExpr:
				if k, _ := bare(x.X).(*ast.SelectorExpr); k != nil && x.Sel.Name == "Of" && (strings.HasSuffix(k.Sel.Name, "Key") || k.Sel.Name == "Bound") {
					if pkg, _ := k.X.(*ast.Ident); pkg != nil && isDef(imports[pkg.Name]) {
						text := pkg.Name + "." + k.Sel.Name
						r.deps = append(r.deps, depUse{where: at(x.Pos()), key: imports[pkg.Name] + "." + k.Sel.Name, text: text, in: "Of"})
					}
				}
				if depFunc(x, imports) && !called[x] {
					r.violations = append(r.violations, fmt.Sprintf("%s: kernel.%s is used as a value; call it with the key (%s)", at(x.Pos()), x.Sel.Name, docWhen))
				}
			}
			return true
		}
	}
	ast.Inspect(f, visit(false))
}

// untracked records what starts a goroutine no fiber tracks, at pos of f (reported as
// rel). Plugin code may not; boot may with a //kernelcheck:allow-go <reason> comment on
// the line or the line above, which is counted as an exemption.
func (r *vetResult) untracked(fset *token.FileSet, f *ast.File, rel string, pos token.Pos, what string, boot bool) {
	line := fset.Position(pos).Line
	var reason string
	ok := false
	for _, at := range []int{line, line - 1} { // a comment on the line itself first
		for _, g := range f.Comments {
			if !ok && fset.Position(g.End()).Line == at {
				reason, ok = hasMarker(g, "kernelcheck:allow-go")
			}
		}
	}
	switch {
	case boot && ok && reason != "":
		r.exemptions = append(r.exemptions, fmt.Sprintf("%s:%d: allow-go: %s", rel, line, reason))
	case boot:
		r.violations = append(r.violations, fmt.Sprintf("%s:%d: %s; boot needs a //kernelcheck:allow-go <reason> comment (%s)", rel, line, what, docGo))
	default:
		r.violations = append(r.violations, fmt.Sprintf("%s:%d: %s; use the kernel's tracked goroutines (%s)", rel, line, what, docVet))
	}
}

func hasMarker(g *ast.CommentGroup, marker string) (string, bool) {
	if g == nil {
		return "", false
	}
	for _, c := range g.List {
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(c.Text, "//"), "/*"))
		if r, ok := strings.CutPrefix(t, marker); ok {
			return strings.TrimSpace(r), true
		}
	}
	return "", false
}

// allowedVarCall reports whether a package-level initializer is one of the
// permitted forms: kernel.Define, kernel.New*, plugin.Define of sdk/plugin,
// errors.New, fmt.Errorf, or any function of a definition package.
func allowedVarCall(e ast.Expr, imports map[string]string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := generic(call.Fun).(*ast.SelectorExpr) // kernel.NewKey[T](...)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	switch p := imports[id.Name]; {
	case p == "errors":
		return sel.Sel.Name == "New"
	case p == "fmt":
		return sel.Sel.Name == "Errorf"
	case isKernel(p):
		return sel.Sel.Name == "Define" || strings.HasPrefix(sel.Sel.Name, "New")
	case isSDKPlugin(p):
		return sel.Sel.Name == "Define"
	case isDef(p):
		return true
	}
	return false
}

// vetFile checks one non-test file of the plugin pluginID. boot relaxes the bare go
// rule to a //kernelcheck:allow-go comment, and allow names the forbidden calls,
// "<import path>.<name>", that the file may make.
func vetFile(p, rel string, boot bool, pluginID string, allow ...string) (vetResult, error) {
	var r vetResult
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, p, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return r, err
	}
	bad := func(pos token.Pos, msg, doc string) {
		r.violations = append(r.violations, fmt.Sprintf("%s:%d: %s (%s)", rel, fset.Position(pos).Line, msg, doc))
	}
	imports := map[string]string{}
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		dir, name := "", path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			dir, name = path[:i], path[i+1:]
		}
		if _, err := strconv.Atoi(strings.TrimPrefix(name, "v")); err == nil && dir != "" {
			name = dir[strings.LastIndex(dir, "/")+1:] // the package of .../pgx/v5 is pgx
		}
		if im.Name != nil {
			name = im.Name.Name
		}
		if name == "." {
			bad(im.Pos(), "dot import of "+path+"; plugin vet reads a call through its package name", docVet)
		}
		if muxImports[path] {
			bad(im.Pos(), "import of "+path+" registers handlers on http.DefaultServeMux", docVet)
		}
		imports[name] = path
	}
	// pkgOf returns the import path of the package that e names, if any.
	pkgOf := func(e ast.Expr) string {
		if id, ok := e.(*ast.Ident); ok {
			return imports[id.Name]
		}
		return ""
	}
	// isServer reports whether e names net/http's Server.
	isServer := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && pkgOf(sel.X) == "net/http" && sel.Sel.Name == "Server"
	}
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			if x.Recv == nil && x.Name.Name == "init" {
				bad(x.Pos(), "init function", docVet)
			}
		case *ast.GenDecl:
			if x.Tok != token.VAR {
				continue
			}
			for _, s := range x.Specs {
				vs := s.(*ast.ValueSpec)
				if vetVarOK(vs, imports) {
					continue
				}
				reason, ok := "", false
				for _, g := range []*ast.CommentGroup{x.Doc, vs.Doc, vs.Comment} {
					if t, found := hasMarker(g, "kernelcheck:allow-var"); found {
						reason, ok = t, true
					}
				}
				line := fset.Position(vs.Pos()).Line
				switch {
				case ok && reason != "":
					r.exemptions = append(r.exemptions, fmt.Sprintf("%s:%d: allow-var: %s", rel, line, reason))
				case ok:
					bad(vs.Pos(), "kernelcheck:allow-var needs a reason", docVet)
				default:
					bad(vs.Pos(), "package-level var "+vs.Names[0].Name+" is mutable state; allowed: Plugin = kernel.Define or plugin.Define, errors.New, fmt.Errorf, var _ I, definition constructors", docVet)
				}
			}
		}
	}
	r.readDeps(f, imports, func(pos token.Pos) string { return fmt.Sprintf("%s:%d", rel, fset.Position(pos).Line) })
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.StarExpr: // *http.Client, the client that dialer.Client returns, is no dial
			if sel, ok := x.X.(*ast.SelectorExpr); ok && pkgOf(sel.X) == "net/http" && sel.Sel.Name == "Client" {
				return false
			}
		case *ast.GoStmt:
			r.untracked(fset, f, rel, x.Pos(), "bare go statement", boot)
		case *ast.ValueSpec:
			// A zero http.Server has a nil Handler, so it serves http.DefaultServeMux.
			if len(x.Values) == 0 && isServer(x.Type) {
				bad(x.Pos(), fmt.Sprintf("a %s.Server declared without a value has no Handler and serves http.DefaultServeMux; build it with a literal that sets Handler", x.Type.(*ast.SelectorExpr).X.(*ast.Ident).Name), docVet)
			}
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			if !ok {
				return true
			}
			path := imports[id.Name]
			for _, name := range forbiddenCalls[path] {
				only, isOnly := strings.CutPrefix(name, "!")
				if (isOnly && x.Sel.Name != only) || (!isOnly && x.Sel.Name == name && !slices.Contains(allow, path+"."+name)) {
					bad(x.Pos(), fmt.Sprintf("%s.%s is forbidden", id.Name, x.Sel.Name), docVet)
					break
				}
			}
			if slices.Contains(listenFuncs[path], x.Sel.Name) && barred(pluginID, path+"."+x.Sel.Name) {
				r.violations = append(r.violations, listenViolation(fmt.Sprintf("%s:%d", rel, fset.Position(x.Pos()).Line), id.Name+"."+x.Sel.Name, pluginID))
			}
			if dials(path, x.Sel.Name) && barred(pluginID, path+"."+x.Sel.Name) {
				bad(x.Pos(), fmt.Sprintf("%s.%s dials or is an HTTP client, which the list of plugin vet does not allow %s; take the dialer key", id.Name, x.Sel.Name, holder(pluginID)), docDial)
			}
			if goFuncs[path] == x.Sel.Name {
				r.untracked(fset, f, rel, x.Pos(), fmt.Sprintf("%s.%s starts an untracked goroutine", id.Name, x.Sel.Name), boot)
			}
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "new" && len(x.Args) == 1 && isServer(x.Args[0]) {
				bad(x.Pos(), "new(http.Server) has no Handler and serves http.DefaultServeMux; build it with a literal that sets Handler", docVet)
			}
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if i, ok := serveHandler[pkgOf(sel.X)+"."+sel.Sel.Name]; ok && i < len(x.Args) && isNil(x.Args[i]) {
				bad(x.Pos(), fmt.Sprintf("%s.%s with a nil handler serves http.DefaultServeMux", sel.X.(*ast.Ident).Name, sel.Sel.Name), docVet)
			}
		case *ast.CompositeLit:
			// The rule is syntactic: a Server held in a struct field or embedded, a type
			// alias of it and a Handler set to a nil variable pass. http-server builds its
			// server in one literal, so the rule stands (ADR-059 decision 52, note of
			// 2026-12-22).
			sel, ok := x.Type.(*ast.SelectorExpr)
			if !ok || pkgOf(sel.X) != "net/http" || sel.Sel.Name != "Server" {
				return true
			}
			for _, e := range x.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok && !isNil(kv.Value) {
					if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Handler" {
						return true
					}
				}
			}
			bad(x.Pos(), sel.X.(*ast.Ident).Name+".Server without a Handler serves http.DefaultServeMux; set Handler in the literal", docVet)
		}
		return true
	})
	return r, nil
}

// vetVarOK reports whether the declaration needs no exemption.
func vetVarOK(vs *ast.ValueSpec, imports map[string]string) bool {
	if vs.Names[0].Name == "_" {
		return true // compile-time assertion, var _ I = ...
	}
	if len(vs.Values) == 0 {
		return false
	}
	for _, v := range vs.Values {
		if !allowedVarCall(v, imports) {
			return false
		}
	}
	return true
}

// PluginVet reads the non-test Go files under each dir and prints each exemption to w.
// A dir whose base name is boot gets the allow-go relaxation for every goroutine
// starter. A file belongs to the plugin whose root holds it (manifestID).
func PluginVet(w io.Writer, dirs []string) error {
	var res vetResult
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		boot := filepath.Base(dir) == "boot"
		_, err := os.Stat(filepath.Join(dir, "plugin.yaml"))
		whole := err == nil // dir is one plugin, and holds no others
		var allow []string
		if boot {
			allow = []string{modPath + "/sdk/kernel.New"}
		}
		byPlugin := map[string][]vetResult{}   // by the id and the directory of the plugin
		pkgs := map[string]map[string]string{} // directory -> file path -> report name
		err = walkGo(dir, "", func(p, rel string, test bool) error {
			if test {
				return nil
			}
			name := filepath.ToSlash(filepath.Join(dir, rel))
			id := manifestID(filepath.Dir(p), dir)
			r, err := vetFile(p, name, boot, id, allow...)
			first, rest, _ := strings.Cut(filepath.ToSlash(rel), "/")
			if whole {
				first, rest = "", filepath.ToSlash(rel)
			}
			r.root = !strings.Contains(rest, "/")
			byPlugin[id+"\n"+first] = append(byPlugin[id+"\n"+first], r)
			res.violations = append(res.violations, r.violations...)
			res.exemptions = append(res.exemptions, r.exemptions...)
			d := filepath.Dir(p)
			if pkgs[d] == nil {
				pkgs[d] = map[string]string{}
			}
			pkgs[d][p] = name
			return err
		})
		if err != nil {
			return err
		}
		if boot { // it is no plugin, and no gate judges it
			clear(byPlugin)
		}
		var others vetResult
		imp := &treeImporter{root: dir, pkgs: map[string]*types.Package{}, std: stdImporter}
		for d, files := range pkgs {
			r, err := vetMethods(files, imp, boot, manifestID(d, dir))
			if err != nil {
				return err
			}
			res.violations = append(res.violations, r.violations...)
			res.exemptions = append(res.exemptions, r.exemptions...)
			others.others = append(others.others, r.others...)
		}
		for of, files := range byPlugin {
			id, _, _ := strings.Cut(of, "\n")
			res.violations = append(res.violations, unlisted(id, append(files, others))...)
		}
	}
	sort.Strings(res.exemptions)
	for _, e := range res.exemptions {
		fmt.Fprintln(w, "exempt", e)
	}
	fmt.Fprintf(w, "pluginvet: %d exemption(s)\n", len(res.exemptions))
	if len(res.violations) > 0 {
		sort.Strings(res.violations)
		return fmt.Errorf("plugin vet violations:\n%s", strings.Join(res.violations, "\n"))
	}
	return nil
}
