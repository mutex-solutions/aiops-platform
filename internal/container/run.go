// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The part Boot of the toolbox and the runner container of Suite (ADR-061 decisions 47,
// 55, 76 and 78 to 85; ADR-047 decisions 14, 15 and 69; G3-D10, G3-D14, G3-D37, G3-D40).

// The fixed paths of the runner container (ADR-061 decision 82): the run directory, the
// one writable bind, and the directory of the binary, bound read-only outside /aiops.
const (
	RunMount   = "/run/aiops"
	SuiteMount = "/aiops-suite"
	// SuiteBinary is the name of the binary that drives a remote process in its directory.
	SuiteBinary = "runtime-remote.test"
)

// cleanupBound bounds the removal of what a run made, which runs on a context of its
// own, so that an interrupt or a bound that has passed still removes it.
const cleanupBound = time.Minute

// detached is a context for the removal of what a run made, which outlives ctx.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupBound)
}

// kernelName is the name of the kernel container that Boot makes for a home, and on
// Podman of its network too: aiops-kernel- and the first 16 hexadecimal digits of the
// SHA-256 of the absolute path of the home (ADR-047 decision 69, its note of 2026-12-07;
// G3-D11).
func kernelName(home string) string {
	sum := sha256.Sum256([]byte(home))
	return "aiops-kernel-" + hex.EncodeToString(sum[:8])
}

// pulledLabel is the label of a kernel container that Boot started from an image that
// the runtime did not hold, which stop then removes; patchLabel is the label that names
// the directory of its patch, which stop removes too; networkLabel names the internal
// network that start created for it, which stop removes where non-empty.
const (
	pulledLabel  = "org.aiops.boot.pulled"
	patchLabel   = "org.aiops.boot.patch"
	networkLabel = "org.aiops.boot.network"
)

// rootless reports whether the runtime of s runs as a user other than root; on Docker
// by the component rootlesskit, on Podman where podman info and the socket agree.
func (r Runtime) rootless(ctx context.Context, s server) (bool, error) {
	if !s.podman() {
		return slices.ContainsFunc(s.Components, func(c struct{ Name string }) bool { return c.Name == "rootlesskit" }), nil
	}
	out, err := r.run(ctx, Cmd{Name: "podman", Args: []string{"info", "--format", "{{.Host.Security.Rootless}}"}})
	if err != nil {
		return false, fmt.Errorf("%w: podman: %v", launch.ErrNoRuntime, err)
	}
	sock, err := r.socketRootless(ctx)
	return strings.TrimSpace(string(out)) == "true" && sock, err
}

// socketRootless reports whether the engine at the socket that docker and compose act on
// runs rootless, by the security option name=rootless of its info. podman reads the store
// of the user that runs it, which may be another engine than the socket's, so Podman is
// rootless only where both say so (ADR-047 decision 68).
func (r Runtime) socketRootless(ctx context.Context) (bool, error) {
	out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"info", "--format", "{{json .SecurityOptions}}"}})
	var opts []string
	if err == nil {
		err = json.Unmarshal(out, &opts)
	}
	if err != nil {
		return false, fmt.Errorf("%w: docker info: %v", launch.ErrNoRuntime, err)
	}
	return slices.Contains(opts, "name=rootless"), nil
}

// held reports whether the runtime holds the image ref under that reference by digest,
// read as the repository and the digest of it and not its tag, in whichever form its
// RepoDigests name it, with the platform that it reports of the image, <os>/<arch>.
func (r Runtime) held(ctx context.Context, podman bool, ref string) (bool, string, error) {
	prog := "docker"
	if podman {
		prog = "podman"
	}
	out, err := r.run(ctx, Cmd{Name: prog, Args: []string{"image", "inspect", "--format", "{{json .RepoDigests}} {{.Os}}/{{.Architecture}}", ref}})
	if err != nil {
		e := err.Error()
		if strings.Contains(e, "No such") || strings.Contains(e, "no such") || strings.Contains(e, "not known") || strings.Contains(e, "unable to find") {
			return false, "", nil
		}
		return false, "", fmt.Errorf("%s image inspect %s: %w", prog, ref, err)
	}
	digests, platform, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	var refs []string
	if err := json.Unmarshal([]byte(digests), &refs); err != nil {
		return false, "", fmt.Errorf("%s image inspect %s: %w", prog, ref, err)
	}
	return slices.ContainsFunc(refs, func(x string) bool { return fullName(untagged(x)) == fullName(untagged(ref)) }), platform, nil
}

// untagged is the reference ref with one optional tag dropped from its last name
// segment: the runtimes report an image in RepoDigests by its digest alone, with no tag
// (ADR-061 row RD-IMAGE), so that a reference and a reported digest are the same
// repository and digest (ADR-047 decision 73, its note of 2026-12-10).
func untagged(ref string) string {
	name, digest, ok := strings.Cut(ref, "@")
	if !ok {
		return ref
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	return name + "@" + digest
}

// fullName is the reference ref in the full form: a name whose first part has no dot or
// colon and is not localhost is on docker.io, index.docker.io is docker.io, and a name of
// one part there is under library/. Docker names an image of Docker Hub in RepoDigests in
// the short form, and Podman in the full form (ADR-047 decision 73).
func fullName(ref string) string {
	reg, rest, ok := strings.Cut(ref, "/")
	if !ok || !strings.ContainsAny(reg, ".:") && reg != "localhost" {
		reg, rest = "docker.io", ref
	}
	if reg == "index.docker.io" {
		reg = "docker.io"
	}
	if name, _, _ := strings.Cut(rest, "@"); reg == "docker.io" && !strings.Contains(name, "/") {
		rest = "library/" + rest
	}
	return reg + "/" + rest
}

// Boot is one action on the kernel container of a home (ADR-061 decisions 47 and 55, its
// note of 2026-12-07; G3-D37):
//   - start pulls the image of a release by digest and runs it in the container form of
//     ADR-047 decision 15: the home read-only at its path, run/ over it read-write, the
//     user of this process, AIOPS_HOME and the profile, with a --patch file that disables
//     reload-socket, as nothing submits in smoke (ADR-062 decision 27). On both Docker
//     and rootless Podman it runs on the store network, internal with no route out:
//     q.Network where given, or the internal network aiops-kernel-<hash> that start
//     creates and stop removes (ADR-064 decision 36; ADR-047 decision 69; G3-D40), with
//     the mapping that keeps the user on Podman (decision 14). A DSN is passed as
//     AIOPS_TEST_DSN and an S3 endpoint as AIOPS_TEST_S3, and a references directory is bound read-only at its path and
//     passed as --refs-dir; start of a home whose kernel container exists stops it,
//     removes the status that its stop wrote and starts it again, on the networks that
//     it was attached to since;
//   - state reads each row's state and what it waits for from run/status.json;
//   - stop removes the container, its network on Podman, the directory of the patch and
//     the image, where start pulled it.
//
// The patch is written into a new directory of mode 0700 that start makes in the
// temporary directory, named by the kernel container and a random part, and that a label
// of the container names, so that no other user of the host plants the directory or the
// file that the kernel boots from (ADR-047 decision 14). A start that fails removes what
// it made, the image that it pulled among them; a start that restarted an existing
// container made nothing new and stops the restarted container.
func (r Runtime) Boot(ctx context.Context, q launch.BootRequest) (launch.BootState, error) {
	name := kernelName(q.Home)
	switch q.Action {
	case "state":
		return r.bootState(q.Home, name)
	case "stop":
		return launch.BootState{Container: name}, r.bootStop(ctx, name)
	case "start":
	default:
		return launch.BootState{}, fmt.Errorf("Boot has no action %q", q.Action)
	}
	s, err := r.server(ctx)
	if err != nil {
		return launch.BootState{}, err
	}
	rootless, err := r.rootless(ctx, s)
	if err != nil {
		return launch.BootState{}, err
	}
	if s.podman() && !rootless {
		return launch.BootState{}, fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)
	}
	prog := "docker"
	if s.podman() {
		prog = "podman"
	}
	// A kernel container of the home that exists is stopped and started again, on the
	// networks that it was attached to since, and nothing else is made; the status that
	// its stop wrote goes between the two, so that state reads the new boot alone.
	if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"container", "inspect", "--format", "{{.Id}}", name}}); err == nil {
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"stop", name}}); err != nil {
			return launch.BootState{}, fmt.Errorf("%s stop %s: %w", prog, name, err)
		}
		if err := os.Remove(filepath.Join(runfile.Dir(q.Home), serve.StatusFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return launch.BootState{}, err
		}
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"start", name}}); err != nil {
			return launch.BootState{}, fmt.Errorf("%s start %s: %w", prog, name, err)
		}
		st, err := r.booted(ctx, q, name)
		if err != nil {
			// The restart made nothing new; stopping the restarted container undoes the
			// start that it made, and it removes nothing that was there before.
			cctx, cancel := detached(ctx)
			defer cancel()
			if _, serr := r.run(cctx, Cmd{Name: prog, Args: []string{"stop", name}}); serr != nil {
				err = errors.Join(err, fmt.Errorf("%s stop %s: %w", prog, name, serr))
			}
			return launch.BootState{}, err
		}
		return st, nil
	}
	ref := strings.TrimPrefix(q.Image, "oci://")
	if strings.EqualFold(q.Network, "none") {
		return launch.BootState{}, fmt.Errorf("the kernel container starts on a store network, not --network none (ADR-064 decision 36)")
	}
	if q.RefsDir != "" {
		fi, err := os.Stat(q.RefsDir)
		if !filepath.IsAbs(q.RefsDir) || err != nil || !fi.IsDir() {
			return launch.BootState{}, fmt.Errorf("--refs-dir %q is not an absolute path to a directory that exists", q.RefsDir)
		}
	}
	// The kernel container starts from a reference of a registry by digest alone, the one
	// that the preflight of the runner reads and that a tag is not (ADR-061 decision 81):
	// a tag would otherwise be pulled and run here where the preflight refuses it.
	if !reference(ref) {
		return launch.BootState{}, fmt.Errorf("%w: %s: no reference of a registry by digest, <name>@sha256:<digest>", launch.ErrNoImage, ref)
	}
	had, _, err := r.held(ctx, s.podman(), ref)
	if err != nil {
		return launch.BootState{}, err
	}
	if !had {
		if _, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"pull", ref}}); err != nil {
			return launch.BootState{}, fmt.Errorf("docker pull %s: %w", ref, err)
		}
	}
	pulled, patch, madeNet, createdNet := "", "", false, ""
	if !had {
		pulled = ref
	}
	undo := func(err error) (launch.BootState, error) {
		cctx, cancel := detached(ctx)
		defer cancel()
		net := ""
		if madeNet {
			net = createdNet
		}
		return launch.BootState{}, errors.Join(err, r.unboot(cctx, s, name, pulled, patch, net))
	}
	run := runfile.Dir(q.Home)
	text := "# plugin smoke: reload-socket disabled, as nothing submits (ADR-062 decision 27).\n- {id: reload-socket, enabled: false}\n"
	if err := os.MkdirAll(run, 0o700); err != nil {
		return undo(err)
	}
	if err := os.Remove(filepath.Join(run, serve.StatusFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return undo(err)
	}
	if patch, err = os.MkdirTemp("", name+"-"); err != nil {
		return undo(err)
	}
	if err := os.WriteFile(filepath.Join(patch, "smoke.patch.yml"), []byte(text), 0o600); err != nil {
		return undo(err)
	}
	network := q.Network
	var more []string
	if s.podman() {
		// The kernel container is first-party and reads the home of the site user, whose
		// files carry no label of a container: the operator's setup of ADR-047 decision 69.
		// podman run copies the proxy variables of its environment unless told not to, and
		// the form needs no other variable (decision 15).
		more = []string{"--userns=keep-id", "--http-proxy=false", "--security-opt", "label=disable"}
	}
	if network == "" {
		network, createdNet = name, name
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"network", "create", "--internal", network}}); err != nil {
			return undo(fmt.Errorf("%s network create --internal %s: %w", prog, network, err))
		}
		madeNet = true
	}
	// The variables of the container form (ADR-047 decision 15): AIOPS_HOME; every
	// AIOPS_REF_* of the environment, which ${env:} reads and which an operator's profile
	// or site layer may name for a pack row; and AIOPS_AGENTS_PAUSED and
	// AIOPS_TELEMETRY_DISABLED where they are set. The form needs no other variable, and
	// each is passed by its name alone: docker and podman resolve it from the environment
	// of this process, so no value of the site reaches argv, which /proc lets every user
	// of the host read (ADR-047 decision 14; the note of 2026-12-11 at decision 15).
	form := []string{"-e", "AIOPS_HOME=" + q.Home}
	var stores []string // of the environment of the runtime's client
	if q.DSN != "" {
		form, stores = append(form, "-e", "AIOPS_TEST_DSN"), append(stores, "AIOPS_TEST_DSN="+q.DSN)
	}
	if q.S3 != "" {
		form, stores = append(form, "-e", "AIOPS_TEST_S3"), append(stores, "AIOPS_TEST_S3="+q.S3)
	}
	var names []string
	for _, e := range os.Environ() {
		if k, _, ok := strings.Cut(e, "="); ok && formVar(k) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	for _, k := range names {
		form = append(form, "-e", k)
	}
	mounts := []string{"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--mount", "type=bind,readonly," + csvField("src="+q.Home) + "," + csvField("dst="+q.Home),
		"--mount", "type=bind," + csvField("src="+run) + "," + csvField("dst="+run), "--mount", "type=bind,readonly," + csvField("src="+patch) + "," + csvField("dst="+patch)}
	if q.RefsDir != "" {
		mounts = append(mounts, "--mount", "type=bind,readonly,"+csvField("src="+q.RefsDir)+","+csvField("dst="+q.RefsDir))
	}
	kernelArgs := []string{ref, "--profile", q.Profile, "--home", q.Home, "--patch", filepath.Join(patch, "smoke.patch.yml")}
	if q.RefsDir != "" {
		kernelArgs = append(kernelArgs, "--refs-dir", q.RefsDir)
	}
	args := slices.Concat([]string{"run", "-d", "--name", name, "--pull=never", "--network", network, "--label", pulledLabel + "=" + strconv.FormatBool(!had),
		"--label", patchLabel + "=" + patch, "--label", networkLabel + "=" + createdNet}, more, mounts, form, kernelArgs)
	if _, err := r.run(ctx, Cmd{Name: prog, Args: args, Env: stores}); err != nil {
		return undo(fmt.Errorf("%s run of %s: %w", prog, ref, err))
	}
	st, err := r.booted(ctx, q, name)
	if err != nil {
		return undo(err)
	}
	return st, nil
}

// booted waits within Bound for the boot to settle and returns its rows; with none it does
// not wait. A status whose phase is stopped is answered at once as bootState answers it.
func (r Runtime) booted(ctx context.Context, q launch.BootRequest, name string) (launch.BootState, error) {
	st := launch.BootState{Container: name}
	if q.Bound <= 0 {
		return st, nil
	}
	ctx, cancel := context.WithTimeout(ctx, q.Bound)
	defer cancel()
	for {
		if s, ok := readStatus(q.Home); ok {
			switch s.Phase {
			case "running":
				st.Rows = rowsOf(s)
				return st, nil
			case "stopped":
				st.Rows = rowsOf(s)
				return st, stoppedErr(name, s)
			}
		}
		select {
		case <-ctx.Done():
			return st, fmt.Errorf("the kernel container %s did not boot within %s: %w", name, q.Bound, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// formVar reports whether k is one of the variables of the container form of ADR-047
// decision 15 beyond AIOPS_HOME: every AIOPS_REF_*, which ${env:} reads, and the two
// flags that boot reads.
func formVar(k string) bool {
	return strings.HasPrefix(k, "AIOPS_REF_") || k == "AIOPS_AGENTS_PAUSED" || k == "AIOPS_TELEMETRY_DISABLED"
}

// readStatus reads run/status.json of the home and reports whether it holds a complete status.
func readStatus(home string) (serve.Status, bool) {
	var s serve.Status
	b, err := os.ReadFile(filepath.Join(runfile.Dir(home), serve.StatusFile))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return s, false // not written yet, or written part-way
	}
	return s, true
}

// rowsOf is the rows of a status as the state of Boot answers them.
func rowsOf(s serve.Status) []launch.RowWait {
	var rows []launch.RowWait
	for _, row := range s.Rows {
		rows = append(rows, launch.RowWait{ID: row.ID, State: kernel.State(row.State), WaitsFor: row.WaitsFor})
	}
	return rows
}

// stoppedErr is the error of a kernel container that stopped, with its exit and detail.
func stoppedErr(name string, s serve.Status) error {
	return fmt.Errorf("the kernel container %s stopped: exit %d: %s", name, s.Exit, s.Detail)
}

// bootState reads run/status.json of the home: each row's state and what it waits for,
// once boot has read them; a kernel that stopped is an error with its exit and detail.
func (r Runtime) bootState(home, name string) (launch.BootState, error) {
	st := launch.BootState{Container: name}
	s, ok := readStatus(home)
	if !ok {
		return st, nil
	}
	st.Rows = rowsOf(s)
	if s.Phase == "stopped" {
		return st, stoppedErr(name, s)
	}
	return st, nil
}

// bootStop removes the kernel container name, its network on Podman, the directory of
// its patch, and the image that start pulled for it, as the labels of the container name
// the last two.
func (r Runtime) bootStop(ctx context.Context, name string) error {
	s, err := r.server(ctx)
	if err != nil {
		return err
	}
	prog := "docker"
	if s.podman() {
		prog = "podman"
	}
	out, err := r.run(ctx, Cmd{Name: prog, Args: []string{"container", "inspect", "--format",
		"{{index .Config.Labels \"" + pulledLabel + "\"}} {{.Config.Image}} {{index .Config.Labels \"" + patchLabel + "\"}} {{index .Config.Labels \"" + networkLabel + "\"}}", name}})
	pulled, rest, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	image, rest, _ := strings.Cut(rest, " ")
	patch, network, _ := strings.Cut(rest, " ")
	if err != nil || pulled != "true" {
		image = ""
	}
	return r.unboot(ctx, s, name, image, patch, network)
}

// unboot removes the kernel container name where it exists, the internal network
// network where it is not "" (one that Boot start created), the image where it is not
// "", and the directory patch where it is one that Boot start makes for name: a
// directory of the temporary directory named by name and a random part.
func (r Runtime) unboot(ctx context.Context, s server, name, image, patch, network string) error {
	prog := "docker"
	if s.podman() {
		prog = "podman"
	}
	var errs []error
	if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"container", "inspect", "--format", "{{.Id}}", name}}); err == nil {
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"rm", "-f", name}}); err != nil {
			errs = append(errs, fmt.Errorf("%s rm -f %s: %w", prog, name, err))
		}
	}
	if network != "" {
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"network", "rm", "-f", network}}); err != nil {
			errs = append(errs, fmt.Errorf("%s network rm -f %s: %w", prog, network, err))
		}
	}
	if image != "" {
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"image", "rm", image}}); err != nil {
			errs = append(errs, fmt.Errorf("%s image rm %s: %w", prog, image, err))
		}
	}
	if patch != "" && filepath.Dir(patch) == filepath.Clean(os.TempDir()) && strings.HasPrefix(filepath.Base(patch), name+"-") {
		errs = append(errs, os.RemoveAll(patch))
	}
	return errors.Join(errs...)
}

// Runner is a run of the binary that drives a remote process in a runner container, the
// form of Suite of plugin verify (ADR-061 decisions 76 and 78 to 85; ADR-044 decision
// 33, its notes of 2026-11-28 to 2026-12-07): the kernel image of the home by its
// reference of a registry, the network of the unit that the binary dials, the binary,
// the files of the run directory by their fixed names, and the tests that it runs.
type Runner struct {
	Image, Network string
	Binary         []byte
	Files          map[string][]byte
	Test           string
}

// reference reports whether image is a reference of a registry by digest, in its full
// form: a registry whose host is a name, in capitals too, or an IPv6 literal in brackets
// with its port, as dist use writes it into image.yaml and the runtime reads it; a name
// that is no path, with a tag on its last segment where it carries one; and a reference
// part that is a digest of SHA-256 (ADR-061 decision 81; ADR-047 decision 73, its note
// of 2026-12-11).
func reference(image string) bool {
	return referenceForm.MatchString(fullName(image))
}

// referenceForm is the form of a reference of a registry by digest: a host, a name of one
// or more segments under it, an optional tag on the last of them, and a digest of
// SHA-256. The host is a name, whose capitals a registry admits, or an IPv6 literal in
// brackets, each with an optional port; a tag in place of the digest is refused, as a
// path is (ADR-061 decision 81; ADR-047 decision 73, its note of 2026-12-11).
var referenceForm = regexp.MustCompile(`^(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9][A-Za-z0-9._-]*)(?::[0-9]+)?(?:/[^@/:]+)+(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$`)

// machines are the ELF machines that a platform of an image runs, by its architecture.
var machines = map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}

// fits holds the binary to the platform of the image, <os>/<arch>: its machine, and no
// interpreter (ADR-061 decisions 81 and 85).
func fits(bin []byte, platform string) error {
	f, err := elf.NewFile(bytes.NewReader(bin))
	if err != nil {
		return fmt.Errorf("the binary that drives a remote process is no ELF file: %v", err)
	}
	defer f.Close()
	goos, arch, _ := strings.Cut(platform, "/")
	if m, ok := machines[arch]; goos != "linux" || !ok || m != f.Machine {
		return fmt.Errorf("the binary is for the machine %s, and the image is for %s", f.Machine, platform)
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			b := make([]byte, p.Filesz)
			_, _ = p.ReadAt(b, 0)
			return fmt.Errorf("the binary names the interpreter %s, which an image with no base layer lacks", strings.TrimRight(string(b), "\x00"))
		}
	}
	return nil
}

// Run runs q in a runner container and returns the report that the binary wrote
// (ADR-061 decisions 76 and 78 to 85). Before anything starts it holds the reference to
// the form of a registry, the image to one that the runtime holds under it, and the
// binary to the platform of the image, each a failure that matches launch.ErrNoImage;
// rootful Podman is launch.ErrNoRuntime (G3-D14). It makes the run directory and the
// directory of the binary, of mode 0700, labelled where the host has SELinux before
// anything is written into them; then runs the container: from the reference with
// --pull=never, as the user of this process by number, with --userns=keep-id on
// Podman and --http-proxy=false, as podman run copies the proxy variables of its
// environment otherwise, no capability, no gain of privilege, a read-only root, the network of the unit
// as its one network, the run directory at /run/aiops as its one writable bind, the
// directory of the binary read-only at /aiops-suite, the binary as its first process,
// and AIOPS_REMOTE_RUN alone in its environment. An exit of 125 or above, or no report,
// is launch.ErrNoRun. The container and both directories are removed when it returns, on
// a pass, a failure, a refusal or an interrupt; no image is removed.
func (r Runtime) Run(ctx context.Context, q Runner) (launch.SuiteReport, error) {
	s, err := r.preflight(ctx, q.Image, q.Binary)
	if err != nil {
		return launch.SuiteReport{}, err
	}
	run, err := os.MkdirTemp("", "aiopsctl-run-")
	if err != nil {
		return launch.SuiteReport{}, err
	}
	defer os.RemoveAll(run)
	bin, err := os.MkdirTemp("", "aiopsctl-suite-")
	if err != nil {
		return launch.SuiteReport{}, err
	}
	defer os.RemoveAll(bin)
	if err := r.write(run, bin, q); err != nil {
		return launch.SuiteReport{}, err
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	name := "aiops-runner-" + hex.EncodeToString(id)
	prog := "docker"
	var keep []string
	if s.podman() {
		prog, keep = "podman", []string{"--userns=keep-id", "--http-proxy=false"}
	}
	defer func() {
		cctx, cancel := detached(ctx)
		defer cancel()
		_, _ = r.run(cctx, Cmd{Name: prog, Args: []string{"rm", "-f", name}})
	}()
	args := slices.Concat([]string{"run", "--name", name, "--pull=never", "--network", q.Network, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())}, keep,
		[]string{"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
			"--mount", "type=bind," + csvField("src="+run) + ",dst=" + RunMount, "--mount", "type=bind,readonly," + csvField("src="+bin) + ",dst=" + SuiteMount,
			"--entrypoint", SuiteMount + "/" + SuiteBinary, "-e", "AIOPS_REMOTE_RUN=" + RunMount, q.Image, "-test.count=1", "-test.run=" + q.Test})
	_, err = r.run(ctx, Cmd{Name: prog, Args: args})
	if cerr := ctx.Err(); cerr != nil {
		return launch.SuiteReport{}, cerr
	}
	status := 0
	if ee := (interface{ ExitCode() int })(nil); errors.As(err, &ee) {
		status = ee.ExitCode()
	} else if err != nil {
		status = 125
	}
	b, rerr := os.ReadFile(filepath.Join(run, "report.json"))
	switch {
	case status >= 125:
		return launch.SuiteReport{}, fmt.Errorf("%w: exit %d: %v", launch.ErrNoRun, status, err)
	case rerr != nil:
		return launch.SuiteReport{}, fmt.Errorf("%w: exit %d: no report", launch.ErrNoRun, status)
	}
	var rep launch.SuiteReport
	if err := json.Unmarshal(b, &rep); err != nil {
		return launch.SuiteReport{}, fmt.Errorf("%w: exit %d: the report does not read: %v", launch.ErrNoRun, status, err)
	}
	return rep, nil
}

// Preflight makes the checks of Run that come before anything starts, for the kernel
// image image and the binary bin, and runs nothing: rootful Podman is ErrNoRuntime; a
// reference that is no reference of a registry by digest, an image that the runtime does
// not hold under it and a binary that does not fit its platform are ErrNoImage (ADR-061
// decision 81).
func (r Runtime) Preflight(ctx context.Context, image string, bin []byte) error {
	_, err := r.preflight(ctx, image, bin)
	return err
}

// preflight is Preflight, with the engine that it read.
func (r Runtime) preflight(ctx context.Context, image string, bin []byte) (server, error) {
	s, err := r.server(ctx)
	if err != nil {
		return s, err
	}
	rootless, err := r.rootless(ctx, s)
	switch {
	case err != nil:
		return s, err
	case s.podman() && !rootless:
		return s, fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)
	case !reference(image):
		return s, fmt.Errorf("%w: %s: no reference of a registry by digest, <name>@sha256:<digest>", launch.ErrNoImage, image)
	}
	ok, platform, err := r.held(ctx, s.podman(), image)
	switch {
	case err != nil:
		return s, fmt.Errorf("%w: %s: %v", launch.ErrNoImage, image, err)
	case !ok:
		return s, fmt.Errorf("%w: %s: the container runtime holds no image under this reference, and plugin verify pulls none", launch.ErrNoImage, image)
	}
	if err := fits(bin, platform); err != nil {
		return s, fmt.Errorf("%w: %s: %v", launch.ErrNoImage, image, err)
	}
	return s, nil
}

// write labels the run directory and the directory of the binary, then writes the
// files of q into the first, each of mode 0600 under directories of mode 0700, and the
// binary into the second, of mode 0500 (ADR-061 decisions 76, 82 and 83).
func (r Runtime) write(run, bin string, q Runner) error {
	for _, d := range []string{run, bin} {
		if err := label(d); err != nil {
			return err
		}
	}
	for name, data := range q.Files {
		p := filepath.Join(run, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, data, 0o600)); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(bin, SuiteBinary), q.Binary, 0o500)
}
