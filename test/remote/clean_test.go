// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/boot"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// C1: hand over only the public key. Both authors published using the
// same key on the author's machine. Inspect has not verified it yet.
func inspectArtifacts(t *testing.T, clean *exitenv.Machine, home, registry string, arts []artifact) {
	m := clean.With()
	m.T = t
	pub := filepath.Join(m.Work, "author.pub")
	exitenv.Write(t, pub, exitenv.Read(t, arts[0].key))
	m.Must("", "aiopsctl", "trust", "add", pub, "--ids", "acme/*", "--runtimes", "remote")
	trust, err := boot.ReadTrust(os.DirFS(home))
	if err != nil || len(trust.Signers) != 1 || trust.Signers[0].KeyID != exitenv.KeyID(t, pub) ||
		!slices.Equal(trust.Signers[0].IDs, []string{"acme/*"}) || !slices.Equal(trust.Signers[0].Runtimes, []string{"remote"}) {
		t.Fatalf("unexpected author trust: %+v, %v", trust, err)
	}
	withoutImages(t, m, registry, arts, true, func(a artifact) {
		out := m.Must("", "aiopsctl", "plugin", "inspect", a.spec).Out
		for _, line := range []string{"id: " + a.id, "runtimes: [remote]", "image: " + a.image, "signer: not verified",
			"row " + operations.Group(a.id) + ": plugin " + a.id + ", config null"} {
			if !slices.Contains(strings.Split(out, "\n"), line) {
				t.Errorf("inspect %s: missing %q in %s", a.id, line, out)
			}
		}
	})
}

// The clean machine's own engine and the job registry are independent
// witnesses: neither inspect nor install pulls or starts a plugin image.
// The image.json layer belongs to the artifact, not to the image graph.
func withoutImages(t *testing.T, m *exitenv.Machine, registry string, arts []artifact, inspect bool, step func(artifact)) {
	t.Helper()
	inventory := func() string {
		images := m.Must("", "docker", "image", "ls", "--all", "--no-trunc", "--digests", "--format", "{{.Repository}}@{{.Digest}} {{.ID}}").Out
		containers := m.Must("", "docker", "ps", "-a", "--no-trunc", "--format", "{{.ID}} {{.Image}}").Out
		for _, a := range arts {
			if strings.Contains(images+containers, a.image) {
				t.Errorf("unexpected plugin image or container for %s", a.id)
			}
		}
		return images + "\n" + containers
	}
	before, log := inventory(), registryLog(t, registry)
	for _, a := range arts {
		step(a)
	}
	if got := inventory(); got != before {
		t.Errorf("the clean runtime changed: before %q, after %q", before, got)
	}
	after := registryLog(t, registry)
	for _, a := range arts {
		prefix := "/v2/" + a.id + "/"
		_, digest, _ := strings.Cut(a.spec, "@")
		path := prefix + "manifests/" + digest
		if strings.Count(after, path) <= strings.Count(log, path) {
			t.Errorf("no request for the artifact of %s in the registry log", a.id)
		}
		unchanged, required := registryRequestPaths(t, a, inspect)
		for _, msg := range requestFailures(log, after, unchanged, required) {
			t.Error(msg)
		}
	}
}

// registryRequestPaths returns the registry paths that a step must not request during
// it and the paths that it must request at least once beyond the log before it: each
// artifact's manifests and image graph, and the layer image.json itself. Inspect reads
// only the annotation and must not fetch image.json; install must read the descriptor
// too (ADR-047 decision 25; ADR-063 decision 27).
func registryRequestPaths(t *testing.T, a artifact, inspect bool) (unchanged, required []string) {
	t.Helper()
	prefix := "/v2/" + a.id + "/"
	_, image, _ := strings.Cut(a.image, "@")
	unchanged = []string{prefix + "manifests/" + image, prefix + "manifests/image-" + strings.TrimPrefix(image, "sha256:")}
	for _, d := range exitenv.ReadIndex(t, a.signed) {
		if d.Digest.String() == image {
			doc := exitenv.ManifestOf(t, a.signed, d)
			unchanged = append(unchanged, prefix+"blobs/"+doc.Config.Digest.String())
			for _, layer := range doc.Layers {
				unchanged = append(unchanged, prefix+"blobs/"+layer.Digest.String())
			}
		}
	}
	if len(unchanged) <= 2 {
		t.Fatalf("no image graph for %s", a.id)
	}
	d, _ := exitenv.ArtifactOf(t, a.signed)
	for _, l := range exitenv.ManifestOf(t, a.signed, d).Layers {
		if l.MediaType != imageLayer {
			continue
		}
		p := prefix + "blobs/" + l.Digest.String()
		if inspect {
			unchanged = append(unchanged, p)
		} else {
			required = append(required, p)
		}
	}
	return unchanged, required
}

// requestFailures returns the standing rule failures over the registry log of a step:
// each unchanged path was requested as often as before, and each required path was
// requested at least once more than before.
func requestFailures(log, after string, unchanged, required []string) []string {
	var out []string
	for _, p := range unchanged {
		if strings.Count(after, p) != strings.Count(log, p) {
			out = append(out, "unexpected request for "+p)
		}
	}
	for _, p := range required {
		if strings.Count(after, p) <= strings.Count(log, p) {
			out = append(out, "no request for "+p+" in the registry log")
		}
	}
	return out
}

// The released image is the subject of the distribution artifact. Only
// dist use writes image.yaml and the record of the signed manifest.
func startServer(t *testing.T, x *exitenv.Exit, clean *exitenv.Machine, home string) process {
	t.Helper()
	if r := clean.Must("", "aiopsctl", "dist", "use", x.ServerImage); !strings.Contains(r.ErrOut, "restart-required: image") {
		t.Fatalf("dist use did not require a restart for the image: %s", r.ErrOut)
	}
	ref, ok := strings.CutPrefix(strings.TrimSpace(exitenv.Read(t, filepath.Join(home, "image.yaml"))), "image: ")
	if !ok || ref != x.ServerImage {
		t.Fatalf("dist use selected %q, want %s", ref, x.ServerImage)
	}
	want := fmt.Sprintf("sha256:%x", sha256.Sum256(x.Manifest))
	if cur, err := boot.ReadCurrent(os.DirFS(home)); err != nil || cur != want {
		t.Fatalf("verified/current: %q, %v; want %s", cur, err, want)
	}
	exitenv.Write(t, filepath.Join(home, "profiles", "dev", "aiops.patch.yml"), "- insert:\n"+
		"    - {id: state, plugin: aiops-test/test-state, roles: [api]}\n"+
		"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api, worker]}\n"+
		"    - {id: caller, plugin: aiops/example-caller, roles: [api, worker]}\n")
	clean.Must("", "docker", "pull", ref)
	refs := exitenv.RefsDirForHome(home)
	rt := exitenv.StoreRuntimeAt(clean.RuntimeSocket())
	stores := x.StartStores(t, refs, rt)
	id := strings.TrimSpace(clean.Must("", append([]string{"docker", "run", "-d", "--name", "exit-kernel"},
		exitenv.KernelArgs(home, refs, stores.Store.Network, ref)...)...).Out)
	t.Cleanup(func() {
		_ = clean.Run("", "docker", "rm", "-f", id)
	})
	stores.CheckStoreNetwork(t, rt, id)
	s := inspectProcess(t, clean, id)
	if s.ID != id || s.Image != ref {
		t.Fatalf("the clean machine started %+v, want %s from %s", s, id, ref)
	}
	waitState(t, home, func(s teststate.State) bool { return s.Ready && active(s, "reload-socket") })
	return s
}

type process struct {
	ID, Image, Started string
	PID                int
}

func inspectProcess(t *testing.T, m *exitenv.Machine, name string) process {
	t.Helper()
	// Read only the facts needed here. In particular do not dump the
	// environment. Config.Image is the requested reference, not proof of
	// the image that the runtime actually used.
	const fields = `{{.Id}} {{.Config.Image}} {{.State.StartedAt}} {{.State.Pid}} {{.State.Running}} {{.RestartCount}} {{.Image}}`
	out := m.Must("", "docker", "container", "inspect", "-f", fields, name).Out
	var p process
	var imageID string
	var running bool
	var restarts int
	if _, err := fmt.Sscan(out, &p.ID, &p.Image, &p.Started, &p.PID, &running, &restarts, &imageID); err != nil ||
		len(p.ID) != 64 || !running || p.PID <= 0 || restarts != 0 || !strings.HasPrefix(imageID, "sha256:") {
		t.Fatalf("%s: expected one running process without a restart: %q, %v", name, out, err)
	}
	// The classic store returns the config id instead of the manifest digest.
	if _, digest, ok := strings.Cut(p.Image, "@"); ok && imageID == digest {
		return p
	}
	refs := m.Must("", "docker", "image", "inspect", "-f", "{{json .RepoDigests}}", imageID).Out
	var digests []string
	if err := json.Unmarshal([]byte(refs), &digests); err != nil || !slices.Contains(digests, p.Image) {
		t.Fatalf("%s: image %s does not hold %s: %q, %v", name, imageID, p.Image, refs, err)
	}
	return p
}

func (p process) unchanged(t *testing.T, clean *exitenv.Machine) {
	t.Helper()
	m := clean.With()
	m.T = t
	if got := inspectProcess(t, m, p.ID); got != p {
		t.Fatalf("the process changed from %+v to %+v", p, got)
	}
}

func active(s teststate.State, id string) bool {
	return slices.ContainsFunc(s.Rows, func(r teststate.Row) bool { return r.ID == id && r.State == "ACTIVE" })
}

func waitState(t *testing.T, home string, ready func(teststate.State) bool) teststate.State {
	t.Helper()
	var s teststate.State
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(home, "run", teststate.File))
		var next teststate.State
		if err == nil && json.Unmarshal(b, &next) == nil {
			s = next
			if ready(s) {
				return s
			}
		}
	}
	t.Fatalf("the kernel never reached the expected state: %+v", s)
	return s
}

func installArtifacts(t *testing.T, clean *exitenv.Machine, home, registry string, arts []artifact) {
	m := clean.With()
	m.T = t
	fsys := os.DirFS(home)
	var want []boot.LockEntry
	withoutImages(t, m, registry, arts, false, func(a artifact) {
		r := m.Must("", "aiopsctl", "plugin", "install", a.spec, "--profile", "dev")
		if r.Out != "" || strings.Contains(r.ErrOut, "rebuild-required") || !strings.Contains(r.ErrOut, "result passed, generation ") {
			t.Fatalf("install of %s did not commit without a rebuild: %s%s", a.id, r.Out, r.ErrOut)
		}
		_, digest, _ := strings.Cut(a.spec, "@")
		want = append(want, boot.LockEntry{ID: a.id, Digest: digest})
		rec, err := boot.ReadRecord(fsys, digest)
		if err != nil || rec.Kind != "artifact" || rec.ID != a.id || rec.Signer != exitenv.KeyID(t, a.key) || !slices.Equal(rec.Runtimes, []string{"remote"}) {
			t.Fatalf("the verified record of %s: %v, signer %s", a.id, err, rec.Signer)
		}
		if st, err := boot.ReadAttestation("attestation.json", rec.Attestation); err != nil || st.Digest != digest || st.Name != a.id+"@0.1.0" {
			t.Fatalf("the installed attestation of %s: %+v, %v", a.id, st, err)
		}
		kept, err := boot.ReadKept(fsys, a.id, digest)
		_, layers := exitenv.ArtifactOf(t, a.signed)
		if err != nil || !bytes.Equal(kept.Manifest, layers[exitenv.LayerManifest]) || !bytes.Equal(kept.Bundle, layers[exitenv.LayerBundle]) {
			t.Fatalf("%s: installed files differ from the signed artifact: %v", a.id, err)
		}
		checkUnit(t, home, a)
	})
	if lock, err := boot.ReadLock(fsys, "dev"); err != nil || !slices.Equal(lock, want) {
		t.Fatalf("plugins.lock: %v, %v; want %v", lock, err, want)
	}
	profile := exitenv.Read(t, filepath.Join(home, "profiles", "dev", "profile.yaml"))
	if !strings.Contains(profile, "bundles: [aiops-core, aiops-base, aiops-selfhost, acme/echo, acme/stamper-remote]\n") {
		t.Fatalf("unexpected dev profile: %s", profile)
	}
	for _, a := range arts {
		reason := fmt.Sprintf(`the instance of %s did not answer: run "aiopsctl plugin start %s"`, a.id, a.id)
		rolledBack(t, m, home, a.row(), "PENDING", reason)
	}
}

// C2 and D2 run the client without a network. The state of the rejected
// generation, its reason and the generation number must match the server.
func rolledBack(t *testing.T, m *exitenv.Machine, home, row, state, reason string) {
	t.Helper()
	before := exitenv.HomeAndDirs(t, home)
	r := m.Offline("", "aiopsctl", "plugin", "enable", row, "--profile", "dev")
	_, result, ok := strings.Cut(r.ErrOut, "result rolled back, generation ")
	var generation uint64
	if _, err := fmt.Sscanf(result, "%d,", &generation); !ok || err != nil || r.Code != 1 || r.Out != "" || generation == 0 ||
		!strings.Contains(r.ErrOut, "row "+row+": not ACTIVE ("+state+")\n") {
		t.Fatalf("enable %s: exit %d, %s%s", row, r.Code, r.Out, r.ErrOut)
	}
	if err := exitenv.CheckRollbackRow(r.ErrOut, row, reason); err != nil {
		t.Fatalf("enable %s: %v\n%s%s", row, err, r.Out, r.ErrOut)
	}
	s := waitState(t, home, func(s teststate.State) bool {
		return s.Reload != nil && s.Reload.Generation == generation && s.Reload.Status == "rolled back"
	})
	want := teststate.Verdict{ID: row, Outcome: "fail", State: state, Detail: reason}
	if !slices.Contains(s.Reload.Verdict, want) || s.Reload.Rollback == nil || s.Reload.Rollback.Error != "" || active(s, row) {
		t.Errorf("expected %v and a successful rollback: %+v", want, s.Reload)
	}
	if diff := exitenv.Changed(before, exitenv.HomeAndDirs(t, home)); len(diff) != 0 {
		t.Errorf("rolled-back enable of %s changed %v", row, diff)
	}
}

func (a artifact) row() string {
	name := operations.Group(a.id)
	return name + ":" + name
}

// The registry paths of an artifact hold the layer image.json unchanged for inspect,
// while install must request it beyond the log; requestFailures holds both counts.
func TestExitCleanRegistryRequestPaths(t *testing.T) {
	const imageLayerType = "application/vnd.aiops.plugin.image.v1+json"
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "blobs", "sha256"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := exitenv.Put(t, dir, ocispec.MediaTypeImageConfig, []byte(`{}`))
	layer := exitenv.Put(t, dir, ocispec.MediaTypeImageLayer, []byte("layer"))
	img := exitenv.PutManifest(t, dir, ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    cfg,
		Layers:    []ocispec.Descriptor{layer},
	}, nil)
	imageJSON := exitenv.Put(t, dir, imageLayerType, []byte(`{"mediaType":"application/vnd.oci.image.manifest.v1+json"}`))
	art := exitenv.PutManifest(t, dir, ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: "application/vnd.aiops.plugin.v1",
		Layers:       []ocispec.Descriptor{imageJSON},
	}, nil)
	exitenv.WriteIndex(t, dir, []ocispec.Descriptor{img, art})
	repo := "registry.test/acme/echo"
	a := artifact{id: "acme/echo", signed: dir, image: repo + "@" + img.Digest.String(), spec: "oci://" + repo + "@" + art.Digest.String()}
	prefix := "/v2/" + a.id + "/"
	want := prefix + "blobs/" + imageJSON.Digest.String()
	unchanged, required := registryRequestPaths(t, a, true)
	if !slices.Contains(unchanged, want) || slices.Contains(required, want) {
		t.Errorf("inspect: unchanged %v, required %v; want %s unchanged only", unchanged, required, want)
	}
	unchanged, required = registryRequestPaths(t, a, false)
	if !slices.Contains(required, want) || slices.Contains(unchanged, want) {
		t.Errorf("install: unchanged %v, required %v; want %s required only", unchanged, required, want)
	}
	if got := requestFailures(want+"\n", want+"\n", nil, []string{want}); !slices.Equal(got, []string{"no request for " + want + " in the registry log"}) {
		t.Errorf("an absent request: %v", got)
	}
	if got := requestFailures(want+"\n", want+"\n"+want+"\n", nil, []string{want}); len(got) != 0 {
		t.Errorf("a present request: %v", got)
	}
	if got := requestFailures("", want+"\n", []string{want}, nil); !slices.Equal(got, []string{"unexpected request for " + want}) {
		t.Errorf("an unexpected request: %v", got)
	}
}
