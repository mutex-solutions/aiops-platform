// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	templatesfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The operations row passes the operations definition's suite, as its fake does (T2,
// 07-c4-plugin-sdk.md §8.2; ADR-061 decision 18), on a home in a temporary directory
// that each case's Setup prepares as the files a writer leaves, with the launch fake's
// toolbox answering as the Setup says, and a registry inside the test that holds the
// images of the Setup.
func TestConformance(t *testing.T) { conformance.Run(t, MountOperations) }

// pendingFails marks the cases of operations 0.6 and 0.7 that the row does not pass yet,
// each with why (ADR-063 decision 29). It is empty: every case of 0.7 is in Run.
var pendingFails = expectfail.Set{}

// TestPendingConformance runs the cases of operations 0.6 apart from Run, which the
// statement of the row attests, until each passes and joins Run.
func TestPendingConformance(t *testing.T) {
	conformance.RunPending(t, func(t *testing.T, s conformance.Setup) conformance.Subject {
		pendingFails.Case(t)
		return MountOperations(t, s)
	})
}

// MountOperations mounts the operations row on a root of its own for the suite of operations, as step 5 of plugin
// check does.
func MountOperations(t *testing.T, s conformance.Setup) conformance.Subject {
	home := filepath.Join(t.TempDir(), "home")
	reg := ocitest.New(t, ocitest.Options{})
	for name, manifest := range s.Images {
		image(reg, name, "dist", manifest)
	}
	tools := &launchfake.Tools{}
	if len(s.Remote) > 0 {
		remote(t, s, home, reg)
	}
	if s.Result != nil || s.Process != "" || s.Purge != nil {
		serve(t, home, s, ops.Library{LockWait: cmp.Or(s.LockWait, time.Minute), Box: box{Tools: tools, s: s, t: t}})
	}
	if s.Interrupted {
		interrupted(t, home)
	}
	if s.Held != "" {
		hold(t, home, s.Held)
	}
	root := kerneltest.New(t)
	l, lp := launchfake.New()
	l.Box = box{Tools: tools, s: s, t: t}
	kerneltest.Mount(root, lp)
	f := root.Plugin(operations.Plugin, map[string]any{"lockWait": s.LockWait.String()})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := f.State(t.Context()); err != nil || st != kernel.Active {
		t.Fatalf("the operations row is %v, %v", st, err)
	}
	return conformance.Subject{Root: root, Provider: f, Home: home, Dir: t.TempDir(), Registry: reg.Host,
		Runtime: func(r conformance.Runtime) { *tools = runtime(r, s); tools.Images = images(home) }, Units: func() []string { return units(tools) }, Serve: indexServer(t), Attestation: attestationOf(reg),
		HomeFiles: func() string { return homeFiles(t, home, len(s.Settings) != 0) }}
}

// homeFiles observes even writes that do not change the Home report, without
// returning any file's content to the suite.
func homeFiles(t *testing.T, home string, settings bool) string {
	t.Helper()
	h := sha256.New()
	if err := filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if settings && path == filepath.Join(home, "write.lock") {
			return nil // the lock holder is written even when a plan is refused
		}
		mtime := info.ModTime().UnixNano()
		if settings && entry.IsDir() {
			mtime = 0 // ignore the transient preview under snapshot/
		}
		fmt.Fprintf(h, "%q %d %d\n", path, info.Mode(), mtime)
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%x\n", sha256.Sum256(b))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return string(h.Sum(nil))
}

// runtime is the launch fake's toolbox that answers as r: a kernel container in the
// no-network mode until its first attach, as on Docker, and the stop of every remote
// plugin of s, or the start of each unit that runs, failing where r says.
func runtime(r conformance.Runtime, s conformance.Setup) launchfake.Tools {
	fails := map[string]error{}
	for id := range s.Remote {
		if r.StopFails {
			fails["stop "+id] = fmt.Errorf("the stop of %s fails", id)
		}
		if r.RestartFails && slices.Contains(r.Running, id) {
			fails["start "+id] = fmt.Errorf("the start of %s fails", id)
		}
	}
	return launchfake.Tools{NoRuntime: r.None, Kernel: r.Kernel, FromNone: true, Running: r.Running, Systemd: r.Systemd, Fails: fails}
}

// images returns the image reference by digest that the fragment of each remote plugin
// id of home names, which the container of its unit runs.
func images(home string) map[string]string {
	refs := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(home, "remote", "units", "*", "*", "compose.yaml"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, l := range strings.Split(string(b), "\n") {
			if ref, ok := strings.CutPrefix(strings.TrimSpace(l), "image: "); ok {
				refs[filepath.Base(filepath.Dir(filepath.Dir(f)))+"/"+filepath.Base(filepath.Dir(f))] = ref
			}
		}
	}
	return refs
}

// units returns the calls of Unit of tools, each "<action> <plugin id>".
func units(tools *launchfake.Tools) []string {
	var out []string
	for _, c := range tools.Calls() {
		if u, ok := strings.CutPrefix(c, "Unit "); ok {
			out = append(out, u)
		}
	}
	return out
}

// image pushes an image to the repository name under tag, with its distribution
// manifest as a referrer with no bundle, as the builder leaves it (ADR-044 decision 1).
func image(reg *ocitest.Registry, name, tag string, manifest []byte) ocitest.Descriptor {
	img := reg.Artifact(name, tag, "application/vnd.example.image.v1", nil, ocitest.Layer{MediaType: "application/vnd.example.layer.v1", Data: []byte(name)})
	reg.Artifact(name, "", def.DistributionType, &img, ocitest.Layer{MediaType: def.DistributionLayer, Data: manifest})
	return img
}

// box is the launcher's toolbox of a case: Render answers the Rendered of the Setup for
// the profile, Shipped its shipped files, ReadManifest its manifest, Release a release
// that serves echoers, and the gate passes every clause; the suites are not carried, as in an aiopsctl built before
// they land, and the module zip answers a module of the plugin directory, as that of
// aiopsctl does.
type box struct {
	*launchfake.Tools // Unit, Image and Boot, as the subject's Runtime sets them
	s                 conformance.Setup
	t                 testing.TB
}

// DenyList answers no word: no case of the suite is about one.
func (box) DenyList(ctx context.Context) (launch.DenyList, error) {
	return launch.DenyList{}, ctx.Err()
}

// attestationOf reads from reg the digest of the bundle of a conformance attestation.
func attestationOf(reg *ocitest.Registry) func(spec string) string {
	return func(spec string) string {
		name, digest, _ := strings.Cut(strings.TrimPrefix(spec, "oci://"+reg.Host+"/"), "@")
		for _, d := range reg.Referrers(name, digest) {
			var m struct{ Layers []struct{ Digest string } }
			if b, ok := reg.Fetch(name, d.Digest); ok && d.Annotations["dev.sigstore.bundle.predicateType"] == def.AttestationType && json.Unmarshal(b, &m) == nil && len(m.Layers) == 1 {
				return m.Layers[0].Digest
			}
		}
		return ""
	}
}

// indexServer serves the documents of the suite and their signatures from disk, on the loopback.
func indexServer(t *testing.T) func(name, document string) string {
	var mu sync.Mutex
	files := map[string]string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		p, signature := strings.CutSuffix(q.URL.Path, ".sigstore.json")
		mu.Lock()
		file, ok := files[p]
		mu.Unlock()
		if !ok {
			http.NotFound(w, q)
			return
		}
		if signature {
			file += ".sigstore.json"
		}
		http.ServeFile(w, q, file)
	}))
	t.Cleanup(s.Close)
	return func(name, document string) string {
		mu.Lock()
		defer mu.Unlock()
		files["/"+name+".json"] = document
		return s.URL + "/" + name + ".json"
	}
}

// Build answers what the Setup says the builder built.
func (b box) Build(ctx context.Context, _ launch.BuildRequest) (launch.Built, error) {
	return b.s.Built, ctx.Err()
}

// Unit answers as the launch fake's Tools answer, with the manifest digest of the image
// that a container runs, which a container runtime reports beside its reference by
// digest: the digest of that reference.
func (b box) Unit(ctx context.Context, q launch.UnitRequest) (launch.UnitReport, error) {
	r, err := b.Tools.Unit(ctx, q)
	if c := r.Container; c != nil && c.Digest == "" {
		_, c.Digest, _ = strings.Cut(c.Image, "@")
	}
	return r, err
}

// Image answers as the launch fake's Tools answer, and where they build it writes the
// image of the plugin directory into the layout asked, as the build of the container
// runtime exports it: one image manifest with a config and one layer (ADR-047 decision
// 24).
func (b box) Image(ctx context.Context, q launch.ImageRequest) (launch.ImageLayout, error) {
	if _, err := b.Tools.Image(ctx, q); err != nil {
		return launch.ImageLayout{}, err
	}
	blobs := filepath.Join(q.Out, "blobs", "sha256")
	put := func(mediaType string, b []byte) string {
		d := ocitest.Digest(b)
		_ = os.WriteFile(filepath.Join(blobs, strings.TrimPrefix(d, "sha256:")), b, 0o644)
		return fmt.Sprintf(`{"mediaType":%q,"digest":%q,"size":%d}`, mediaType, d, len(b))
	}
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		return launch.ImageLayout{}, err
	}
	m := fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"config":%s,"layers":[%s]}`, ocitest.ManifestType,
		put("application/vnd.oci.image.config.v1+json", []byte(`{"architecture":"amd64","os":"linux"}`)),
		put("application/vnd.oci.image.layer.v1.tar+gzip", []byte("the layer of "+q.Dir)))
	index := fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"manifests":[%s]}`, ocitest.IndexType, put(ocitest.ManifestType, m))
	err := errors.Join(os.WriteFile(filepath.Join(q.Out, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644),
		os.WriteFile(filepath.Join(q.Out, "index.json"), index, 0o644))
	return launch.ImageLayout{Layout: q.Out, Digest: ocitest.Digest(m), Platform: "linux/amd64"}, errors.Join(err, ctx.Err())
}

func (box) Module(ctx context.Context, q launch.ModuleRequest) (launch.Module, error) {
	return launch.Module{Path: "example.test/echo", Version: q.Version, Sum: "h1:Ryl9hfaUbtcrXqV18lzBbPaztAz29w8OPhu5dRdlIXM="}, ctx.Err()
}

// Run runs the registry fleetTemplates of its fake with two templates, one that follows the
// host and one that the feature key hostLogs switches off, as an agent profile would.
func (b box) Run(ctx context.Context, q launch.RunRequest) error {
	if q.Profile != conformance.AgentProfile {
		return fmt.Errorf("no agent profile %q", q.Profile)
	}
	root := kerneltest.New(b.t)
	_, templates := templatesfake.New()
	root.Plugin(templates, nil)
	var c *kernel.Context
	root.Plugin(kernel.Define(kernel.Plugin{ID: "test/templates", Inject: q.Needs, Apply: func(fc *kernel.Context, _ any) error {
		c = fc
		reg := fleettemplates.Key.Of(fc)
		return errors.Join(
			reg.Register(fc, fleettemplates.Spec{Name: fleettemplates.SelfMonitoring, Floor: "C", Digest: "1", Receivers: []fleettemplates.Signal{fleettemplates.Metrics}}, body(func(v fleettemplates.Values) string {
				return fmt.Sprintf("host %q { }", fmt.Sprint(v.Tier, v.OS, v.Arch))
			})),
			reg.Register(fc, fleettemplates.Spec{Name: "host-logs", Feature: "hostLogs", Floor: "C", Default: true, Digest: "1", Receivers: []fleettemplates.Signal{fleettemplates.Logs}}, body(func(fleettemplates.Values) string { return "logs { }" })))
	}}), nil)
	if err := root.Settle(ctx); err != nil {
		return err
	}
	return q.Use(ctx, c)
}

// body is a template.
type body func(v fleettemplates.Values) string

func (b body) Body(ctx context.Context, v fleettemplates.Values) (string, error) {
	return b(v), ctx.Err()
}

// Agent judges each configuration with Judge of the Setup.
func (b box) Agent(ctx context.Context, q launch.AgentRequest) ([]string, error) {
	out := make([]string, len(q.Configs))
	for i, c := range q.Configs {
		if b.s.Judge != nil {
			out[i] = b.s.Judge(c)
		}
	}
	return out, ctx.Err()
}

func (b box) Render(ctx context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	rd := b.s.Rendered[q.Profile]
	if len(b.s.Settings) != 0 {
		var err error
		rd, err = renderSettings(q, rd)
		if err != nil {
			return rd, err
		}
	}
	if b.s.PatchRender != nil {
		rd = b.s.PatchRender(q, rd)
	}
	return rd, ctx.Err()
}

func (b box) Shipped(ctx context.Context) (map[string][]byte, error) { return b.s.Shipped, ctx.Err() }

// Gate answers the verdict of the Setup at plugin install; at plugin check it passes
// every clause it evaluates, denies check 10 where the attestation does not name the
// plugin of the Setup, under the id that its manifest names, and denies check 9 where
// remote code of the Setup provides a key, as boot's gate does (ADR-061 decision 53).
func (b box) Gate(ctx context.Context, q launch.GateRequest) (launch.Verdict, error) {
	if q.Entry == "plugin install" {
		return b.s.Verdict, ctx.Err()
	}
	v := launch.Verdict{Entry: q.Entry}
	for _, n := range []int{1, 2, 5, 7, 8, 9, 10} {
		v.Clauses = append(v.Clauses, launch.Clause{Check: n, Outcome: launch.OutcomePass})
	}
	if !strings.Contains(string(q.Attestation), idOf(q.Manifest, b.s.Plugin.Summary.ID)+"@"+b.s.Plugin.Summary.Version) {
		v.Clauses[6].Outcome = launch.OutcomeDeny
	}
	if sum := b.s.Plugin.Summary; slices.Contains(sum.Runtimes, "remote") && len(sum.Provides) > 0 {
		v.Clauses[5] = launch.Clause{Check: 9, Clause: "contribution-set", Outcome: launch.OutcomeDeny, Reason: "remote code provides no key"}
	}
	return v, ctx.Err()
}

// ReadManifest answers the summary of the Setup under the id that plugin.yaml of the
// directory names, as boot's reader would, so that a case packs another owner's copy.
func (b box) ReadManifest(ctx context.Context, q launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	sum := b.s.Plugin.Summary
	f, _ := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	sum.ID = idOf(f, sum.ID)
	return sum, nil, ctx.Err()
}

// idOf returns the id that the manifest names, or id where it names none.
func idOf(manifest []byte, id string) string {
	for _, l := range strings.Split(string(manifest), "\n") {
		if v, ok := strings.CutPrefix(l, "id: "); ok {
			return v
		}
	}
	return id
}

func (b box) Template(ctx context.Context, q launch.TemplateRequest) (map[string][]byte, error) {
	if q.Registry != "echoers" {
		if q.Lang == "python" {
			return nil, fmt.Errorf("no Python template for the registry %q, which is not marked contrib: the Python forms are those of echoers", q.Registry)
		}
		return nil, fmt.Errorf("no template for %s in %s", q.Registry, q.Lang)
	}
	switch q.Lang {
	case "python":
		if b.s.PyTemplate == nil {
			return nil, fmt.Errorf("no Python template of echoers: this case carries none")
		}
		return b.s.PyTemplate, ctx.Err()
	case "go":
		return b.s.Template, ctx.Err()
	}
	return nil, fmt.Errorf("no template for %s in %s", q.Registry, q.Lang)
}

func (box) Generate(ctx context.Context, _ launch.GenerateRequest) ([]launch.Diagnostic, error) {
	return nil, ctx.Err()
}

func (box) Vet(ctx context.Context, _ string) ([]launch.Diagnostic, error) { return nil, ctx.Err() }

// Suite runs the plugin's own tests, which skip Skipped, or the suite of echoers, which
// fails Failed.
func (b box) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if len(q.Definitions) == 0 {
		return launch.SuiteReport{Definitions: []launch.SuiteResult{{Skipped: b.s.Plugin.Skipped}}}, ctx.Err()
	}
	return launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"},
		Failed: b.s.Plugin.Failed}}}, ctx.Err()
}

// Release answers a release that serves the key echoers under echoers, from which step
// 5 maps the key that the plugin of plugin check registers with to its definition.
func (b box) Release(context.Context, string) (launch.Release, error) {
	if len(b.s.Settings) != 0 {
		return settingsRelease(b.s.Settings)
	}
	return launch.Release{Digest: "sha256:ab", Manifest: []byte("serves:\n  definitions:\n    echoers:\n      - version: \"0.2\"\n" +
		"        classes:\n          echoers: {provider: open, consumer: open}\n" +
		"plugins:\n  aiops/echoer:\n    manifest: |\n      id: aiops/echoer\n      registers: []\n" +
		"  aiops/person-source:\n    manifest: |\n      id: aiops/person-source\n      registers: [{key: identities, major: 0}]\n")}, nil
}

// serve makes a home in which a process runs dev whose plugin manager works on the files of the home
// with lib, as the row of the release does, over a reload queue that ends each submission with the
// result of s or as Process says (conformance.Setup), and that answers a purge as Purge says.
func serve(t *testing.T, home string, s conformance.Setup, lib ops.Library) {
	t.Helper()
	mkhome(t, home)
	if s.Process == def.ReasonNoAnswer { // no listener takes a request
		managertest.Status(t, home, "running", "dev")
		return
	}
	q := &queue{s: s}
	managertest.Serve(t, home, func(w http.ResponseWriter, r *http.Request) {
		var b wire.Request
		_ = json.NewDecoder(r.Body).Decode(&b)
		w.Header().Set("Content-Type", "application/json")
		says := func(a pluginmanager.Answer) {
			_, _ = w.Write(a.Line())
			_ = http.NewResponseController(w).Flush()
		}
		c := def.Caller{Reload: q, AcceptLoss: b.AcceptLoss, Told: func(x wire.Result) { says(pluginmanager.Answer{Result: &x}) }}
		did := func(ch def.Change, err error) {
			if ch.Result != nil {
				ch.Result = s.Result
			}
			says(pluginmanager.Changes(ch, err))
		}
		row := def.RowRequest{Caller: c, Home: home, Profile: "dev", Row: b.Row}
		switch route := strings.TrimPrefix(r.URL.Path, pluginmanager.Root+"/"); route {
		case "enable":
			did(lib.Enable(r.Context(), row))
		case "disable":
			did(lib.Disable(r.Context(), row))
		case "remove":
			did(lib.Remove(r.Context(), def.RemoveRequest{Caller: c, Home: home, Profile: "dev", ID: b.ID}))
		case "install":
			did(lib.Install(r.Context(), def.InstallRequest{Caller: c, Home: home, Profile: "dev", Spec: b.Spec, Index: b.Index, Incoming: b.Digest}))
		case "purge":
			p, err := lib.Purge(r.Context(), def.PurgeRequest{Caller: def.Caller{Purger: q.purge}, Home: home, Profile: "dev", Scope: b.ID, Confirm: true, ExternalCleared: b.ExternalCleared})
			a := pluginmanager.Answer{Error: pluginmanager.Failure(err)}
			if err == nil {
				a.Purged = &wire.Purged{Scope: p.Scope, Namespaces: p.Namespaces}
			}
			says(a)
		default:
			says(pluginmanager.Answer{Error: wire.NewError("no operation has that id", wire.CauseUnknown)})
		}
	})
}

// queue is the reload queue of a process of serve.
type queue struct {
	reload.Reload
	s  conformance.Setup
	id atomic.Uint64
}

func (q *queue) Submit(context.Context, reload.Op) (reload.ID, error) {
	if q.s.Process == def.SubmitRefused {
		return 0, reload.ErrQueueFull
	}
	return reload.ID(q.id.Add(1)), nil
}

func (q *queue) Result(id reload.ID) (reload.Result, bool) {
	return reload.Result{ID: id, Status: reload.Queued}, true
}

func (q *queue) Await(ctx context.Context, id reload.ID) (reload.Result, error) {
	switch {
	case q.s.Process == def.NoFinalResult:
		return reload.Result{}, reload.ErrUnknown
	case q.s.Process == def.VerdictUnknown || q.s.Result == nil:
		<-ctx.Done()
		return reload.Result{}, ctx.Err()
	}
	r := reload.Result{ID: id, Status: q.s.Result.Status, Generation: q.s.Result.Generation}
	for _, x := range q.s.Result.Report.Rows {
		r.Report.Rows = append(r.Report.Rows, composition.RowReport{ID: x.ID, Outcome: x.Outcome, State: kernel.State(x.State)})
	}
	return r, nil
}

// purge answers a purge as the Setup says.
func (q *queue) purge(ctx context.Context, scope string, cleared []string) (*wire.Purged, *wire.Error) {
	switch {
	case q.s.Purge != nil:
		return q.s.Purge(scope, cleared)
	case q.s.Process == def.VerdictUnknown: // nothing until the client goes
		<-ctx.Done()
	}
	return nil, wire.NewError("no durable row serves this process", wire.CauseUnavailable)
}

// signer is the key pair that signs the remote artifacts of the cases, made once per
// process: the password of a private key is stretched with scrypt, which takes seconds
// under the race detector.
var signer struct {
	sync.Once
	key, pub []byte
	err      error
}

// remote writes into home the remote artifacts of s through the code of install, as
// install leaves them (ADR-047 decision 35): each packed from conformance.RemotePlugin
// under its id with the image that Image writes, signed with the key of signer, which
// trust.yaml lists for its owner and the runtime remote, pushed to reg and installed into
// each profile of its Profiles; its row enabled in each profile of Enabled; and then the
// unit files, the line of the endpoint table or the pin that a No field takes away, and
// a unit file one byte off what install renders where Tampered.
func remote(t *testing.T, s conformance.Setup, home string, reg *ocitest.Registry) {
	t.Helper()
	b := box{Tools: &launchfake.Tools{}, s: s}
	b.s.Plugin.Summary = conformance.EchoRemote
	lib := ops.Library{LockWait: time.Minute, Box: b}
	c := def.Caller{Env: func(n string) (string, bool) { return "the cases' password", n == def.KeyPasswordVar }}
	signer.Do(func() {
		dir, err := os.MkdirTemp("", "ops-key-")
		if err == nil {
			defer os.RemoveAll(dir)
			_, err = lib.GenerateKey(t.Context(), def.KeyRequest{Caller: c, Prefix: filepath.Join(dir, "signer")})
		}
		if err == nil {
			signer.key, err = os.ReadFile(filepath.Join(dir, "signer.key"))
		}
		if err == nil {
			signer.pub, err = os.ReadFile(filepath.Join(dir, "signer.pub"))
		}
		signer.err = err
	})
	keys := t.TempDir()
	if err := errors.Join(signer.err, os.WriteFile(filepath.Join(keys, "signer.key"), signer.key, 0o600), os.WriteFile(filepath.Join(keys, "signer.pub"), signer.pub, 0o644)); err != nil {
		t.Fatal(err)
	}
	owners := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(s.Remote)) {
		r := s.Remote[id]
		owner, name, _ := strings.Cut(id, "/")
		if !owners[owner] {
			owners[owner] = true
			if _, err := lib.AddTrust(t.Context(), def.TrustRequest{Caller: c, Home: home, KeyFile: filepath.Join(keys, "signer.pub"), IDs: []string{owner + "/*"}, Runtimes: []string{"remote"}}); err != nil {
				t.Fatal(err)
			}
		}
		dir, out := filepath.Join(t.TempDir(), name), filepath.Join(t.TempDir(), "artifact")
		for f, data := range conformance.RemotePlugin {
			if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, f), []byte(strings.ReplaceAll(string(data), conformance.EchoRemote.ID, id)), 0o644)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := lib.Pack(t.Context(), def.PackRequest{Caller: c, Dir: dir, Out: out}); err != nil {
			t.Fatal(err)
		}
		if _, err := lib.Sign(t.Context(), def.SignRequest{Caller: c, Out: out, Key: filepath.Join(keys, "signer.key")}); err != nil {
			t.Fatal(err)
		}
		pushed, err := lib.Push(t.Context(), def.PushRequest{Caller: c, Out: out, Registry: reg.Host + "/" + name})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range r.Profiles {
			if _, err := lib.Install(t.Context(), def.InstallRequest{Caller: c, Home: home, Profile: p, Spec: pushed.Spec}); err != nil {
				t.Fatalf("install of %s into %s: %v", id, p, err)
			}
		}
		for _, p := range r.Enabled {
			row := strings.Replace(conformance.RemoteRow, "echo-remote", name, 1)
			if _, err := lib.Enable(t.Context(), def.RowRequest{Caller: c, Home: home, Profile: p, Row: row}); err != nil {
				t.Fatalf("enable of %s in %s: %v", row, p, err)
			}
		}
		units := filepath.Join(home, "remote", "units", owner, name)
		switch {
		case r.NoUnit:
			err = os.RemoveAll(units)
		case r.Tampered:
			var f *os.File
			if f, err = os.OpenFile(filepath.Join(units, "compose.yaml"), os.O_APPEND|os.O_WRONLY, 0); err == nil {
				_, err = f.WriteString("#")
				err = errors.Join(err, f.Close())
			}
		}
		if r.NoPin {
			err = errors.Join(err, os.RemoveAll(filepath.Join(home, "remote", "pins", owner, name)))
		}
		if r.NoEndpoint {
			err = errors.Join(err, withoutLine(filepath.Join(home, "remote", "sidecars.json"), id))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// withoutLine writes the endpoint table at p again without the line of the id.
func withoutLine(p, id string) error {
	var table struct {
		TableVersion int              `json:"tableVersion"`
		Endpoints    []map[string]any `json:"endpoints"`
	}
	b, err := os.ReadFile(p)
	if err == nil {
		err = json.Unmarshal(b, &table)
	}
	if err != nil {
		return err
	}
	table.Endpoints = slices.DeleteFunc(table.Endpoints, func(l map[string]any) bool { return l["name"] == id })
	b, err = json.Marshal(table)
	if err == nil {
		err = os.WriteFile(p, b, 0o600)
	}
	return err
}

func mkhome(t *testing.T, home string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
}

// interrupted writes what a trust add killed after its rename leaves (ADR-061
// decision 17): trust.yaml with one signer for left/*, which the home did not hold
// before, and the snapshot that lists trust.yaml as created.
func interrupted(t *testing.T, home string) {
	t.Helper()
	mkhome(t, home)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pub := strings.TrimSuffix(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), "\n")
	trust := "signers:\n  - key: |\n      " + strings.ReplaceAll(pub, "\n", "\n      ") + "\n    ids: [left/*]\n"
	if err := os.WriteFile(filepath.Join(home, "trust.yaml"), []byte(trust), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "snapshot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "snapshot", "paths.json"), []byte(`{"Replaced": null, "Created": ["trust.yaml"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hold takes write.lock of home for the rest of the test, as another writer would,
// with its record naming command.
func hold(t *testing.T, home, command string) {
	t.Helper()
	mkhome(t, home)
	f, err := os.OpenFile(filepath.Join(home, "write.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("4242 " + command + "\n"); err != nil {
		t.Fatal(err)
	}
}
