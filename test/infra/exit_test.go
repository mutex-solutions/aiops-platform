// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	ledgertwo "github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger-two"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/release"
)

// version is the version at which the exit serves the modules of the repository, a
// pre-release that no tag carries. The two ledgers have it in plugin.yaml, since plugin pack
// takes the version of their module from there (exitenv.SelfPack).
const version = release.Version

// exit is the pipeline of the exit with what its steps use.
type exit struct {
	*exitenv.Exit
	t         *testing.T
	begun     time.Time
	packerKey string // the public key of the packs and of the remote plugin
	now
	shown atomic.Pointer[now]
	site  *site
}

// now is how far the exit is, which keep reads.
type now struct {
	doing  string           // the stage that runs
	author *exitenv.Machine // the third-party author's repository
	clean  *exitenv.Machine // the machine of the site, nil on a host with no container runtime
	home   string           // of the site

	fresh     *exitenv.Machine // the machine of the site of X4, and its home, as those above
	freshHome string
}

// TestS3Exit is the exit test of S3 but for X5, which TestS3ExitRestart is (ADR-064 decision
// 42). X1 is make infra-suites on the same commit, which make s3-exit runs before it, and
// TestX1RunsEverySuite holds that target to every suite that X1 names. The test builds the
// test release once and drives three environments, each on an internal network of its own:
//
//   - the pipeline: the module proxy, the registry, throwaway stores of both engines for the
//     suites that the release build runs, and the artifacts that the site installs;
//   - the author: a Go toolchain, the aiopsctl of the test release, the two modules of a
//     third-party owner and a throwaway PostgreSQL;
//   - the site: that aiopsctl and a container runtime of its own, with the kernel container of
//     the release, --role all, on the profile self-host-full-shape, and both its stores. X4 has
//     a fresh one, on a machine and a network of its own.
//
// A step that fails stops no other, so that one run says as much as it can. When the test
// fails it keeps what every container wrote (exit.keep).
func TestS3Exit(t *testing.T) {
	if testing.Short() {
		t.Skip("make s3-exit-steps builds the test release and drives its three environments")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Fatal("the S3 exit requires linux/amd64")
	}
	rt := os.Getenv("AIOPS_RUNTIME_DIR")
	if !filepath.IsAbs(rt) {
		t.Fatal("AIOPS_RUNTIME_DIR must be an absolute path; run make s3-exit-steps")
	}
	if !hasToolchain(t) {
		t.Fatalf("the module cache holds no %s@%s; run make s3-exit-steps", builder.Toolchain, builder.ToolchainVersion)
	}
	// The harness starts every store of the exit itself (decisions 42 and 55).
	t.Setenv("AIOPS_TEST_DSN", "")
	t.Setenv(builder.S3Var, "")

	e := newExit(t)
	defer e.keep()()
	e.stage("pipeline: the registry")
	registry := e.StartRegistry()
	specs := e.pipeline(t)

	e.stage("networks and machines")
	netd := e.Image(map[string]string{"exitnet": e.Exitnet()})
	ctl := e.Image(map[string]string{"bin/aiopsctl": e.AIOPSctl})
	nets := e.Networks(registry, netd, exitenv.Access{Name: "author", Proxy: true}, exitenv.Access{Name: "clean", Registry: true},
		exitenv.Access{Name: "fresh", Registry: true})
	dsn := e.startAuthor(t, ctl, nets["author"])
	e.clean, e.home = e.siteMachine(t, "clean", ctl, nets["clean"], rt, netd)
	e.fresh, e.freshHome = e.siteMachine(t, "fresh", ctl, nets["fresh"], rt, netd)
	t.Run("networks", func(t *testing.T) { e.networks(t, netd, dsn) })
	t.Run("holds", e.holds)

	e.stage("the site")
	e.site = newSite(t, e, e.clean, e.home)
	for _, step := range []struct {
		name string
		run  func(t *testing.T)
	}{
		{"X2", e.stepX2},
		{"X3", e.stepX3},
		{"X4", func(t *testing.T) {
			e.stepX4(t, func(t *testing.T) *site { return newSite(t, e, e.fresh, e.freshHome) })
		}},
		// On the site that X3 leaves; stepX7 says why it is the first of the two.
		{"X7", func(t *testing.T) { e.site.stepX7(t, specs) }},
		{"X6", func(t *testing.T) { e.site.stepX6(t, specs) }},
	} {
		e.stage(step.name)
		t.Run(step.name, step.run)
	}
	e.stage("the end")
}

// siteMachine makes the machine name of a site, which holds aiopsctl, the docker client and a
// container runtime of its own, and returns it with the home of the site.
func (e *exit) siteMachine(t *testing.T, name, ctl, netns, rt, netd string) (*exitenv.Machine, string) {
	t.Helper()
	home := filepath.Join(e.Root, name, "site", "home")
	plugins := filepath.Join(e.Root, name, "config", "docker", "cli-plugins")
	if err := errors.Join(os.MkdirAll(filepath.Dir(home), 0o755), os.MkdirAll(plugins, 0o755)); err != nil {
		t.Fatal(err)
	}
	// Its builder reads the module proxy's directory, and refuses a GOPROXY that names a URL
	// until L14 clears (ADR-044 decision 7).
	m := e.NewMachine(name, ctl, netns, "/bin", append([]string{
		"--mount", "type=bind,readonly,src=" + filepath.Join(rt, "bin", "docker") + ",dst=/bin/docker",
		"--mount", "type=bind,readonly,src=" + filepath.Join(rt, "config", "cli-plugins") + ",dst=" + plugins},
		exitenv.Bound(e.Proxy, e.Signed)...), "GOPROXY=file://"+e.Proxy, "AIOPS_HOME="+home)
	engine := e.PinnedEngine(rt, netd)
	engine.Binds = append(engine.Binds, exitenv.Bound(e.Proxy)...) // for the builder's container of dist build
	m.StartRuntime(engine)
	return m, home
}

func newExit(t *testing.T) *exit {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return &exit{Exit: exitenv.NewExit(t, repo, "image"), t: t, begun: time.Now()}
}

func hasToolchain(t *testing.T) bool {
	t.Helper()
	cache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(filepath.Join(strings.TrimSpace(string(cache)), "cache", "download", builder.Toolchain, "@v", builder.ToolchainVersion+".zip"))
	return err == nil
}

// stage names what the exit does from here, with the time that it has taken, so that a run
// that ends early says where.
func (e *exit) stage(name string) {
	e.doing = name
	e.show()
	e.t.Logf("== %s, %s after the start", name, time.Since(e.begun).Round(time.Second))
}

func (e *exit) show() { n := e.now; e.shown.Store(&n) }

// pipeline builds the test release and the artifacts of the plugins that the site installs, and
// returns the spec of each in the registry of the exit, by plugin id.
func (e *exit) pipeline(t *testing.T) map[string]string {
	t.Helper()
	e.stage("pipeline: the test release")
	e.BuildRelease(nil)
	e.stage("pipeline: what the third-party modules need")
	for _, m := range []module{blobFS, eventsPull} {
		e.PrimeModule(version, m.sources(t))
	}
	e.stage("pipeline: the ledgers")
	specs := e.SelfPack(t, version, "test/dist/plugins/ledger", "test/dist/plugins/ledger-two")
	e.stage("pipeline: the packs and the remote plugin")
	work, home := filepath.Join(e.Root, "pack"), filepath.Join(e.Root, "packer")
	must := func(dir string, args ...string) string {
		t.Helper()
		r := e.hostctl(t, dir, home, args...)
		if r.Code != 0 {
			t.Fatalf("aiopsctl %q in %s: exit %d\n%s%s", args, filepath.Base(dir), r.Code, r.Out, r.ErrOut)
		}
		return strings.TrimSpace(r.Out)
	}
	packs := filepath.Join(e.Repo, "test", "infra", "testdata", "packs")
	dirs := map[string]string{vaultOne: filepath.Join(packs, "vault-one"), vaultTwo: filepath.Join(packs, "vault-two"), callbacks: filepath.Join(work, "callbacks-a")}
	e.remotePlugin(t, dirs[callbacks])
	must(work, "key", "generate", "packer")
	e.packerKey = filepath.Join(work, "packer.pub")
	for id, dir := range dirs {
		out := filepath.Join(work, "artifact-"+path.Base(id))
		must(dir, "plugin", "pack", "--out", out)
		must(work, "plugin", "sign", "--key", "packer.key", "--out", out)
		specs[id] = must(work, "plugin", "push", e.Reg+"/"+id, "--out", out)
	}
	for _, id := range []string{ledger.ID, ledgertwo.ID, vaultOne, vaultTwo, callbacks} {
		if !strings.HasPrefix(specs[id], "oci://"+e.Reg+"/"+id+"@sha256:") {
			t.Fatalf("the artifact of %s is %q", id, specs[id])
		}
	}
	// What the pipeline built is in the registry by now. The site builds two distributions after it, each on a
	// container runtime of its own, and a runner has 28 GB for everything.
	if err := os.RemoveAll(filepath.Join(e.Root, "pipeline-cache")); err != nil {
		t.Fatal(err)
	}
	return specs
}

// remotePlugin writes into dir the plugin directory of the remote plugin of the test release
// that uses every callback: its static binary, the manifest that the binary prints, one
// disabled row, and the build file, on no base image.
func (e *exit) remotePlugin(t *testing.T, dir string) {
	t.Helper()
	name := path.Base(callbacks)
	bin := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-trimpath", "-tags=grpcnotrace", "-o", bin, "./test/remotewire/cmd/"+name)
	cmd.Dir, cmd.Env = e.Repo, append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build of %s: %v\n%s", name, err, out)
	}
	manifest, err := exec.Command(bin, "manifest").Output()
	if err != nil {
		t.Fatalf("the manifest of %s: %v", name, err)
	}
	exitenv.Write(t, filepath.Join(dir, "plugin.yaml"), string(manifest))
	exitenv.Write(t, filepath.Join(dir, "bundle.yaml"), "- insert:\n    - {id: "+name+", plugin: "+callbacks+", roles: [api], enabled: false}\n")
	exitenv.Write(t, filepath.Join(dir, "Containerfile"), "FROM scratch\nCOPY "+name+" /"+name+"\nWORKDIR /\n")
}

// startAuthor makes the third-party author's repository: the aiopsctl of the test release, the
// Go toolchain and the programs of the host as on an author's computer, and a throwaway
// PostgreSQL on its network, which it returns the DSN of. It has no container runtime, no
// checkout and no module cache of the repository, and reads modules from http://proxy alone.
func (e *exit) startAuthor(t *testing.T, image, netns string) string {
	t.Helper()
	dsn := e.StartStoreSet(t, "", exitenv.HostStoreRuntime(), exitenv.StoreSet{Network: e.MachineNetwork("author")}).Store.NetworkDSN
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	goroot := strings.TrimSpace(string(out))
	system := []string{"/usr", goroot}
	for _, d := range []string{"/lib", "/lib32", "/lib64", "/libx32"} {
		if _, err := os.Stat(d); err == nil {
			system = append(system, d)
		}
	}
	e.author = e.NewMachine("author", image, netns, "/bin:"+goroot+"/bin:/usr/local/bin:/usr/bin", exitenv.Bound(system...), "AIOPS_TEST_DSN="+dsn)
	return dsn
}

// networks holds each environment to what decision 42 lets it reach: the author the module
// proxy and its database, the site the registry, and neither the other's services nor the
// host nor a public address. What the container runtime of the site runs reaches no more than the site does, and on
// the default network nothing.
func (e *exit) networks(t *testing.T, netd, dsn string) {
	l, err := net.Listen("tcp", ":0") // a port of the host, which none may reach
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		t.Fatal("the author's database has no address")
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	reach := map[*exitenv.Machine][]string{e.author: {"proxy:80", u.Host}, e.clean: {e.Reg, "registry:5000"}, e.fresh: {e.Reg, "registry:5000"}}
	targets := slices.Compact(slices.Sorted(slices.Values(slices.Concat(slices.Collect(maps.Values(reach))...))))
	targets = append(targets, "1.1.1.1:443") // a public address
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() {
			targets = append(targets, net.JoinHostPort(n.IP.String(), strconv.Itoa(l.Addr().(*net.TCPAddr).Port)))
		}
	}
	for m, want := range reach {
		m := m.With()
		m.T = t
		check := func(from string, got map[string]string, want []string) {
			t.Helper()
			for _, a := range targets {
				if c := got[a] == "connected"; got[a] == "" || c != slices.Contains(want, a) {
					t.Errorf("%s dials %s: %q; want it connected: %t", from, a, got[a], !c)
				}
			}
		}
		check("the "+m.Name, m.Dial(targets...), want)
		if m.Runtime {
			img := m.Load(netd)
			check("a container on the host network of the runtime of the "+m.Name, m.DialFrom(img, "host", targets...), want)
			check("a container on the default network of the runtime of the "+m.Name, m.DialFrom(img, "", targets...), nil)
		}
	}
}

// holds checks what the author and the site have: the image of each holds aiopsctl alone, the
// author sees the pinned toolchain and neither the checkout nor the module cache of the host,
// and the site has no toolchain.
func (e *exit) holds(t *testing.T) {
	author, clean, fresh := e.author.With(), e.clean.With(), e.fresh.With()
	author.T, clean.T, fresh.T = t, t, t
	for _, m := range []*exitenv.Machine{author, clean, fresh} {
		if got := m.Holds(); !slices.Equal(got, []string{"bin/aiopsctl"}) {
			t.Errorf("the image of the %s holds %v; want aiopsctl alone", m.Name, got)
		}
	}
	if got := strings.TrimSpace(author.Must("", "go", "env", "GOVERSION").Out); "v0.0.1-"+got+".linux-amd64" != builder.ToolchainVersion {
		t.Errorf("the toolchain of the author is %s, want %s", got, builder.ToolchainVersion)
	}
	host, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	cache := strings.TrimSpace(string(host))
	for _, dir := range []string{e.Repo, cache, e.Proxy} {
		if r := author.Run("", "go", "-C", dir, "env", "GOMOD"); r.Code == 0 {
			t.Errorf("the author sees a directory of the job that it must not have: %s", r.Out)
		}
	}
	if got := strings.Fields(author.Must("", "go", "env", "GOPROXY", "GOMODCACHE", "GOWORK").Out); len(got) != 2 || got[0] != "http://proxy" || !strings.HasPrefix(got[1], author.Root+"/") {
		t.Errorf("the go command of the author has the proxy, the module cache and the workspace %q", got)
	}
	clean.RequireAbsent("go", "gofmt", "python3")
	if got := strings.TrimSpace(clean.Must("", "docker", "version", "--format", "{{.Client.Version}} {{.Server.Version}}").Out); got != "29.10.0 29.10.0" {
		t.Errorf("the client and the engine of the site are %q, want 29.10.0", got)
	}
}

// lastLines is how much of each log the output of the test holds. The files have all of it.
const lastLines = 80

// keep returns what the test defers: when the exit failed, or shortly before the go command
// ends it for its time, it keeps the output and the state of every container of the exit, those
// of the runtime of each site too, and the files of the home of each, in the directory
// AIOPS_EXIT_LOGS, and their last lines in the output of the test. A deferred call runs also
// after FailNow and before the cleanups, which remove the containers.
func (e *exit) keep() func() {
	stop := func() bool { return true }
	if end, ok := e.t.Deadline(); ok {
		stop = time.AfterFunc(time.Until(end)-3*time.Minute, func() {
			e.t.Logf("the exit is out of time")
			e.collect()
		}).Stop
	}
	return func() {
		if stop() && e.t.Failed() {
			e.show()
			e.collect()
		}
	}
}

func (e *exit) collect() {
	dir, now := os.Getenv("AIOPS_EXIT_LOGS"), e.shown.Load()
	e.t.Logf("the exit ends in the stage %q; its logs are in %q", now.doing, dir)
	keep := func(name string, data []byte, show bool) {
		if exitenv.PrivateHeader(data) {
			data = []byte("withheld: it holds a private key\n")
		}
		if show {
			e.t.Logf("== %s:\n%s", name, tail(string(data), lastLines))
		}
		if dir == "" {
			return
		}
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
			_ = os.WriteFile(p, data, 0o644)
		}
	}
	docker := func(args ...string) []byte {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			out = fmt.Appendf(out, "docker %s: %v\n", strings.Join(args, " "), err)
		}
		return out
	}
	containers := func(where string, runtime []string, filters ...string) {
		on := func(args ...string) []byte { return docker(slices.Concat(runtime, args)...) }
		list := on(slices.Concat([]string{"ps", "--all", "--no-trunc", "--format", "{{.Names}}\t{{.Status}}\t{{.Image}}"}, filters)...)
		keep(where+"/containers", list, true)
		for line := range strings.Lines(string(list)) {
			name, _, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			keep(where+"/"+name+".log", on("logs", "--timestamps", name), true)
			// The state and the networks, and not the environment, which may hold a password.
			keep(where+"/"+name+".state", on("container", "inspect", "-f", "{{json .State}}\n{{json .NetworkSettings.Networks}}\n{{json .Mounts}}", name), false)
		}
	}
	for where, m := range map[string]*exitenv.Machine{"site": now.clean, "fresh": now.fresh} {
		if m != nil && m.Runtime {
			containers(where, []string{"--host", "unix://" + m.RuntimeSocket()})
		}
	}
	if m := cmp.Or(now.clean, now.author); m != nil {
		containers("job", nil, "--filter", "label=aiops.exit.run="+m.RunID())
		containers("stores", nil, "--filter", "label="+container.StoreLabel)
	}
	for where, home := range map[string]string{"home": now.home, "fresh-home": now.freshHome} {
		if home == "" {
			continue
		}
		// Nothing else of remote/, which holds the keys of the kernel and of the instances.
		for _, sub := range []string{"run", "profiles", "bundles", "image.yaml", "trust.yaml", "remote/sidecars.json"} {
			_ = filepath.WalkDir(filepath.Join(home, sub), func(p string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return nil
				}
				if data, err := os.ReadFile(p); err == nil && len(data) < 4<<20 {
					rel, _ := filepath.Rel(home, p)
					keep(where+"/"+filepath.ToSlash(rel), data, false)
				}
				return nil
			})
		}
	}
}

// s3Keys are the keys that S3 defines, by the name of their definition (ADR-064 decisions 8 to
// 18 and 38).
var s3Keys = map[string]string{"sql": "sql", "sqlDriver": "sql", "platformSql": "sql", "migrationSql": "sql", "durable": "durable", "durablePurge": "durable",
	"kv": "kv", "blob": "blob", "jobs": "jobs", "events": "events", "secrets": "secrets", "kek": "kek", "limiter": "limiter", "http": "http",
	"tenantMint": "tenants", "metrics": "metrics", "tracer": "tracer", "configRefsResolvers": "configrefs"}

// earlierDefs are the definitions of sdk/def that S3 found there.
var earlierDefs = []string{"clock", "commands", "composition", "echoers", "launch", "loader", "operations", "reload", "sidecars", "stampers"}

// X1 of the exit is make infra-suites: the suite of each definition of S3 against its fake and
// against each provider of its keys in the test release. So a provider of such a key that is added
// is one that the target runs. The definitions that later steps add are those of their exits.
func TestX1RunsEverySuite(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci", "infra-suites.sh"))
	if err != nil {
		t.Fatal(err)
	}
	ran := map[string]bool{} // the packages whose suite of a definition the target runs
	lines := strings.ReplaceAll(string(script), "\\\n", " ")
	for _, m := range regexp.MustCompile(`(?m)^\t(?:passes=\d+ )?(module=\S+ )?suite ('[^']+'|\S+) (.+)$`).FindAllStringSubmatch(lines, -1) {
		if strings.Contains(m[3], "Conformance") {
			for _, p := range strings.Fields(strings.Trim(m[2], "'")) {
				ran[path.Join(strings.TrimPrefix(strings.TrimSpace(m[1]), "module="), p)] = true
			}
		}
	}
	input, err := os.ReadFile(filepath.Join("..", "release", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := boot.ParseDist("dist.yaml", input)
	if err != nil {
		t.Fatal(err)
	}
	defs := slices.Compact(slices.Sorted(maps.Values(s3Keys)))
	there, err := filepath.Glob(filepath.Join("..", "..", "sdk", "def", "*", "v0"))
	if err != nil {
		t.Fatal(err)
	}
	for i, dir := range there {
		there[i] = filepath.Base(filepath.Dir(dir))
	}
	for _, def := range slices.Concat(defs, earlierDefs) {
		if !slices.Contains(there, def) {
			t.Errorf("sdk/def has the definitions %q, and not %s, which s3Keys or earlierDefs names", there, def)
		}
	}
	providers := 0
	for _, m := range release.Modules {
		dir := strings.TrimPrefix(m, "github.com/mutex-solutions/aiops-platform/")
		file := filepath.Join("..", "..", dir, "plugin.yaml")
		data, err := os.ReadFile(file)
		if err != nil {
			continue // the loader has none
		}
		man, err := boot.ReadManifest(file, data, boot.ManifestLenient)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(man.Provides, func(p boot.ManifestKey) bool { return s3Keys[p.Key] != "" }) {
			continue
		}
		if providers++; !ran[dir] {
			t.Errorf("infra-suites does not run the suite of %s, a provider of the test release", dir)
		}
	}
	if providers < len(Providers())+2 { // and the second ones of events and kv
		t.Errorf("the test release has %d providers of the keys of S3", providers)
	}
	for _, def := range defs {
		if def == "sql" { // whose fake is sqlfake, on both its engines
			for _, name := range []string{"TestConformanceOnDSN", "TestConformanceOnEmbedded"} {
				if !strings.Contains(string(script), name) {
					t.Errorf("infra-suites does not run %s of sqlfake", name)
				}
			}
		} else if !ran["sdk/def/"+def+"/v0/fake"] {
			t.Errorf("infra-suites does not run the suite of %s against its fake", def)
		}
	}
}

// Each machine, and each container that the runtime of one runs, is asked for a public address
// too. The stand-in for docker connects what decision 42 allows, and nothing else.
func TestNetworksAsksForAPublicAddress(t *testing.T) {
	dir := t.TempDir()
	exitenv.Write(t, filepath.Join(dir, "docker"), `#!/bin/sh
all="$*"
case "$all" in
*'docker load '*) echo 'Loaded image ID: inner'; exit ;;
*'run --rm inner '*) may= ;;
'exec author '*) may='proxy:80 database:5432' ;;
*'/exitnet dial '*) may='127.0.0.1:1 registry:5000' ;;
*) exit ;;
esac
echo "$all" >> "$DIR/dials"
for a in ${all#*/exitnet dial }; do
	case " $may " in *" $a "*) echo "$a connected" ;; *) echo "$a refused" ;; esac
done
`)
	if err := os.Chmod(filepath.Join(dir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIR", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	e := newExit(t)
	e.Reg = "127.0.0.1:1"
	e.author, e.clean, e.fresh = e.NewMachine("author", "image", "author", "/bin", nil), e.NewMachine("clean", "image", "clean", "/bin", nil), e.NewMachine("fresh", "image", "fresh", "/bin", nil)
	e.clean.Runtime, e.fresh.Runtime = true, true
	e.networks(t, "netd", "postgres://database:5432/x")
	dials := exitenv.Read(t, filepath.Join(dir, "dials"))
	if lines, public := strings.Count(dials, "\n"), strings.Count(dials, " 1.1.1.1:443"); lines != 7 || public != lines {
		t.Errorf("%d of %d dials ask for a public address, want each of 7:\n%s", public, lines, dials)
	}
}

// The job of the exit runs the steps on the pinned runtime, starts no store of its own, and keeps
// the logs of a run (ADR-064 decisions 42 and 55). X1 is the job infra-suites of the same run, whose
// parts are the whole of make infra-suites (TestInfraSuitesPartsAreTheFullList), and not run twice.
func TestS3ExitJob(t *testing.T) {
	read := func(p ...string) string {
		data, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, p...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	_, job, ok := strings.Cut(read(".github", "workflows", "ci.yml"), "\n  s3-exit:\n")
	if !ok {
		t.Fatal("ci.yml has no job s3-exit")
	}
	if i := regexp.MustCompile(`(?m)^  \S`).FindStringIndex(job); i != nil {
		job = job[:i[0]]
	}
	at := 0
	for _, want := range []string{"\n        run: |\n          make container-runtime\n", "\n      - run: make s3-exit-steps\n", "\n        if: always()\n", "actions/upload-artifact@", "/s3-exit-logs\n"} {
		i := strings.Index(job[at:], want)
		if i < 0 {
			t.Errorf("the job s3-exit has no %q, or not in this order", want)
			continue
		}
		at += i
	}
	for _, no := range []string{"make test-stores", "services:", "run: make infra-suites"} {
		if strings.Contains(job, no) {
			t.Errorf("the job s3-exit has %q: the harness starts every store of the exit, and X1 is a job of its own", no)
		}
	}
	makefile := read("Makefile")
	for _, want := range []string{"\ns3-exit: ", "\ns3-exit-steps: runtime-files\n", "\ns3-exit-restart: runtime-files\n", "\t$(call S3_EXIT,TestS3Exit,", "\t$(call S3_EXIT,TestS3ExitRestart,"} {
		if !strings.Contains(makefile, want) {
			t.Errorf("the Makefile has no %q", want)
		}
	}
}

// Each target of the exit passes only with the PASS line of its test, no skip and no race
// report, gives the test no store, and keeps the output.
func TestS3ExitTargets(t *testing.T) {
	const pass = "--- PASS: TestS3Exit (1.00s)\n"
	for name, c := range map[string]struct {
		does string // what the test does that the go command builds
		ok   bool
	}{
		"passes":        {"printf %b '%s'", true},
		"fails":         {"printf %b '%s'; exit 1", false},
		"skips":         {"printf %b '%s    --- SKIP: TestS3Exit/X6 (0.00s)\n'", false},
		"runs nothing":  {"echo ok; : '%s'", false},
		"reports races": {"printf %b '%s'; echo 'WARNING: DATA RACE' > \"${GORACE#log_path=}.7\"", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			exitenv.Write(t, filepath.Join(dir, "built"), "#!/bin/sh\necho \"stores=$AIOPS_TEST_DSN$AIOPS_TEST_S3 runtime=$AIOPS_RUNTIME_DIR in=${PWD##*/} $*\"\n"+
				strings.Replace(c.does, "%s", strings.ReplaceAll(pass, "\n", `\n`), 1)+"\n")
			exitenv.Write(t, filepath.Join(dir, "bin", "go"), "#!/bin/sh\n[ \"$1\" = test ] || exit 0\n[ \"$2 $3 $5\" = '-c -o ./test/infra' ] && cp '"+filepath.Join(dir, "built")+"' \"$4\" && chmod 0755 \"$4\"\n")
			if err := os.Chmod(filepath.Join(dir, "bin", "go"), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("make", "-o", "runtime-files", "s3-exit-steps", "RUNTIME_DIR="+dir)
			cmd.Dir = filepath.Join("..", "..")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "AIOPS_TEST_DSN=given", "AIOPS_TEST_S3=given", "MAKEFLAGS=")
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.ok {
				t.Errorf("the target ends with %v:\n%s", err, out)
			}
			kept, _ := filepath.Glob(filepath.Join(dir, "s3-exit-logs", "s3-exit-steps.*", "output"))
			if len(kept) != 1 {
				t.Fatalf("the outputs of the run are %q:\n%s", kept, out)
			}
			if want := "stores= runtime=" + dir + " in=infra -test.count=1 -test.v -test.timeout=170m -test.run=TestS3Exit$\n"; !strings.HasPrefix(exitenv.Read(t, kept[0]), want) {
				t.Errorf("the output begins otherwise than with %q:\n%s", want, exitenv.Read(t, kept[0]))
			}
		})
	}
}

// What a failed run keeps: the output of every container of the exit on both runtimes and the
// files of the home, but for the keys, and nothing of a log that holds one.
func TestCollectKeepsEveryLog(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	t.Setenv("AIOPS_EXIT_LOGS", logs)
	exitenv.Write(t, filepath.Join(dir, "bin", "docker"), `#!/bin/sh
where=job; [ "$1" != --host ] || { where=site; case "$2" in */fresh/*) where=fresh ;; esac; shift 2; }
case "$1 $*" in
'ps '*label=org.aiops.store*) printf 'store-1\tUp\timage\n' ;;
'ps '*) printf '%s-1\tUp\timage\n%s-2\tExited\timage\n' $where $where ;;
'logs '*site-2) echo '-----BEGIN PRIVATE KEY-----' ;;
'logs '*) for last do :; done; echo "the log of $last" >&2 ;;
'container '*inspect*) echo '{}' ;;
esac
`)
	if err := os.Chmod(filepath.Join(dir, "bin", "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	e := newExit(t)
	e.clean = e.NewMachine("clean", "image", "netns", "/bin", nil)
	e.fresh = e.NewMachine("fresh", "image", "netns", "/bin", nil)
	e.clean.Runtime, e.fresh.Runtime = true, true
	e.home, e.freshHome = filepath.Join(dir, "home"), filepath.Join(dir, "fresh")
	for _, name := range []string{"run/test-state.json", "profiles/p/profile.yaml", "remote/kernel/key.pem"} {
		exitenv.Write(t, filepath.Join(e.home, name), name)
	}
	exitenv.Write(t, filepath.Join(e.freshHome, "run", "test-state.json"), "that of X4")
	e.stage("X6")
	e.collect()
	got := map[string]string{}
	for name := range exitenv.Contents(t, logs) {
		if !strings.HasSuffix(name, ".state") {
			got[name] = exitenv.Read(t, filepath.Join(logs, name))
		}
	}
	want := map[string]string{"home/run/test-state.json": "run/test-state.json", "home/profiles/p/profile.yaml": "profiles/p/profile.yaml",
		"fresh-home/run/test-state.json": "that of X4",
		"fresh/containers":               "fresh-1\tUp\timage\nfresh-2\tExited\timage\n", "fresh/fresh-1.log": "the log of fresh-1\n", "fresh/fresh-2.log": "the log of fresh-2\n",
		"site/containers": "site-1\tUp\timage\nsite-2\tExited\timage\n", "site/site-1.log": "the log of site-1\n", "site/site-2.log": "withheld: it holds a private key\n",
		"job/containers": "job-1\tUp\timage\njob-2\tExited\timage\n", "job/job-1.log": "the log of job-1\n", "job/job-2.log": "the log of job-2\n",
		"stores/containers": "store-1\tUp\timage\n", "stores/store-1.log": "the log of store-1\n"}
	if !maps.Equal(got, want) {
		t.Errorf("the run keeps %q, want %q", got, want)
	}
}
