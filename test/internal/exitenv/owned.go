// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

const labelKey = "aiops.exit.run"

// objects labels the outer resources of one exit. The inner runtimes
// have their own stores, each in a named volume owned by the same exit.
type objects struct {
	t     *testing.T
	token string
	refs  map[string][]string
	logs  []string          // only started containers; Holds also creates containers it never runs
	pulls map[string]string // new digest references and the image ids they resolved to
	roles map[string]string // the containers of replace
}

// Allocate lazily: building a fixture alone needs no container runtime.
func (x *Exit) objects() *objects {
	if x.owned == nil {
		var b [12]byte
		rand.Read(b[:])
		x.owned = &objects{t: x.t, token: fmt.Sprintf("%x", b), refs: make(map[string][]string), pulls: make(map[string]string)}
		x.t.Logf("outer runtime label: %s", x.owned.label())
		x.t.Cleanup(x.owned.cleanup)
	}
	return x.owned
}

func (o *objects) label() string { return labelKey + "=" + o.token }

func (o *objects) name(role string) string { return "aiops-exit-" + o.token + "-" + role }

func (o *objects) make(kind string, args ...string) string {
	o.t.Helper()
	id := Docker(o.t, args...)
	if id == "" || strings.ContainsAny(id, " \n\t") {
		o.t.Fatalf("no single id for the new %s: %q", kind, id)
	}
	o.refs[kind] = append(o.refs[kind], id)
	return id
}

func (o *objects) run(role string, args ...string) string {
	id := o.make("container", append([]string{"run", "-d", "--name", o.name(role), "--label", o.label()}, args...)...)
	o.logs = append(o.logs, id)
	return id
}

// replace is run for a role whose container before, where there is one, ends first. What that one
// printed is checked here, since it goes with it.
func (o *objects) replace(role string, check func(*testing.T, []byte), args ...string) {
	o.t.Helper()
	if old := o.roles[role]; old != "" {
		if !o.owns("container", old) {
			o.t.Fatalf("cannot confirm ownership of the container %s", role)
		}
		dockerOutput(o.t, check, "logs", old)
		Docker(o.t, "rm", "-f", old)
		gone := func(id string) bool { return id == old }
		o.refs["container"], o.logs = slices.DeleteFunc(o.refs["container"], gone), slices.DeleteFunc(o.logs, gone)
	}
	if o.roles == nil {
		o.roles = map[string]string{}
	}
	o.roles[role] = o.run(role, args...)
}

// CheckLogs reads both output streams of each long-running container
// before the exit removes it. A missing log is not an empty log.
func (x *Exit) CheckLogs(t *testing.T) {
	t.Helper()
	o := x.objects()
	if x.CheckOutput == nil || len(o.logs) == 0 {
		t.Fatal("no exit log check or no containers")
	}
	for _, id := range o.logs {
		if !o.owns("container", id) {
			t.Fatal("cannot confirm ownership of the exit's log source")
		}
		dockerOutput(t, x.CheckOutput, "logs", id)
	}
}

func (o *objects) volume(role, dst string) string {
	name := o.name(role)
	if id := o.make("volume", "volume", "create", "--label", o.label(), name); id != name || !o.owns("volume", id) {
		o.t.Fatalf("the runtime did not create a labelled volume %s", name)
	}
	return "type=volume,src=" + name + ",dst=" + dst
}

// imageID returns an empty id only on a definite absence. An unavailable
// daemon or a failed template is not permission to acquire the reference.
func imageID(ref string) (string, error) {
	out, err := exec.Command("docker", "image", "inspect", "-f", "{{.Id}}", ref).Output()
	if e, ok := errors.AsType[*exec.ExitError](err); ok && len(strings.TrimSpace(string(out))) == 0 {
		msg := strings.TrimSpace(string(e.Stderr))
		msg = strings.TrimPrefix(strings.TrimPrefix(msg, "Error response from daemon: "), "Error: ")
		if msg == "No such image: "+ref || msg == "No such object: "+ref {
			return "", nil
		}
	}
	id := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(id, "sha256:") || len(id) != 71 {
		return "", fmt.Errorf("inspect image %s: got %q (%v)", ref, id, err)
	}
	return id, nil
}

// pull tracks only new digest references, never tags or pre-existing
// images. The local runtime must already hold the pinned registry (ADR-047
// decision 4). A pull by digest need not leave any tag behind.
func (o *objects) pull(ref string) string {
	o.t.Helper()
	name, digest, ok := strings.Cut(ref, "@sha256:")
	if !ok || len(digest) != 64 {
		o.t.Fatalf("the test image is not pinned: %s", ref)
	}
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		name = name[:i]
	}
	pinned := name + "@sha256:" + digest
	id, err := imageID(pinned)
	if err != nil {
		o.t.Fatal(err)
	}
	if id != "" {
		return pinned
	}
	if (ref == registryImage || ref == container.PostgresImage || ref == container.ObjectStoreImage) && os.Getenv("CI") != "true" {
		o.t.Fatal("a pinned infrastructure image is missing; only the exit job in CI may pull it (ADR-047 decision 4, L5)")
	}
	if err := container.Pull(o.t.Context(), container.Transient, func() error {
		out, err := exec.CommandContext(o.t.Context(), "docker", "pull", pinned).CombinedOutput()
		checkOutput(o.t, nil, out)
		if err != nil {
			return fmt.Errorf("docker pull %s: %w\n%s", pinned, err, out)
		}
		return nil
	}); err != nil {
		o.t.Fatal(err)
	}
	id, err = imageID(pinned)
	if err != nil || id == "" {
		o.t.Fatalf("no image for %s after pull: %v", pinned, err)
	}
	o.pulls[pinned] = id
	return pinned
}

// owns requires the full id as well as the label. Volumes are identified
// by name. Never fall back to a name when an id has disappeared.
func (o *objects) owns(kind, id string) bool {
	idField, labels := ".Id", ".Config.Labels"
	switch kind {
	case "volume":
		idField, labels = ".Name", ".Labels"
	case "network":
		labels = ".Labels"
	}
	format := fmt.Sprintf("{{%s}}\t{{with %s}}{{index . %q}}{{end}}", idField, labels, labelKey)
	out, err := exec.Command("docker", kind, "inspect", "-f", format, id).Output()
	return err == nil && strings.TrimSpace(string(out)) == id+"\t"+o.token
}

// A failed inspect proves no absence. Check the label lists even after
// an interrupted create, and report every object that remains.
func (o *objects) list(kind string) []string {
	args := []string{kind, "ls", "--quiet", "--filter", "label=" + o.label()}
	if kind != "volume" {
		args = append(args, "--no-trunc")
	}
	if kind == "container" || kind == "image" {
		args = append(args, "--all")
	}
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		o.t.Errorf("cannot list %s objects for %s: %v", kind, o.label(), err)
		return nil
	}
	return strings.Fields(string(out))
}

func (o *objects) cleanup() {
	for _, kind := range []string{"container", "network", "image", "volume"} {
		ids := o.refs[kind]
		for _, id := range o.list(kind) {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		// Commands and daemons join the namespaces of earlier containers.
		for _, id := range slices.Backward(ids) {
			if !o.owns(kind, id) {
				continue
			}
			args := []string{kind, "rm"}
			if kind == "container" {
				args = append(args, "-f") // no anonymous volumes
			}
			if out, err := exec.Command("docker", append(args, id)...).CombinedOutput(); err != nil {
				o.t.Logf("remove %s %s: %v: %s", kind, id, err, out)
			}
		}
		if left := o.list(kind); len(left) != 0 {
			o.t.Errorf("the exit left %s objects with %s: %v", kind, o.label(), left)
		}
	}
	for ref, want := range o.pulls {
		if id, err := imageID(ref); err != nil || id != want {
			o.t.Errorf("cannot confirm the exit's image %s at %s: %q (%v)", want, ref, id, err)
			continue
		}
		if out, err := exec.Command("docker", "image", "rm", "--no-prune", ref).CombinedOutput(); err != nil {
			o.t.Errorf("remove the exit's reference %s: %v: %s", ref, err, out)
		}
		if id, err := imageID(ref); err != nil || id != "" {
			o.t.Errorf("cannot confirm removal of %s: %q (%v)", ref, id, err)
		}
	}
}
