// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// Boot and the runner container of Suite (ADR-061 decisions 47, 55, 76 and 78 to 85;
// ADR-047 decisions 15 and 69; G3-D14, G3-D37, G3-D40). The T1 cases run each on a
// runtime that answers as Docker Engine 29.10.0 and the rootless Podman 6.1.3 of the runs
// of ADR-047 and ADR-061 answered, and record the lines that each runs.

const runnerRef = "registry.test/site/aiops@sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"

// elfOf is a minimal ELF file of the machine m, which names the interpreter interp where
// it is not "".
func elfOf(m elf.Machine, interp string) []byte {
	var b bytes.Buffer
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(m), Version: 1, Phoff: 64, Ehsize: 64, Phentsize: 56, Shentsize: 64}
	copy(h.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	var ps []elf.Prog64
	if interp != "" {
		ps = append(ps, elf.Prog64{Type: uint32(elf.PT_INTERP), Off: 64 + 56, Filesz: uint64(len(interp) + 1), Memsz: uint64(len(interp) + 1)})
	}
	h.Phnum = uint16(len(ps))
	_ = binary.Write(&b, binary.LittleEndian, h)
	for _, p := range ps {
		_ = binary.Write(&b, binary.LittleEndian, p)
	}
	if interp != "" {
		b.WriteString(interp + "\x00")
	}
	return b.Bytes()
}

// exited is the error of a program that exited with code.
type exited int

func (e exited) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exited) ExitCode() int { return int(e) }

// runner is the fake runtime of a case of Run or Boot.
type runner struct {
	t          testing.TB
	podman     bool
	rootful    bool
	held       bool   // the runtime holds the image under the reference
	platform   string // the platform of the image
	status     int    // the exit of the runner container
	report     string // what the runner writes, "" for nothing
	block      bool   // the runner runs until the context ends
	calls      []string
	env        []string               // what the calls add to the environment
	seen       map[string]fs.FileMode // the files of the run directory as the runner found them, by path under it
	dirs       []string               // the run directory and the directory of the binary that the runner bound
	removed    bool                   // the container was removed
	exists     bool                   // a kernel container of the home exists
	labels     map[string]string      // the labels of the kernel container that run -d made
	bootStatus string                 // what the kernel container writes to run/status.json at run -d, "" for nothing
	failRun    bool                   // run -d fails before it makes a container
	failNet    bool                   // podman network create fails
	// sockRootful: the socket that docker reaches is rootful Podman, while podman info
	// reports the rootless store of the user that runs it
	sockRootful bool
}

// labelArg matches a field of the format of container inspect that reads a label.
var labelArg = regexp.MustCompile(`\{\{index \.Config\.Labels "([^"]+)"\}\}`)

func newRunner(t testing.TB) *runner {
	return &runner{t: t, held: true, platform: "linux/amd64", report: `{"Definitions":[{"Name":"echoers","Revision":5,"Halves":["obligations"]}]}`}
}

// mountSrc returns the source of the --mount of args whose target is dst.
func mountSrc(args []string, dst string) string {
	for i, a := range args {
		if i > 0 && args[i-1] == "--mount" && strings.Contains(a, "dst="+dst) {
			for _, f := range strings.Split(a, ",") {
				if s, ok := strings.CutPrefix(strings.Trim(f, `"`), "src="); ok {
					return s
				}
			}
		}
	}
	return ""
}

func (f *runner) exec(ctx context.Context, c Cmd) ([]byte, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	f.calls, f.env = append(f.calls, line), append(f.env, c.Env...)
	a := c.Args
	switch {
	case line == "docker version --format {{json .Server}}":
		if f.podman {
			return []byte(podmanServer), nil
		}
		return []byte(dockerServer), nil
	case line == "podman info --format {{.Host.Security.Rootless}}":
		return []byte(fmt.Sprintf("%t\n", !f.rootful)), nil
	case line == "docker info --format {{json .SecurityOptions}}":
		if f.podman && !f.rootful && !f.sockRootful {
			return []byte(`["name=seccomp,profile=default","name=rootless"]` + "\n"), nil
		}
		return []byte(`["name=seccomp,profile=default"]` + "\n"), nil
	case a[0] == "image" && a[1] == "inspect":
		if !f.held {
			return nil, errors.New("exit status 1: Error response from daemon: No such image: " + a[len(a)-1])
		}
		// The runtimes report an image in RepoDigests by its digest, with the tag of the
		// reference given dropped (ADR-061 row RD-IMAGE).
		name, dgst, _ := strings.Cut(a[len(a)-1], "@")
		if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
			name = name[:i]
		}
		return []byte(`["` + name + "@" + dgst + `"] ` + f.platform + "\n"), nil
	case a[0] == "run" && slices.Contains(a, "-d"):
		if f.failRun {
			return nil, fmt.Errorf("%w: Error: cannot find mappings for user: no subuid ranges found", exited(125))
		}
		f.exists, f.labels = true, map[string]string{}
		for i, x := range a[1:] {
			if k, v, ok := strings.Cut(x, "="); ok && a[i] == "--label" {
				f.labels[k] = v
			}
		}
		if f.bootStatus != "" {
			for _, x := range a {
				if home, ok := strings.CutPrefix(x, "AIOPS_HOME="); ok {
					p := filepath.Join(home, "run", "status.json")
					_ = errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(f.bootStatus), 0o600))
				}
			}
		}
		return []byte("0123\n"), nil
	case a[0] == "run":
		run := mountSrc(a, RunMount)
		f.seen, f.dirs = map[string]fs.FileMode{}, []string{run, mountSrc(a, SuiteMount)}
		_ = filepath.WalkDir(run, func(p string, d fs.DirEntry, err error) error {
			if err == nil {
				info, _ := d.Info()
				rel, _ := filepath.Rel(run, p)
				f.seen[rel] = info.Mode()
			}
			return nil
		})
		if bin := mountSrc(a, SuiteMount); bin != "" {
			if info, err := os.Stat(filepath.Join(bin, SuiteBinary)); err == nil {
				f.seen["binary"] = info.Mode()
			}
		}
		if f.block {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if f.report != "" {
			_ = os.WriteFile(filepath.Join(run, "report.json"), []byte(f.report), 0o600)
		}
		if f.status != 0 {
			return nil, fmt.Errorf("%w: the runner", exited(f.status))
		}
		return nil, nil
	case a[0] == "rm" && a[1] == "-f":
		f.removed = true
		return nil, nil
	case a[0] == "container" && a[1] == "inspect":
		if !f.exists {
			return nil, errors.New("exit status 1: Error: No such container: " + a[len(a)-1])
		}
		labels := f.labels
		if labels == nil { // a kernel container that the case made before Boot
			labels = map[string]string{"org.aiops.boot.pulled": "true"}
		}
		out := labelArg.ReplaceAllStringFunc(a[3], func(m string) string { return labels[labelArg.FindStringSubmatch(m)[1]] })
		return []byte(strings.NewReplacer("{{.Config.Image}}", runnerRef, "{{.Id}}", "0123").Replace(out) + "\n"), nil
	case a[0] == "stop", a[0] == "start":
		return nil, nil
	case a[0] == "network" && a[1] == "create" && f.failNet:
		return nil, errors.New("exit status 125: Error: netavark: no subnet left")
	case a[0] == "network" && a[1] == "rm" && f.failNet:
		return nil, errors.New("exit status 125: Error: unable to find network with name or ID " + a[len(a)-1] + ": network not found")
	case a[0] == "pull", a[0] == "network", a[0] == "image" && a[1] == "rm":
		return nil, nil
	}
	return nil, fmt.Errorf("the fake runtime runs no %s", line)
}

// run runs q on f.
func (f *runner) run(ctx context.Context, q Runner) (launch.SuiteReport, error) {
	return Runtime{Exec: f.exec}.Run(ctx, q)
}

// request is the run of a case: the binary for the platform of the image, and the files
// of the run directory.
func request() Runner {
	return Runner{Image: runnerRef, Network: caseUnit, Binary: elfOf(elf.EM_X86_64, ""), Test: "^TestSuites$/^(echoers)$",
		Files: map[string][]byte{"plugin.yaml": []byte("id: acme/echo-remote\n"), "kernel/key.pem": []byte("key"), "address": []byte(caseUnit + ":7443\n")}}
}

// The runner container: from the reference with --pull=never, as the user of this
// process by number, with --userns=keep-id and --http-proxy=false on rootless Podman, no capability, no gain of
// privilege, a read-only root, the network of the unit alone, the run directory at
// /run/aiops as its one writable bind, the directory of the binary read-only at
// /aiops-suite, the binary as its first process and AIOPS_REMOTE_RUN alone in its
// environment; the run directory of mode 0700 with its files of mode 0600; the report
// read; and the container and both directories removed, with no image removed.
func TestRunnerContainer(t *testing.T) {
	for _, podman := range []bool{false, true} {
		f := newRunner(t)
		f.podman = podman
		rep, err := f.run(t.Context(), request())
		if err != nil || len(rep.Definitions) != 1 || rep.Definitions[0].Revision != 5 {
			t.Fatalf("Run on Podman %t = %+v, %v", podman, rep, err)
		}
		prog, keep := "docker", ""
		if podman {
			prog, keep = "podman", " --userns=keep-id --http-proxy=false"
		}
		i := slices.IndexFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, prog+" run ") })
		if i < 0 {
			t.Fatalf("Run ran no %s run: %q", prog, f.calls)
		}
		want := fmt.Sprintf(`^%s run --name aiops-runner-[0-9a-f]{16} --pull=never --network %s --user %d:%d%s --cap-drop ALL --security-opt no-new-privileges --read-only `+
			`--mount type=bind,src=\S+,dst=/run/aiops --mount type=bind,readonly,src=\S+,dst=/aiops-suite --entrypoint /aiops-suite/runtime-remote.test `+
			`-e AIOPS_REMOTE_RUN=/run/aiops %s -test.count=1 -test.run=\^TestSuites\$/\^\(echoers\)\$$`, prog, caseUnit, os.Getuid(), os.Getgid(), keep, strings.ReplaceAll(runnerRef, ".", `\.`))
		if !regexpMatch(want, f.calls[i]) {
			t.Errorf("the runner container on Podman %t:\n%s\nwant the form\n%s", podman, f.calls[i], want)
		}
		if f.seen["."] != fs.ModeDir|0o700 || f.seen["plugin.yaml"] != 0o600 || f.seen["kernel/key.pem"] != 0o600 || f.seen["kernel"] != fs.ModeDir|0o700 ||
			f.seen["address"] != 0o600 || f.seen["binary"] != 0o500 || len(f.seen) != 6 {
			t.Errorf("the runner found %v; want the run directory 0700 with its files 0600 and the binary 0500 apart", f.seen)
		}
		if !f.removed || slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "image rm") }) {
			t.Errorf("after the run: removed %t, the calls %q; want the container removed and no image", f.removed, f.calls)
		}
	}
}

// regexpMatch reports whether s matches the regular expression re.
func regexpMatch(re, s string) bool {
	ok, err := regexp.MatchString(re, s)
	return err == nil && ok
}

// What the runner container cannot run is not-run under launch.ErrNoImage, the reason in
// the form of ADR-061 decision 84, with nothing started: a reference that is a path or
// names no digest, a reference that the runtime does not hold, a binary of another
// machine than the platform of the image, and a binary that names an interpreter; and
// rootful Podman is launch.ErrNoRuntime (G3-D14).
func TestRunnerRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(f *runner, q *Runner)
		want error
		text string
	}{
		{"a path", func(_ *runner, q *Runner) { q.Image = "/var/lib/aiops/image" }, launch.ErrNoImage, "no kernel image: /var/lib/aiops/image: "},
		{"a tag", func(_ *runner, q *Runner) { q.Image = "registry.test/site/aiops:1" }, launch.ErrNoImage, "no kernel image: registry.test/site/aiops:1: "},
		{"not held", func(f *runner, _ *Runner) { f.held = false }, launch.ErrNoImage, "no kernel image: " + runnerRef + ": the container runtime holds no image"},
		{"another machine", func(_ *runner, q *Runner) { q.Binary = elfOf(elf.EM_AARCH64, "") }, launch.ErrNoImage, "the binary is for the machine EM_AARCH64, and the image is for linux/amd64"},
		{"an interpreter", func(_ *runner, q *Runner) { q.Binary = elfOf(elf.EM_X86_64, "/lib64/ld-linux-x86-64.so.2") },
			launch.ErrNoImage, "the binary names the interpreter /lib64/ld-linux-x86-64.so.2"},
		{"rootful Podman", func(f *runner, _ *Runner) { f.podman, f.rootful = true, true }, launch.ErrNoRuntime,
			"no container runtime: podman: rootful Podman runs no unit of remote code"},
	} {
		f, q := newRunner(t), request()
		c.edit(f, &q)
		_, err := f.run(t.Context(), q)
		if !errors.Is(err, c.want) || err == nil || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: Run = %v; want %v with %q", c.name, err, c.want, c.text)
		}
		if slices.ContainsFunc(f.calls, func(l string) bool { return strings.Contains(l, " run ") }) {
			t.Errorf("%s: a container started: %q", c.name, f.calls)
		}
	}
}

// A registry named by an IPv6 literal with its port, as dist use writes it into
// image.yaml and the runtime reads it, and a registry host in capitals, which the
// grammar of a reference admits, give a reference of a registry by digest (ADR-061
// decision 81).
func TestRunnerReadsAReferenceOfAnIPv6Registry(t *testing.T) {
	_, d, _ := strings.Cut(runnerRef, "@")
	for _, ref := range []string{"[::1]:5000/site/aiops@" + d, "[2001:db8::1]:5000/site/aiops@" + d, "Registry.Test/site/aiops@" + d} {
		f := newRunner(t)
		if err := (Runtime{Exec: f.exec}).Preflight(t.Context(), ref, elfOf(elf.EM_X86_64, "")); err != nil {
			t.Errorf("Preflight(%s) = %v; want nil", ref, err)
		}
	}
}

// On Podman the runner container and the kernel container of Boot get no variable of
// the proxy of the environment of aiopsctl, which podman run copies into a container
// unless --http-proxy=false says otherwise: the environment of the runner holds
// AIOPS_REMOTE_RUN alone, and the form of the kernel container needs no other variable
// (ADR-061 decision 76; ADR-047 decision 15).
func TestPodmanCopiesNoProxyVariable(t *testing.T) {
	f := newRunner(t)
	f.podman = true
	if _, err := f.run(t.Context(), request()); err != nil {
		t.Fatal(err)
	}
	b := newRunner(t)
	b.podman, b.held = true, false
	if _, err := (Runtime{Exec: b.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke"}); err != nil {
		t.Fatal(err)
	}
	for _, calls := range [][]string{f.calls, b.calls} {
		if i := slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, "podman run ") }); i < 0 || !strings.Contains(calls[i], " --http-proxy=false ") {
			t.Errorf("podman run without --http-proxy=false: %q", calls)
		}
	}
}

// A run that did not happen is launch.ErrNoRun with the reason of ADR-061 decision 85: an
// exit of 125 or above, or no report; an exit below 125 with a report is a run whose
// report the part returns. The container is removed in each case.
func TestRunnerDidNotRun(t *testing.T) {
	f := newRunner(t)
	f.status = 125
	if _, err := f.run(t.Context(), request()); !errors.Is(err, launch.ErrNoRun) || !strings.HasPrefix(err.Error(), "no suite run: exit 125: ") || !f.removed {
		t.Errorf("an exit of 125: %v, removed %t; want ErrNoRun naming the exit", err, f.removed)
	}
	f = newRunner(t)
	f.status, f.report = 1, ""
	if _, err := f.run(t.Context(), request()); !errors.Is(err, launch.ErrNoRun) || err.Error() != "no suite run: exit 1: no report" || !f.removed {
		t.Errorf("no report: %v, removed %t; want %q", err, f.removed, "no suite run: exit 1: no report")
	}
	f = newRunner(t)
	f.status, f.report = 1, `{"Definitions":[{"Name":"echoers","Revision":5,"Halves":["obligations"],"Failed":["echoers/echo"]}]}`
	if rep, err := f.run(t.Context(), request()); err != nil || len(rep.Definitions) != 1 || !slices.Equal(rep.Definitions[0].Failed, []string{"echoers/echo"}) {
		t.Errorf("an exit of 1 with a report: %+v, %v; want the failed obligation", rep, err)
	}
}

// A run past its bound, or interrupted, ends with the error of its context, its runner
// container removed on a context of its own, and both directories removed.
func TestRunnerBound(t *testing.T) {
	f := newRunner(t)
	f.block = true
	ctx, cancel := context.WithTimeout(t.Context(), 50*1000*1000)
	defer cancel()
	_, err := f.run(ctx, request())
	if !errors.Is(err, context.DeadlineExceeded) || !f.removed {
		t.Errorf("a run past its bound: %v, removed %t; want the deadline and the container removed", err, f.removed)
	}
	// The directories of this run alone, which the runner bound: other runs of the host
	// make theirs in the same temporary directory.
	if len(f.dirs) != 2 || f.dirs[0] == "" || f.dirs[1] == "" {
		t.Fatalf("the runner bound %q; want the run directory and the directory of the binary", f.dirs)
	}
	for _, d := range f.dirs {
		if _, err := os.Stat(d); err == nil {
			t.Errorf("the directory %s of the run is left", d)
		}
	}
}

// Where the host has SELinux, each directory of the run is labelled container_file_t at
// s0 while it is empty, and the label read back (ADR-061 decision 83); a label that
// reads back otherwise fails the run with nothing started.
func TestRunnerLabel(t *testing.T) {
	labels := map[string]string{}
	var empty []bool
	selinux, getLabel, setLabel = func() bool { return true }, func(p string) (string, error) {
		if l, ok := labels[p]; ok {
			return l, nil
		}
		return "unconfined_u:object_r:user_tmp_t:s0", nil
	}, func(p, l string) error {
		es, _ := os.ReadDir(p)
		empty, labels[p] = append(empty, len(es) == 0), l
		return nil
	}
	defer func() { selinux, getLabel, setLabel = selinuxfs, getxattr, setxattr }()
	f := newRunner(t)
	if _, err := f.run(t.Context(), request()); err != nil || len(labels) != 2 || !slices.Equal(empty, []bool{true, true}) {
		t.Errorf("Run on SELinux: %v, labels %v, empty %v; want both directories labelled while empty", err, labels, empty)
	}
	for p, l := range labels {
		if l != "unconfined_u:object_r:container_file_t:s0" {
			t.Errorf("%s is labelled %q", p, l)
		}
	}
	setLabel = func(string, string) error { return errors.New("operation not permitted") }
	f = newRunner(t)
	if _, err := f.run(t.Context(), request()); err == nil || !strings.Contains(err.Error(), "container_file_t") ||
		slices.ContainsFunc(f.calls, func(l string) bool { return strings.Contains(l, " run ") }) {
		t.Errorf("a refused label: %v, calls %q; want the run refused with nothing started", err, f.calls)
	}
}

// Boot: start pulls the image where the runtime does not hold it and runs it in the
// container form of ADR-047 decision 15 on both runtimes on the internal store network
// aiops-kernel-<hash> that it makes, with the user kept on Podman; rootful Podman is
// refused; state reads run/status.json; stop removes the container, the network and the
// image that start pulled.
func TestBoot(t *testing.T) {
	for _, podman := range []bool{false, true} {
		f := newRunner(t)
		f.podman, f.held = podman, false
		home := t.TempDir()
		r := Runtime{Exec: f.exec}
		st, err := r.Boot(t.Context(), launch.BootRequest{Action: "start", Image: "oci://" + runnerRef, Home: home, Profile: "smoke"})
		name := kernelName(home)
		if err != nil || st.Container != name {
			t.Fatalf("Boot start on Podman %t = %+v, %v", podman, st, err)
		}
		prog, net, more := "docker", name, ""
		if podman {
			prog, net, more = "podman", name, " --userns=keep-id --http-proxy=false --security-opt label=disable"
		}
		patch := patchDir(t, f.calls)
		want := []string{"docker pull " + runnerRef, prog + " network create --internal " + name}
		want = append(want, fmt.Sprintf("%s run -d --name %s --pull=never --network %s --label org.aiops.boot.pulled=true --label org.aiops.boot.patch=%s --label org.aiops.boot.network=%s%s --user %d:%d "+
			"--mount type=bind,readonly,src=%s,dst=%s --mount type=bind,src=%s/run,dst=%s/run --mount type=bind,readonly,src=%s,dst=%s "+
			"-e AIOPS_HOME=%s %s --profile smoke --home %s --patch %s/smoke.patch.yml", prog, name, net, patch, name, more, os.Getuid(), os.Getgid(),
			home, home, home, home, patch, patch, home, runnerRef, home, patch))
		for _, w := range want {
			if !slices.Contains(f.calls, w) {
				t.Errorf("Boot start on Podman %t ran no\n%s\nin\n%s", podman, w, strings.Join(f.calls, "\n"))
			}
		}
		if b, err := os.ReadFile(filepath.Join(patch, "smoke.patch.yml")); err != nil || !bytes.Contains(b, []byte("{id: reload-socket, enabled: false}")) {
			t.Errorf("the patch of Boot: %q, %v", b, err)
		}
		status, _ := json.Marshal(map[string]any{"phase": "running", "rows": []any{map[string]any{"id": "echoer-remote:echoer-remote", "state": "ACTIVE"},
			map[string]any{"id": "clock", "state": "PENDING", "waitsFor": []string{"x"}}}})
		if err := os.WriteFile(filepath.Join(home, "run", "status.json"), status, 0o600); err != nil {
			t.Fatal(err)
		}
		if st, err := r.Boot(t.Context(), launch.BootRequest{Action: "state", Home: home}); err != nil || len(st.Rows) != 2 || st.Rows[0].State != "ACTIVE" ||
			!slices.Equal(st.Rows[1].WaitsFor, []string{"x"}) {
			t.Errorf("Boot state = %+v, %v", st, err)
		}
		f.calls = nil
		if _, err := r.Boot(t.Context(), launch.BootRequest{Action: "stop", Home: home}); err != nil {
			t.Errorf("Boot stop: %v", err)
		}
		for _, w := range []string{prog + " rm -f " + name, prog + " image rm " + runnerRef} {
			if !slices.Contains(f.calls, w) {
				t.Errorf("Boot stop on Podman %t ran no %q: %q", podman, w, f.calls)
			}
		}
		if !slices.Contains(f.calls, prog+" network rm -f "+name) {
			t.Errorf("Boot stop on Podman %t left the network %s: %q", podman, name, f.calls)
		}
		if _, err := os.Stat(patch); err == nil {
			t.Errorf("Boot stop left %s", patch)
		}
	}
	f := newRunner(t)
	f.podman, f.rootful = true, true
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke"}); !errors.Is(err, launch.ErrNoRuntime) {
		t.Errorf("Boot on rootful Podman: %v; want ErrNoRuntime", err)
	}
}

// patchDir is the directory of the --patch file of the kernel container that calls ran.
func patchDir(t testing.TB, calls []string) string {
	t.Helper()
	i := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, " run -d ") })
	_, p, ok := strings.Cut(calls[max(i, 0)], " --patch ")
	if i < 0 || !ok {
		t.Fatalf("Boot start ran no kernel container with a patch: %q", calls)
	}
	return filepath.Dir(p)
}

// Boot start writes the patch into a directory that it makes, of mode 0700 and new: a
// directory of the kernel's name that another user made in the shared temporary
// directory, with a link at the name of the patch, is neither written through nor bound
// (ADR-047 decision 14); stop removes the directory that start made.
func TestBootPatchDirectoryIsItsOwn(t *testing.T) {
	home := t.TempDir()
	planted := filepath.Join(os.TempDir(), kernelName(home))
	victim := filepath.Join(t.TempDir(), "victim")
	t.Cleanup(func() { _ = os.RemoveAll(planted) })
	if err := errors.Join(os.Mkdir(planted, 0o700), os.Chmod(planted, 0o777), os.WriteFile(victim, []byte("precious"), 0o600),
		os.Symlink(victim, filepath.Join(planted, "smoke.patch.yml"))); err != nil {
		t.Fatal(err)
	}
	f := newRunner(t)
	r := Runtime{Exec: f.exec}
	if _, err := r.Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke"}); err != nil {
		t.Fatalf("Boot start: %v", err)
	}
	patch := patchDir(t, f.calls)
	st, err := os.Lstat(patch)
	if b, _ := os.ReadFile(victim); string(b) != "precious" || patch == planted || err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Errorf("Boot start wrote the patch at %s (%v, %v), and the planted link's target reads %q", patch, st, err, b)
	}
	if _, err := r.Boot(t.Context(), launch.BootRequest{Action: "stop", Home: home}); err != nil {
		t.Errorf("Boot stop: %v", err)
	}
	if _, err := os.Stat(patch); patch != planted && err == nil {
		t.Errorf("Boot stop left %s", patch)
	}
}

// Boot start that pulled the image and then fails before the kernel container exists, at
// the network on Podman or at the create, removes the image that it pulled, as stop
// removes it once the container exists (ADR-061 decision 55, its note of 2026-12-09).
func TestBootRemovesThePulledImageOnAFailure(t *testing.T) {
	for _, c := range []struct {
		podman, failNet bool
	}{{false, false}, {true, false}, {true, true}} {
		f := newRunner(t)
		f.podman, f.held, f.failRun, f.failNet = c.podman, false, true, c.failNet
		prog := "docker"
		if c.podman {
			prog = "podman"
		}
		r := Runtime{Exec: f.exec}
		home := t.TempDir()
		if _, err := r.Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke"}); err == nil {
			t.Errorf("Boot start on Podman %t with a failure: no error", c.podman)
		}
		_, _ = r.Boot(t.Context(), launch.BootRequest{Action: "stop", Home: home})
		if !slices.Contains(f.calls, prog+" image rm "+runnerRef) {
			t.Errorf("Boot on Podman %t, the network failing %t, left the image that it pulled: %q", c.podman, c.failNet, f.calls)
		}
	}
}

// A Boot start whose network create fails removes no network and reports the
// create error alone: the network may have existed before this start, and the undo
// removes only the network that this start created (ADR-061 decision 55; s2b report
// §4 (bv)).
// The test stores of the request reach the kernel container as the two variables of the
// suites, each by its name alone, and a store that is not given as none (ADR-064 decision 36;
// ADR-047 decision 15).
func TestBootPassesTheTestStores(t *testing.T) {
	for _, q := range []launch.BootRequest{{DSN: "postgres://db/x", S3: "http://id:secret@s3/b"}, {S3: "http://id:secret@s3/b"}, {}} {
		f := newRunner(t)
		q.Action, q.Image, q.Home, q.Profile, q.Network = "start", runnerRef, t.TempDir(), "smoke", "aiops-run-1"
		if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		calls := strings.Join(f.calls, "\n")
		if strings.Contains(calls, " -e AIOPS_TEST_DSN ") != (q.DSN != "") || strings.Contains(calls, " -e AIOPS_TEST_S3 ") != (q.S3 != "") ||
			strings.Contains(calls, "://") || slices.Contains(f.env, "AIOPS_TEST_DSN="+q.DSN) != (q.DSN != "") || slices.Contains(f.env, "AIOPS_TEST_S3="+q.S3) != (q.S3 != "") {
			t.Errorf("Boot with DSN %q and S3 %q ran %s with %q", q.DSN, q.S3, calls, f.env)
		}
	}
}

func TestBootNetworkCreateFailureRemovesNoNetwork(t *testing.T) {
	for _, podman := range []bool{false, true} {
		f := newRunner(t)
		f.podman, f.held, f.failNet = podman, false, true
		prog := "docker"
		if podman {
			prog = "podman"
		}
		home := t.TempDir()
		name := kernelName(home)
		_, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke"})
		create := prog + " network create --internal " + name
		want := create + ": exit status 125: Error: netavark: no subnet left"
		if err == nil || err.Error() != want || slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "network rm") }) {
			t.Errorf("Boot start with a failed network create on Podman %t = %v, calls %q; want %q and no network removal", podman, err, f.calls, want)
		}
	}
}

// pull reports whether the runtime held the image of the unit under its reference before
// it pulled, and pulls only where it did not; stop with RemoveImage removes that image.
func TestUnitPullAndRemoveImage(t *testing.T) {
	for _, held := range []bool{false, true} {
		w := newWorld(t)
		w.held = held
		r, err := w.unit("pull")
		if err != nil || r.Held != held || w.ran("docker pull") == held {
			t.Errorf("pull with the image held %t: Held %t, %v, calls %q", held, r.Held, err, w.calls)
		}
	}
	w := newWorld(t)
	r := Runtime{Exec: w.exec, UID: func(int) (int, error) { return w.uid, nil }, Addrs: func() ([]netip.Addr, error) { return nil, nil }}
	if _, err := r.Unit(t.Context(), launch.UnitRequest{Home: w.home, ID: caseID, Action: "stop", RemoveImage: true}); err != nil || !w.ran("docker image rm "+caseRef) {
		t.Errorf("stop with RemoveImage: %v, calls %q", err, w.calls)
	}
}

// pull removes the image it pulled when the second held check fails, before it returns,
// and joins a removal error to the error it returns (ADR-061 decision 54, its note of
// 2026-12-09; s2b report §4 (bx) O10).
func TestUnitPullRemovesTheImageItPulledWhenTheSecondCheckFails(t *testing.T) {
	for _, fail := range []bool{false, true} {
		w := newWorld(t)
		w.pullUnheld, w.failImageRm = true, fail
		_, err := w.unit("pull")
		rm := slices.Index(w.calls, "docker image rm "+caseRef)
		pull := slices.Index(w.calls, "docker pull "+caseRef)
		if err == nil || !strings.Contains(err.Error(), "after the pull") || pull < 0 || rm < pull || w.held || fail && !strings.Contains(err.Error(), "image is in use") {
			t.Errorf("pull with a failed removal %t: %v, ran %q, held %t; want the error, the image removed after the pull, and the removal error kept", fail, err, w.calls, w.held)
		}
	}
}

// stop with RemoveImage removes the image that the run pulled also where the container
// of the unit name is the instance of another home, which it leaves running: plugin
// smoke refused at its start on a name that the engine holds leaves no image of its
// pull (ADR-061 decision 55, its note of 2026-12-09).
func TestUnitStopRemovesThePulledImageOnAHeldName(t *testing.T) {
	w := newWorld(t)
	w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", project: caseUnit, running: true, pid: 3,
		mounts: []mount{{"bind", "/another-site/remote/instances/acme/echo-remote", "/aiops/identity", false}}, networks: []string{caseUnit}})
	if _, err := w.unit("pull"); err != nil {
		t.Fatal(err)
	}
	r := Runtime{Exec: w.exec, UID: func(int) (int, error) { return w.uid, nil }, Addrs: func() ([]netip.Addr, error) { return nil, nil }}
	_, err := r.Unit(t.Context(), launch.UnitRequest{Home: w.home, ID: caseID, Action: "stop", RemoveImage: true})
	if err != nil || !w.ran("docker image rm "+caseRef) || w.held || w.ran("docker rm") || !w.box(caseUnit).running {
		t.Errorf("stop with RemoveImage on the instance of another home: %v, calls %q; want no error, the image removed and that instance left", err, w.calls)
	}
}

// Boot start of a home whose kernel container exists stops it, removes the status that
// its stop wrote, and starts it again, on the networks that it was attached to since; it
// pulls, creates and runs nothing else.
func TestBootStartsAgain(t *testing.T) {
	for _, podman := range []bool{false, true} {
		f := newRunner(t)
		f.podman, f.exists = podman, true
		home := t.TempDir()
		status := filepath.Join(home, "run", "status.json")
		if err := errors.Join(os.MkdirAll(filepath.Dir(status), 0o700), os.WriteFile(status, []byte(`{"phase":"stopped"}`), 0o600)); err != nil {
			t.Fatal(err)
		}
		st, err := Runtime{Exec: f.exec}.Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke"})
		prog, name := "docker", kernelName(home)
		if podman {
			prog = "podman"
		}
		stop, start := slices.Index(f.calls, prog+" stop "+name), slices.Index(f.calls, prog+" start "+name)
		if err != nil || st.Container != name || stop < 0 || start < stop || slices.ContainsFunc(f.calls, func(c string) bool {
			return strings.Contains(c, " run ") || strings.Contains(c, " pull ") || strings.Contains(c, "network create")
		}) {
			t.Errorf("Boot start on Podman %t of a kernel container that exists = %+v, %v, calls %q; want a stop and a start alone", podman, st, err, f.calls)
		}
		if _, err := os.Stat(status); err == nil {
			t.Errorf("Boot start on Podman %t left the status of the stopped boot", podman)
		}
	}
}

// Boot start honours Bound: it waits for the boot to settle and answers the rows of
// run/status.json, and fails when the boot does not settle within Bound
// (s2b-report §4 (aw) 6; ADR-061 decision 55).
func TestBootStartHonoursBound(t *testing.T) {
	home := t.TempDir()
	f := newRunner(t)
	f.bootStatus = `{"phase":"running","rows":[{"id":"echoer:echoer","state":"ACTIVE"}]}`
	st, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", Bound: time.Minute})
	if err != nil || len(st.Rows) != 1 || st.Rows[0].ID != "echoer:echoer" || st.Rows[0].State != "ACTIVE" {
		t.Errorf("Boot start with a settled status = %+v, %v; want the row of the status", st, err)
	}
	start := time.Now()
	st, err = (Runtime{Exec: newRunner(t).exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke", Bound: 20 * time.Millisecond})
	if err == nil || len(st.Rows) != 0 || time.Since(start) < 20*time.Millisecond || !strings.Contains(err.Error(), "20ms") {
		t.Errorf("Boot start with no status within 20ms = %+v, %v after %s; want an error naming the bound after it passed", st, err, time.Since(start))
	}
}

// Boot start on a fresh home removes a stale run/status.json before it runs the container,
// so the wait reads the new boot alone (s1-operations O3; ADR-061 decision 55).
func TestBootStartRemovesStaleStatusOnAFreshHome(t *testing.T) {
	home := t.TempDir()
	status := filepath.Join(home, "run", "status.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(status), 0o700), os.WriteFile(status,
		[]byte(`{"phase":"running","rows":[{"id":"stale:stale","state":"ACTIVE"}]}`), 0o600)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	st, err := (Runtime{Exec: newRunner(t).exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", Bound: 20 * time.Millisecond})
	if err == nil || len(st.Rows) != 0 || time.Since(start) < 20*time.Millisecond || !strings.Contains(err.Error(), "20ms") {
		t.Errorf("Boot start with a stale status = %+v, %v after %s; want the stale status gone and an error naming the bound", st, err, time.Since(start))
	}
	if _, serr := os.Stat(status); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("Boot start of a fresh home left the stale status: %v", serr)
	}
}

// Boot start answers a status whose phase is "stopped" at once with the stopped error of
// bootState, its exit and detail, and not after Bound (s1-operations O2; ADR-061 decision 55).
func TestBootStartReturnsAStoppedStatusAtOnce(t *testing.T) {
	home := t.TempDir()
	f := newRunner(t)
	f.bootStatus = `{"phase":"stopped","exit":3,"detail":"boom"}`
	start := time.Now()
	st, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", Bound: 300 * time.Millisecond})
	want := "the kernel container " + kernelName(home) + " stopped: exit 3: boom"
	if err == nil || !strings.Contains(err.Error(), want) || time.Since(start) >= 300*time.Millisecond || len(st.Rows) != 0 {
		t.Errorf("Boot start on a stopped status = %+v, %v after %s; want %q at once", st, err, time.Since(start), want)
	}
}

// Boot start whose wait fails removes what that start made as undo removes it: the
// container, its Podman network, the patch directory and the image that it pulled
// (s1-operations O1; ADR-061 decision 55).
func TestBootStartFailureOnAFreshHomeRemovesWhatItMade(t *testing.T) {
	for _, podman := range []bool{false, true} {
		for _, held := range []bool{false, true} {
			f := newRunner(t)
			f.podman, f.held = podman, held
			prog := "docker"
			if podman {
				prog = "podman"
			}
			home := t.TempDir()
			name := kernelName(home)
			if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", Bound: 20 * time.Millisecond}); err == nil {
				t.Errorf("Boot start on Podman %t, image held %t: no error", podman, held)
			}
			patch := patchDir(t, f.calls)
			if !slices.Contains(f.calls, prog+" rm -f "+name) {
				t.Errorf("Boot start failure on Podman %t, image held %t left the container: %q", podman, held, f.calls)
			}
			if !slices.Contains(f.calls, prog+" network rm -f "+name) {
				t.Errorf("Boot start failure on Podman %t left the network %s: %q", podman, name, f.calls)
			}
			if got := slices.Contains(f.calls, prog+" image rm "+runnerRef); got != !held {
				t.Errorf("Boot start failure on Podman %t, image held %t removed the image %t: %q", podman, held, got, f.calls)
			}
			if _, err := os.Stat(patch); err == nil {
				t.Errorf("Boot start failure on Podman %t, image held %t left the patch directory %s", podman, held, patch)
			}
		}
	}
}

// Boot start that restarted an existing container and whose wait fails made nothing new;
// it stops the restarted container and removes nothing that was there (s1-operations O1;
// ADR-061 decision 55).
func TestBootRestartFailureStopsTheRestartedContainer(t *testing.T) {
	f := newRunner(t)
	f.exists = true
	home := t.TempDir()
	name := kernelName(home)
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", Bound: 20 * time.Millisecond}); err == nil {
		t.Errorf("Boot start that restarted an existing container: no error")
	}
	stop := slices.Index(f.calls, "docker stop "+name)
	start := slices.Index(f.calls, "docker start "+name)
	after := -1
	if start >= 0 {
		after = slices.IndexFunc(f.calls[start+1:], func(c string) bool { return c == "docker stop "+name })
	}
	if stop < 0 || start < stop || after < 0 {
		t.Errorf("Boot restart failure did not stop the restarted container: %q", f.calls)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool {
		return strings.Contains(c, " rm -f ") || strings.Contains(c, " image rm ") || strings.Contains(c, " network rm ")
	}) {
		t.Errorf("Boot restart failure removed what it did not make: %q", f.calls)
	}
}

// The runtime holds an image under a reference of Docker Hub in whichever form its
// RepoDigests name it: Docker reports alpine@<digest> for docker.io/library/alpine@<digest>,
// and Podman the full form for alpine@<digest>. Another repository, another digest, or a
// name of one part on another registry is not held. Boot's pulled label, the Held of
// Unit pull and the preflight of the runner read held (ADR-047 decision 73; ADR-061
// decisions 54 and 55, its note of 2026-12-09).
func TestHeldReadsTheNamesOfDockerHub(t *testing.T) {
	d, e := "sha256:"+strings.Repeat("d", 64), "sha256:"+strings.Repeat("e", 64)
	for _, c := range []struct {
		name          string
		podman        bool
		reported, ref string
		want          bool
	}{
		{"library in full on Docker", false, "alpine@" + d, "docker.io/library/alpine@" + d, true},
		{"no library on Docker", false, "alpine@" + d, "docker.io/alpine@" + d, true},
		{"index.docker.io on Docker", false, "alpine@" + d, "index.docker.io/library/alpine@" + d, true},
		{"an owner on Docker", false, "acme/echo-remote@" + d, "docker.io/acme/echo-remote@" + d, true},
		{"short on Podman", true, "docker.io/library/alpine@" + d, "alpine@" + d, true},
		{"in full on Podman", true, "docker.io/acme/echo-remote@" + d, "docker.io/acme/echo-remote@" + d, true},
		{"another registry", false, "registry.test/acme/echo-remote@" + d, "registry.test/acme/echo-remote@" + d, true},
		{"another repository", false, "alpine@" + d, "docker.io/library/other@" + d, false},
		{"another digest", false, "alpine@" + d, "docker.io/library/alpine@" + e, false},
		{"no library on another registry", false, "registry.test/alpine@" + d, "registry.test/library/alpine@" + d, false},
	} {
		r := Runtime{Exec: func(context.Context, Cmd) ([]byte, error) {
			return []byte(`["` + c.reported + `"] linux/amd64` + "\n"), nil
		}}
		if held, platform, err := r.held(t.Context(), c.podman, c.ref); err != nil || held != c.want || platform != "linux/amd64" {
			t.Errorf("%s: held of %s where the runtime reports %s = %t, %q, %v; want %t", c.name, c.ref, c.reported, held, platform, err, c.want)
		}
	}
}

// The container form of ADR-047 decision 15 gives the kernel container the variables
// that the environment of aiopsctl holds: every AIOPS_REF_* variable, which ${env:}
// reads, and AIOPS_AGENTS_PAUSED and AIOPS_TELEMETRY_DISABLED where they are set, and
// no other; the form passes each by its name alone, which the runtime resolves from the
// environment of the client, so no value of the site is on argv, which /proc makes
// readable to every user of the host (ADR-047 decision 14).
func TestBootPassesTheVariablesOfTheForm(t *testing.T) {
	t.Setenv("AIOPS_REF_DB", "postgres://site:hunter2@db.example.test/x")
	t.Setenv("AIOPS_AGENTS_PAUSED", "1")
	t.Setenv("AIOPS_TELEMETRY_DISABLED", "true")
	t.Setenv("AIOPS_REMOTE_RUNTIME", "docker")
	f, home := newRunner(t), t.TempDir()
	f.held = false
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: "oci://" + runnerRef, Home: home, Profile: "smoke"}); err != nil {
		t.Fatalf("Boot start: %v", err)
	}
	i := slices.IndexFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "docker run ") })
	if i < 0 {
		t.Fatalf("Boot start ran no container: %q", f.calls)
	}
	for _, k := range []string{"AIOPS_REF_DB", "AIOPS_AGENTS_PAUSED", "AIOPS_TELEMETRY_DISABLED"} {
		if !strings.Contains(f.calls[i], " -e "+k+" ") {
			t.Errorf("the kernel container runs without -e %s: %s", k, f.calls[i])
		}
		if strings.Contains(f.calls[i], " -e "+k+"=") {
			t.Errorf("argv carries the value of %s: %s", k, f.calls[i])
		}
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "hunter2") {
		t.Errorf("a value of the site is on argv: %q", f.calls)
	}
	if strings.Contains(f.calls[i], "AIOPS_REMOTE_RUNTIME") {
		t.Errorf("the kernel container runs with a variable outside the form: %s", f.calls[i])
	}
}

// A reference that carries a tag on its last name segment before the digest, which the
// grammar of a registry and Docker admit, is a reference of a registry by digest: the
// preflight reads it, and plugin verify of a home whose image.yaml names it runs its
// suites. A tag in place of the digest and a path stay refused (ADR-061 decision 81;
// ADR-047 decision 73, its note of 2026-12-11).
func TestRunnerReadsAReferenceThatCarriesATag(t *testing.T) {
	_, d, _ := strings.Cut(runnerRef, "@")
	for _, ref := range []string{"registry.test/site/aiops:1@" + d, "registry.test/site/aiops:2026.12.0@" + d, "registry.test:5000/site/aiops:1@" + d,
		"[::1]:5000/site/aiops:1@" + d, "Registry.Test/site/aiops:1@" + d} {
		f := newRunner(t)
		if err := (Runtime{Exec: f.exec}).Preflight(t.Context(), ref, elfOf(elf.EM_X86_64, "")); err != nil {
			t.Errorf("Preflight(%s) = %v; want nil", ref, err)
		}
	}
}

// The form of a reference reads one port on a host at most: a doubled port on an IPv6
// literal is no reference of a registry by digest, and the preflight refuses it with the
// words of the step before the engine sees a name that it refuses as an invalid
// reference format, where the single-port forms are admitted (ADR-061 decision 81;
// ADR-047 decision 73, its note of 2026-12-11).
func TestRunnerRefusesADoubledPort(t *testing.T) {
	_, d, _ := strings.Cut(runnerRef, "@")
	ref := "[::1]:5000:5000/site/aiops@" + d
	f := newRunner(t)
	err := (Runtime{Exec: f.exec}).Preflight(t.Context(), ref, elfOf(elf.EM_X86_64, ""))
	if !errors.Is(err, launch.ErrNoImage) || !strings.Contains(err.Error(), "no reference of a registry by digest") ||
		slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "image inspect") }) {
		t.Errorf("Preflight(%s) = %v, ran %q; want ErrNoImage naming the form, with the engine asked nothing", ref, err, f.calls)
	}
}

// Boot starts the kernel container only from a reference of a registry by digest, as the
// preflight of the runner reads one: a tag is no such reference, and Boot answers
// ErrNoImage naming the form instead of pulling and running it (ADR-061 decision 81).
func TestBootRefusesAReferenceThatIsNoDigest(t *testing.T) {
	f, home := newRunner(t), t.TempDir()
	f.held = false
	ref := "registry.test/site/aiops:2026.12.0"
	_, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: "oci://" + ref, Home: home, Profile: "smoke"})
	if !errors.Is(err, launch.ErrNoImage) || !strings.Contains(err.Error(), "no reference of a registry by digest") ||
		slices.ContainsFunc(f.calls, func(c string) bool {
			return strings.Contains(c, "image inspect") || strings.Contains(c, "pull") || strings.Contains(c, " run ")
		}) {
		t.Errorf("Boot of the tag %s = %v, ran %q; want ErrNoImage naming the form, with nothing pulled or run", ref, err, f.calls)
	}
}

// Boot starts the kernel container on the store network: an operator-named network
// given in the request is joined and neither created nor removed, empty creates and
// removes an internal network on both runtimes, and --network none is refused with
// nothing started (ADR-064 decision 36).
func TestBootStoreNetworkSelectionAndRefusal(t *testing.T) {
	for _, podman := range []bool{false, true} {
		f := newRunner(t)
		f.podman, f.held = podman, false
		prog := "docker"
		if podman {
			prog = "podman"
		}
		home := t.TempDir()
		r := Runtime{Exec: f.exec}
		if _, err := r.Boot(t.Context(), launch.BootRequest{Action: "start", Image: "oci://" + runnerRef, Home: home, Profile: "smoke", Network: "store-net-1"}); err != nil {
			t.Fatalf("Boot start on Podman %t with a given network: %v", podman, err)
		}
		if !slices.ContainsFunc(f.calls, func(c string) bool {
			return strings.Contains(c, " run -d ") && strings.Contains(c, " --network store-net-1 ")
		}) || slices.ContainsFunc(f.calls, func(c string) bool {
			return strings.Contains(c, "network create") || strings.Contains(c, "network rm")
		}) {
			t.Errorf("Boot on Podman %t with a given network ran %q; want the network joined and neither created nor removed", podman, f.calls)
		}
		f.calls = nil
		if _, err := r.Boot(t.Context(), launch.BootRequest{Action: "stop", Home: home}); err != nil {
			t.Fatalf("Boot stop on Podman %t with a given network: %v", podman, err)
		}
		if slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "network rm") }) {
			t.Errorf("Boot stop on Podman %t removed the given network: %q", podman, f.calls)
		}
		if slices.ContainsFunc(f.calls, func(c string) bool { return c == prog+" network rm -f store-net-1" }) {
			t.Errorf("Boot stop on Podman %t removed store-net-1: %q", podman, f.calls)
		}
	}
	for _, podman := range []bool{false, true} {
		f := newRunner(t)
		f.podman = podman
		home := t.TempDir()
		_, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", Network: "none"})
		if err == nil || !strings.Contains(err.Error(), "not --network none") ||
			slices.ContainsFunc(f.calls, func(c string) bool {
				return strings.Contains(c, "pull") || strings.Contains(c, " run ") || strings.Contains(c, "network create")
			}) {
			t.Errorf("Boot on Podman %t with --network none = %v, calls %q; want a refusal with nothing started", podman, err, f.calls)
		}
	}
}

// Boot forwards a DSN to the kernel container as AIOPS_TEST_DSN and mounts a references
// directory read-only at its path, naming it by --refs-dir; neither appears where the
// request supplies neither (ADR-064 decision 36).
func TestBootForwardsDSNAndMountsRefs(t *testing.T) {
	const dsn = "postgres://postgres@db:5432/postgres?sslmode=disable"
	home, refs := t.TempDir(), t.TempDir()
	f := newRunner(t)
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: home, Profile: "smoke", DSN: dsn, RefsDir: refs}); err != nil {
		t.Fatalf("Boot start with DSN and refs-dir: %v", err)
	}
	i := slices.IndexFunc(f.calls, func(c string) bool { return strings.Contains(c, " run -d ") })
	if i < 0 {
		t.Fatalf("Boot start ran no kernel container: %q", f.calls)
	}
	run := f.calls[i]
	wantMount := "--mount type=bind,readonly,src=" + refs + ",dst=" + refs
	if !strings.Contains(run, " -e AIOPS_TEST_DSN") || !strings.Contains(run, wantMount) ||
		!strings.Contains(run, " --refs-dir "+refs) {
		t.Errorf("Boot start with DSN and refs-dir = %s; want AIOPS_TEST_DSN, the read-only refs mount and --refs-dir", run)
	}
	f = newRunner(t)
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke"}); err != nil {
		t.Fatalf("Boot start without DSN or refs-dir: %v", err)
	}
	i = slices.IndexFunc(f.calls, func(c string) bool { return strings.Contains(c, " run -d ") })
	if i < 0 {
		t.Fatalf("Boot start ran no kernel container: %q", f.calls)
	}
	if run := f.calls[i]; strings.Contains(run, "AIOPS_TEST_DSN") || strings.Contains(run, "--refs-dir") {
		t.Errorf("Boot start without DSN or refs-dir runs with them: %s", run)
	}
	// A relative or absent references directory is refused before anything starts.
	rel := "relative/refs"
	f = newRunner(t)
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke", RefsDir: rel}); err == nil ||
		!strings.Contains(err.Error(), "--refs-dir") || slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, " run ") }) {
		t.Errorf("Boot start with relative refs-dir = %v, calls %q; want a refusal before any run", err, f.calls)
	}
}
