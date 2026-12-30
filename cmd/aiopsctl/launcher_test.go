// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"unsafe"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// aiopsctl is the launcher of the cli profile: it boots aiops-core and aiops-cli in
// Command mode with the module table of aiops, and the cli row dispatches the command
// (ADR-061 decisions 24 and 25).

// spec is every command of the CLI spec (ADR-061 decision 30).
var spec = []string{"agent check", "agent render", "dist build", "dist sign", "dist use", "key generate", "key show", "plugin check", "plugin disable", "plugin enable",
	"plugin gate", "plugin inspect", "plugin install", "plugin new", "plugin pack", "plugin push", "plugin remove", "plugin renew-kernel",
	"plugin sign", "plugin smoke", "plugin start", "plugin verify", "profile init", "profile render", "profile sanitize", "profile verify", "trust add"}

// trustedHome is a home, under home/ of a file system, whose current distribution is the
// release manifest, as dist use records it (test/trusted; ADR-060 decision 28).
func trustedHome(t *testing.T) fstest.MapFS {
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	files := trusted.Files(t, signed)
	m := fstest.MapFS{}
	for name, data := range files {
		m["home/"+name] = &fstest.MapFile{Data: data}
	}
	return m
}

// T3: aiopsctl boots the cli profile, and help exits 0 and lists every command of the CLI
// spec, which needs every row of aiops-cli ACTIVE (ADR-061 decision 31).
func TestHelpListsEveryCommand(t *testing.T) {
	r := do(t, fstest.MapFS{}, nil, "help")
	if r.code != 0 || strings.Contains(r.out, "not ACTIVE") {
		t.Fatalf("exit %d; stdout:\n%s\nstderr:\n%s", r.code, r.out, r.errOut)
	}
	for _, name := range spec {
		if !strings.Contains(r.out, "\n  "+name+" ") {
			t.Errorf("help does not list %s:\n%s", name, r.out)
		}
	}
	if strings.Contains(r.out, "aiops: booted") {
		t.Errorf("the launcher wrote on stdout:\n%s", r.out)
	}
}

// The exit codes of ADR-061 decision 10: no argument and an unknown path are usage
// errors, a failed command exits 1 with its reason on stderr and nothing on stdout.
func TestExitCodes(t *testing.T) {
	for _, c := range []struct {
		args   []string
		code   int
		stderr string
	}{
		{nil, 2, "usage: aiopsctl <command>"},
		{[]string{"nope"}, 2, "no such command"},
		{[]string{"key", "generate", "k"}, 2, "AIOPS_KEY_PASSWORD"},
		{[]string{"profile", "init", "cli"}, 2, "no home: AIOPS_HOME is unset or empty"},
		{[]string{"profile", "render", "--profile", "cli", "--dump", "--role", "api"}, 0, ""},
	} {
		r := do(t, fstest.MapFS{}, nil, c.args...)
		if r.code != c.code || !strings.Contains(r.errOut, c.stderr) || r.code != 0 && r.out != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr:\n%s", c.args, r.code, r.out, r.errOut)
		}
	}
}

// key generate, answered by the row command-key through the operations row of
// aiops-cli, writes the key pair in cosign's format in the working directory, the
// private key with mode 0600, and refuses a prefix whose files exist (ADR-061 decisions
// 20 and 29; ADR-020 decisions 4 and 21).
func TestKeyGenerateWritesThePair(t *testing.T) {
	if apart(t) {
		return
	}
	dir := t.TempDir()
	env := map[string]string{"PWD": dir, "AIOPS_KEY_PASSWORD": "test"}
	r := do(t, fstest.MapFS{}, env, "key", "generate", "site")
	if r.code != 0 || r.out != "" || !strings.Contains(r.errOut, filepath.Join(dir, "site.pub")) {
		t.Fatalf("exit %d, stdout %q; stderr:\n%s", r.code, r.out, r.errOut)
	}
	priv, err := os.ReadFile(filepath.Join(dir, "site.key"))
	if err != nil || !strings.HasPrefix(string(priv), "-----BEGIN ENCRYPTED SIGSTORE PRIVATE KEY-----") {
		t.Fatalf("site.key: %v\n%s", err, priv)
	}
	if fi, err := os.Stat(filepath.Join(dir, "site.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("site.key: %v, %v", fi, err)
	}
	if pub, err := os.ReadFile(filepath.Join(dir, "site.pub")); err != nil || !strings.HasPrefix(string(pub), "-----BEGIN PUBLIC KEY-----") {
		t.Errorf("site.pub: %v\n%s", err, pub)
	}
	if fp := keyID(t, filepath.Join(dir, "site.pub")); !strings.Contains(r.errOut, "fingerprint "+fp) {
		t.Errorf("key generate printed no fingerprint %s; stderr:\n%s", fp, r.errOut)
	}
	if r := do(t, fstest.MapFS{}, env, "key", "generate", "site"); r.code != 1 || !strings.Contains(r.errOut, "exists") {
		t.Errorf("a second pair: exit %d; stderr:\n%s", r.code, r.errOut)
	}
}

// key show prints the fingerprint a publisher gives and the site compares, the key id
// that boot reads from trust.yaml, for a public key without the password and for a
// private key with it (ADR-020 decision 4; ADR-073 decision 17).
func TestKeyShowPrintsTheFingerprint(t *testing.T) {
	if apart(t) {
		return
	}
	dir := t.TempDir()
	password := "key-show-pass"
	env := map[string]string{"PWD": dir, "AIOPS_KEY_PASSWORD": password}
	if r := do(t, fstest.MapFS{}, env, "key", "generate", "site"); r.code != 0 {
		t.Fatalf("key generate: exit %d, stderr:\n%s", r.code, r.errOut)
	}
	pub, priv := filepath.Join(dir, "site.pub"), filepath.Join(dir, "site.key")
	want := keyID(t, pub)
	for _, c := range []struct {
		name string
		env  map[string]string
		file string
	}{
		{"public key", nil, pub},
		{"private key", env, priv},
	} {
		r := do(t, fstest.MapFS{}, c.env, "key", "show", c.file)
		if r.code != 0 || strings.TrimSpace(r.out) != want {
			t.Errorf("key show of the %s: exit %d, stdout %q, stderr %q; want %q", c.name, r.code, r.out, r.errOut, want)
		}
		if strings.Contains(r.errOut, password) || strings.Contains(r.errOut, "PRIVATE KEY") {
			t.Errorf("key show of the %s wrote the password or the private key on stderr:\n%s", c.name, r.errOut)
		}
	}
	if r := do(t, fstest.MapFS{}, nil, "key", "show", priv); r.code != 2 || !strings.Contains(r.errOut, "AIOPS_KEY_PASSWORD") {
		t.Errorf("key show of a private key with no password: exit %d, stderr:\n%s", r.code, r.errOut)
	}
}

// plugin new, answered by the row command-plugin through the operations row and the
// templates that aiopsctl embeds, writes the Go template of a registry into the
// directory of the plugin's name; plugin check runs its steps through boot's strict
// reader, so a fresh plugin, whose generated half plugin check --write has not written
// yet, fails step 1 and skips the rest, on stderr, with exit 1. plugin new connector
// against the shipped release writes a disabled row of each instantiable plugin that it
// serves, notifier-webhook and tool-mcp, with the example of its manifest as the config (ADR-060
// decision 24; ADR-047 decision 12).
func TestPluginNewAndCheck(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"PWD": dir}
	root := os.DirFS("/") // the toolbox reads the plugin from the files of the process, as main gives them
	r := do(t, root, env, "plugin", "new", "echoers", "acme/echo-loud")
	if r.code != 0 || r.out != "" || !strings.Contains(r.errOut, filepath.Join(dir, "echo-loud", "plugin.go")) {
		t.Fatalf("plugin new: exit %d, stdout %q; stderr:\n%s", r.code, r.out, r.errOut)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "echo-loud", "internal", "echo", "echo.go")); err != nil || !strings.Contains(string(b), "not implemented") {
		t.Errorf("internal/echo/echo.go: %v\n%s", err, b)
	}
	r = do(t, root, env, "plugin", "check", "echo-loud")
	if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "step 1 manifest: fail") || !strings.Contains(r.errOut, "requires") ||
		!strings.Contains(r.errOut, "step 8 scenario: skipped") {
		t.Errorf("plugin check of a fresh plugin: exit %d, stdout %q; stderr:\n%s", r.code, r.out, r.errOut)
	}
	if r := do(t, fstest.MapFS{}, env, "plugin", "new", "echoers", "acme/echo-loud"); r.code != 1 || !strings.Contains(r.errOut, "holds files") {
		t.Errorf("a second plugin new: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	if r := do(t, fstest.MapFS{}, env, "plugin", "new", "connector", "acme/connector-x"); r.code != 0 {
		t.Errorf("plugin new connector against the shipped release: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	b, err := os.ReadFile(filepath.Join(dir, "connector-x", "bundle.yaml"))
	for _, want := range []string{"    - {id: notifier-webhook, plugin: aiops/notifier-webhook, roles: [api, worker], enabled: false, config: {", `"url":"https://hooks.example.com/aiops"`,
		"    - {id: signal-ingest-generic-json, plugin: aiops/signal-ingest-generic-json, roles: [api, worker], enabled: false, config: {", `"from":["app"],"to":"service"`,
		"    - {id: tool-mcp, plugin: aiops/tool-mcp, roles: [api, worker], enabled: false, config: {", `"endpoint":"https://logs.example.com/mcp"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the bundle of the pack lacks %s", want)
		}
	}
	if err != nil || strings.Count(string(b), "- {id: ") != 3 { // the instantiable plugins of the release
		t.Errorf("the bundle of the pack: %v\n%s", err, b)
	}
}

// trust add, answered by the row command-trust through the operations row, appends the
// key to trust.yaml of the home in both forms, the default root first, and answers by
// run/status.json: not-running with no process, and restart-required with the reason
// not-submitted while one runs, since the plugin manager has no trust add
// (ADR-061 decisions 17 and 20; ADR-020 decisions 5 and 13).
func TestTrustAddWritesTheHome(t *testing.T) {
	if apart(t) {
		return
	}
	dir, home := t.TempDir(), t.TempDir()
	env := map[string]string{"PWD": dir, "AIOPS_HOME": home, "AIOPS_KEY_PASSWORD": "test"}
	if r := do(t, os.DirFS("/"), env, "key", "generate", "site"); r.code != 0 {
		t.Fatalf("key generate: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	r := do(t, os.DirFS("/"), env, "trust", "add", "site.pub", "--ids", "acme/*", "--runtimes", "inproc")
	if r.code != 0 || r.out != "" || !strings.Contains(r.errOut, "not-running") {
		t.Fatalf("trust add --ids: exit %d, stdout %q; stderr:\n%s", r.code, r.out, r.errOut)
	}
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "run", "status.json"), []byte(`{"phase": "running", "profile": "dev"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r = do(t, os.DirFS("/"), env, "trust", "add", filepath.Join(dir, "site.pub"), "--distribution")
	if r.code != 0 || !strings.Contains(r.errOut, "restart-required: not-submitted") {
		t.Fatalf("trust add --distribution: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	data, err := os.ReadFile(filepath.Join(home, "trust.yaml"))
	if err != nil || !strings.Contains(string(data), "acme/*") || !strings.Contains(string(data), "inproc") ||
		!strings.Contains(string(data), "key: release") || strings.Count(string(data), "BEGIN PUBLIC KEY") != 2 {
		t.Fatalf("trust.yaml: %v\n%s", err, data)
	}
	if r := do(t, os.DirFS("/"), env, "trust", "add", "site.pub", "--ids", "aiops/*"); r.code != 1 || !strings.Contains(r.errOut, "aiops") {
		t.Errorf("a refused owner: exit %d; stderr:\n%s", r.code, r.errOut)
	}
}

// A relative $AIOPS_HOME is the home under the working directory, as aiopsctl of S1
// resolved it against $PWD and aiops resolves its home: the cli profile composes from
// it, and each command gets it as an absolute path (ADR-061 decisions 2 and 25).
func TestARelativeHomeIsUnderTheWorkingDirectory(t *testing.T) {
	if apart(t) {
		return
	}
	w := world(t)
	args := []string{"profile", "render", "--profile", "demo", "--dist", "dist", "--server", "--dump"}
	abs := do(t, w, map[string]string{"PWD": "/work", "AIOPS_HOME": "/work/home"}, args...)
	rel := do(t, w, map[string]string{"PWD": "/work", "AIOPS_HOME": "home"}, args...)
	if abs.code != 0 || rel.code != 0 || rel.out != abs.out {
		t.Errorf("render with AIOPS_HOME=home in /work: exit %d, stderr:\n%s\nwith /work/home: exit %d", rel.code, rel.errOut, abs.code)
	}
	dir := t.TempDir()
	env := map[string]string{"PWD": dir, "AIOPS_HOME": "home", "AIOPS_KEY_PASSWORD": "test"}
	if r := do(t, os.DirFS("/"), env, "key", "generate", "site"); r.code != 0 {
		t.Fatalf("key generate: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	if r := do(t, os.DirFS("/"), env, "trust", "add", "site.pub", "--ids", "acme/*"); r.code != 0 {
		t.Fatalf("trust add: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "home", "trust.yaml")); err != nil {
		t.Errorf("trust add with AIOPS_HOME=home did not write the home under the working directory: %v", err)
	}
}

// The launcher's code is mapped to the three of aiopsctl: 0 and 2 are the command's, 8 is
// a signal, and every other code is a failure of the launcher (ADR-061 decisions 10 and
// 13).
func TestExitCodeOfTheLauncher(t *testing.T) {
	for launcher, want := range map[int]int{boot.ExitOK: 0, boot.ExitRefused: 1, boot.ExitUsage: 2, boot.ExitRequired: 1,
		boot.ExitLeak: 1, boot.ExitGaveUp: 1, boot.ExitInternal: 1, boot.ExitRestore: 1, boot.ExitInterrupted: 1} {
		var b bytes.Buffer
		if got := exitCode(launcher, &b); got != want || (launcher == boot.ExitInterrupted) != strings.Contains(b.String(), "interrupted") {
			t.Errorf("launcher %d: exit %d, stderr %q; want %d", launcher, got, b.String(), want)
		}
	}
}

// A binary built without a release key boots on a home whose current distribution is the
// one it embeds, as dist use records it, and refuses to boot with no such home
// (ADR-020 decisions 12 and 13; ADR-061 decision 26).
func TestBootWithoutAReleaseKey(t *testing.T) {
	m := trustedHome(t)
	if r := doWith(t, m, map[string]string{"AIOPS_HOME": "/home"}, nil, "help"); r.code != 0 {
		t.Errorf("a trusted home: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	if r := doWith(t, m, nil, nil, "help"); r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "error: ") {
		t.Errorf("no home: exit %d, stdout %q; stderr:\n%s", r.code, r.out, r.errOut)
	}
}

// A command of a row that a layer of the home disables, as the gate detaches a denied row,
// exits 1 and names that row (ADR-061 decisions 10 and 31).
func TestCommandOfADisabledRow(t *testing.T) {
	m := trustedHome(t)
	m["home/aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: command-key, enabled: false}\n")}
	r := do(t, m, map[string]string{"AIOPS_HOME": "/home"}, "key", "generate", "k")
	if r.code != 1 || !strings.Contains(r.errOut, "\n  command-key  not mounted: ") {
		t.Fatalf("exit %d; stderr:\n%s", r.code, r.errOut)
	}
}

// A layer file of the home that stops the boot of the cli profile: aiopsctl boots once
// more with the shipped cli profile alone and the home still passed, says which file
// stopped the first boot, and dispatches; profile sanitize sets the file aside, and the
// next run boots on the home (ADR-061 decision 41).
func TestABrokenSiteLayer(t *testing.T) {
	home := t.TempDir()
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, home, signed)
	layer := filepath.Join(home, "aiops.patch.yml")
	if err := os.WriteFile(layer, []byte("- {id: clock,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AIOPS_HOME": home}
	r := doWith(t, os.DirFS("/"), env, nil, "profile", "sanitize")
	if r.code != 0 || !strings.Contains(r.errOut, "aiops.patch.yml") || !strings.Contains(r.errOut, "shipped cli profile alone") ||
		!strings.Contains(r.errOut, "set aside") {
		t.Fatalf("sanitize: exit %d; stderr:\n%s", r.code, r.errOut)
	}
	if baks, _ := filepath.Glob(layer + ".bak-*"); len(baks) != 1 {
		t.Fatalf("set aside as %v", baks)
	}
	if r := doWith(t, os.DirFS("/"), env, nil, "help"); r.code != 0 || strings.Contains(r.errOut, "shipped cli profile alone") {
		t.Fatalf("after sanitize: exit %d; stderr:\n%s", r.code, r.errOut)
	}
}

// The release ships aiops-core, aiops-cli and the cli profile; a file of the home wins
// over a shipped one (ADR-061 decision 29): a home cli profile that names a bundle the
// home lacks stops its boot, so aiopsctl says so and runs on the shipped cli profile.
func TestAHomeProfileWins(t *testing.T) {
	m := trustedHome(t)
	m["home/profiles/cli/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [aiops-core, aiops-cli, extra]\n")}
	r := do(t, m, map[string]string{"AIOPS_HOME": "/home"}, "help")
	if r.code != 0 || !strings.Contains(r.errOut, "bundles/extra/bundle.yaml") || !strings.Contains(r.errOut, "shipped cli profile alone") {
		t.Fatalf("exit %d; stderr:\n%s", r.code, r.errOut)
	}
}

// A file of the home other than a layer that stops the boot of the cli profile, its
// profile.yaml, and a layer that composes but disables the row of aiops/cli, which runs
// every command, stop no command either: aiopsctl names the file, says how to recover,
// and runs on the shipped cli profile, so help and profile sanitize still run (ADR-061
// decision 41). Sanitize, which sets aside neither, then exits 1 saying that the cli
// profile of the home still does not compose.
func TestABrokenHomeCLIProfile(t *testing.T) {
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ file, data, want string }{
		"a malformed profile.yaml":               {"profiles/cli/profile.yaml", "bundles: [aiops-core, aiops-cli\n", "mv %[1]s/profiles/cli/profile.yaml %[1]s/profiles/cli/profile.yaml.bak"},
		"a site layer that disables the cli row": {"aiops.patch.yml", "- {id: cli, enabled: false}\n", "disables the row of aiops/cli"},
	} {
		home := t.TempDir()
		trusted.Write(t, home, signed)
		if err := writeFiles(home, map[string]string{c.file: c.data}); err != nil {
			t.Fatal(err)
		}
		want := strings.ReplaceAll(c.want, "%[1]s", home)
		for _, args := range [][]string{{"help"}, {"profile", "sanitize"}} {
			r := doWith(t, os.DirFS("/"), map[string]string{"AIOPS_HOME": home}, nil, args...)
			ran := r.code == 0
			if args[0] == "profile" {
				ran = r.code == 1 && strings.Contains(r.errOut, "cli still does not compose")
			}
			if !ran || !strings.Contains(r.errOut, want) || !strings.Contains(r.errOut, "shipped cli profile alone") {
				t.Errorf("%s, %q: exit %d; stderr:\n%s", name, args, r.code, r.errOut)
			}
		}
	}
}

// terminal is a pseudo-terminal: what a program writes to tty is read from master.
func terminal(t *testing.T) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("this machine gives no terminal: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	var locked, n int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&locked))); errno != 0 {
		t.Fatal(errno)
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); errno != 0 {
		t.Fatal(errno)
	}
	if tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		t.Fatal(err)
	}
	return master, tty
}

// Behind the output of a command one line says that a newer version is out, once and at a terminal alone: a
// command whose output or whose errors go into a pipe, as those of a script, says nothing of it (ADR-069
// decision 5).
func TestANewerVersionIsToldAtATerminalAlone(t *testing.T) {
	d, err := released()
	if err != nil {
		t.Fatal(err)
	}
	d.Release = &boot.Release{KeyID: "test-release"}
	home := t.TempDir()
	if err := runfile.Write(runfile.Dir(home), "update-check.json", []byte(`{"version":"0.1.1","latest":"0.1.2"}`)); err != nil {
		t.Fatal(err)
	}
	const line = "aiops 0.1.2 is out, and this site runs 0.1.1: https://github.com/mutex-solutions/aiops-platform/releases/tag/v0.1.2"
	for name, c := range map[string]struct{ outPiped, errPiped, tells bool }{"a terminal": {tells: true}, "the output in a pipe": {outPiped: true}, "the errors in a pipe": {errPiped: true}} {
		master, tty := terminal(t)
		from, pipe, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		out, errOut := tty, tty
		if c.outPiped {
			out = pipe
		}
		if c.errPiped {
			errOut = pipe
		}
		var seen, piped bytes.Buffer
		read := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(&seen, master); read <- struct{}{} }() // ends with an error once the terminal is closed
		go func() { _, _ = io.Copy(&piped, from); read <- struct{}{} }()
		run(t.Context(), []string{"nope"}, process{In: strings.NewReader(""), Out: out, Err: errOut, Environ: []string{"AIOPS_HOME=" + home}, Dir: "/", Files: os.DirFS("/")}, d)
		_, _ = tty.Close(), pipe.Close()
		<-read
		<-read
		_ = from.Close()
		if seen.Len()+piped.Len() == 0 {
			t.Errorf("%s: the command said nothing", name)
		}
		if strings.HasSuffix(seen.String(), "\n"+line+"\r\n") != c.tells || strings.Count(seen.String(), line) > 1 || strings.Contains(piped.String(), line) {
			t.Errorf("%s: the terminal shows\n%s\nand the pipe has\n%s", name, seen.String(), piped.String())
		}
	}
}
