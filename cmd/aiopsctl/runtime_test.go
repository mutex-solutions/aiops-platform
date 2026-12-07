// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The rows of ADR-047 decision 39 that the code of remote code rests on, run again on
// the pinned container runtime of the CI job remote-runtime (G3-D7, G3-D8): row 1, a
// build that exports one image manifest and no index; row 2, a registry that serves the
// pushed bytes, which the runtime pulls and runs by that digest; row 3, a container
// that reports its manifest digest as its image; and row 7, Compose on the fragment.
// Each case needs a container runtime, so -short skips it and so does a run without
// AIOPS_REMOTE_RUNTIME, which make remote-runtime sets; the target fails on a skip.

// remoteRuntime skips t unless make remote-runtime runs it.
func remoteRuntime(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("needs a container runtime; make remote-runtime runs it")
	}
	if os.Getenv("AIOPS_REMOTE_RUNTIME") == "" {
		t.Skip("AIOPS_REMOTE_RUNTIME is not set; make remote-runtime sets it on the pinned container runtime")
	}
}

// standInMain is the program of the images of these cases: a static binary that waits for
// the termination signal, built with no module but the standard library.
const standInMain = `package main

import (
	"os"
	"os/signal"
	"syscall"
)

func main() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGTERM, os.Interrupt)
	<-c
}
`

// runtimeCmd runs a program of the container runtime and returns its output.
func runtimeCmd(t testing.TB, name string, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// docker runs docker and fails t when it fails.
func docker(t testing.TB, args ...string) string {
	t.Helper()
	out, err := runtimeCmd(t, "docker", args...)
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// unitName returns a name of the form of a unit name (ADR-047 decision 46) that no
// other run uses.
func unitName(t testing.TB) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "remote-plugin-guard-" + hex.EncodeToString(b)
}

// buildStandIn builds an image of the stand-in, labelled with label so that two labels
// give two digests, with the build command of the runtime as plugin pack runs it (row 1:
// --provenance=false and the platform), into an OCI image layout. It returns the layout
// and the digest of its one image manifest, and fails t unless index.json names exactly
// one manifest, of the image manifest media type, whose blob hashes to its digest.
func buildStandIn(t testing.TB, label string) (string, string) {
	t.Helper()
	ctx := t.TempDir()
	files := map[string]string{"main.go": standInMain, "go.mod": "module standin\n\ngo 1.26\n",
		"Containerfile": "FROM scratch\nCOPY stand-in /stand-in\nLABEL org.aiops.guard=" + label + "\nENTRYPOINT [\"/stand-in\"]\n"}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(ctx, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gobuild := exec.Command("go", "build", "-trimpath", "-o", "stand-in", ".")
	gobuild.Dir, gobuild.Env = ctx, append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOFLAGS=", "GOWORK=off")
	if out, err := gobuild.CombinedOutput(); err != nil {
		t.Fatalf("go build of the stand-in: %v\n%s", err, out)
	}
	dir := filepath.Join(t.TempDir(), "layout")
	docker(t, "buildx", "build", "--platform", "linux/amd64", "--provenance=false", "-f", filepath.Join(ctx, "Containerfile"),
		"--output", "type=oci,tar=false,dest="+dir, ctx)
	var index struct {
		Manifests []struct{ MediaType, Digest string }
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err == nil {
		err = json.Unmarshal(b, &index)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Manifests) != 1 || index.Manifests[0].MediaType != ocitest.ManifestType {
		t.Fatalf("index.json of the build names %+v; want one %s", index.Manifests, ocitest.ManifestType)
	}
	d := index.Manifests[0].Digest
	blob, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", strings.TrimPrefix(d, "sha256:")))
	if err != nil {
		t.Fatal(err)
	}
	if got := ocitest.Digest(blob); got != d {
		t.Fatalf("the manifest blob hashes to %s; index.json names %s", got, d)
	}
	return dir, d
}

// push pushes the layout dir to reg as the repository name and returns the reference
// by digest of its image, which the runtime removes from its store when t ends.
func push(t *testing.T, reg *ocitest.Registry, name, dir, digest string) string {
	t.Helper()
	pushLayout(t, reg, name, dir)
	ref := reg.Host + "/" + name + "@" + digest
	t.Cleanup(func() { _, _ = runtimeCmd(t, "docker", "image", "rm", "-f", ref) })
	return ref
}

// Row 1: the build exports exactly one image manifest, for the platform asked, and no
// index of an attestation.
func TestRemoteRuntimeBuildsOneManifest(t *testing.T) {
	remoteRuntime(t)
	dir, d := buildStandIn(t, "1")
	var m struct {
		MediaType string
		Config    struct{ Digest string }
		Manifests []json.RawMessage
	}
	b, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", strings.TrimPrefix(d, "sha256:")))
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		t.Fatal(err)
	}
	if m.MediaType != ocitest.ManifestType || m.Manifests != nil {
		t.Errorf("the manifest %s is of the media type %q with %d manifests; want an image manifest", d, m.MediaType, len(m.Manifests))
	}
	var config struct{ Architecture, OS string }
	b, err = os.ReadFile(filepath.Join(dir, "blobs", "sha256", strings.TrimPrefix(m.Config.Digest, "sha256:")))
	if err == nil {
		err = json.Unmarshal(b, &config)
	}
	if err != nil || config.OS != "linux" || config.Architecture != "amd64" {
		t.Errorf("the image is for %s/%s (%v); want linux/amd64", config.OS, config.Architecture, err)
	}
}

// Rows 2 and 3: the registry serves the manifest that was pushed, byte for byte; the
// runtime pulls the image by that digest and runs it; and the container reports the
// reference by digest that created it as Config.Image and the manifest digest as Image.
func TestRemoteRuntimePullsAndRunsByDigest(t *testing.T) {
	remoteRuntime(t)
	dir, d := buildStandIn(t, "2")
	reg := ocitest.New(t, ocitest.Options{})
	ref := push(t, reg, "guard/stand-in", dir, d)
	served, ok := reg.Fetch("guard/stand-in", d)
	want, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", strings.TrimPrefix(d, "sha256:")))
	if err != nil || !ok || string(served) != string(want) || ocitest.Digest(served) != d {
		t.Fatalf("the registry serves %d bytes for %s (%v); want the %d bytes pushed", len(served), d, err, len(want))
	}
	docker(t, "pull", ref)
	var digests []string
	if err := json.Unmarshal([]byte(docker(t, "image", "inspect", "--format", "{{json .RepoDigests}}", ref)), &digests); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(digests, ref) {
		t.Errorf("the pulled image has the digests %q; want %s", digests, ref)
	}
	name := unitName(t)
	t.Cleanup(func() { _, _ = runtimeCmd(t, "docker", "rm", "-f", name) })
	docker(t, "run", "-d", "--name", name, "--network", "none", ref)
	if got := docker(t, "inspect", "--format", "{{.State.Running}} {{.Config.Image}} {{.Image}}", name); got != "true "+ref+" "+d {
		t.Errorf("the container reports %q; want %q", got, "true "+ref+" "+d)
	}
}

// fragment is the compose fragment in the form that row 7 of ADR-047 decision 39 ran,
// which the note of 2026-12-07 at decision 31 fixes for the renderer.
func fragment(unit, ref, instance string) string {
	return "name: " + unit + `
services:
  instance:
    container_name: ` + unit + `
    image: ` + ref + `
    user: "65532:65532"
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    environment:
      AIOPS_REMOTE_LISTEN: "0.0.0.0:7443"
      AIOPS_REMOTE_CREDENTIALS: /aiops/identity
    volumes:
      - type: bind
        source: ` + instance + `
        target: /aiops/identity
        read_only: true
        bind:
          create_host_path: false
    networks: [unit]
networks:
  unit:
    name: ` + unit + `
    driver: bridge
    internal: true
    enable_ipv6: false
    driver_opts:
      com.docker.network.bridge.gateway_mode_ipv4: isolated
      com.docker.network.bridge.gateway_mode_ipv6: isolated
`
}

// Row 7: Compose runs the fragment. It takes the keys that the template writes, starts
// nothing on a second run, replaces the container when the digest of the fragment
// changes, refuses to touch a container of the unit name that it did not create, and
// uses a network of the unit name that it did not create, with a warning, which the
// check of ADR-047 decision 50 closes.
func TestRemoteRuntimeComposeFragment(t *testing.T) {
	remoteRuntime(t)
	reg := ocitest.New(t, ocitest.Options{})
	dir1, d1 := buildStandIn(t, "7a")
	dir2, d2 := buildStandIn(t, "7b")
	ref1, ref2 := push(t, reg, "guard/stand-in", dir1, d1), push(t, reg, "guard/stand-in", dir2, d2)
	unit, home := unitName(t), t.TempDir()
	instance, file := filepath.Join(home, "remote", "instances", "guard"), filepath.Join(home, "compose.yaml")
	if err := os.MkdirAll(instance, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(ref string) {
		if err := os.WriteFile(file, []byte(fragment(unit, ref, instance)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	compose := func(args ...string) (string, error) {
		return runtimeCmd(t, "docker", append([]string{"compose", "-f", file}, args...)...)
	}
	t.Cleanup(func() {
		_, _ = compose("down")
		_, _ = runtimeCmd(t, "docker", "rm", "-f", unit)
		_, _ = runtimeCmd(t, "docker", "network", "rm", unit)
	})
	up := func() {
		t.Helper()
		if out, err := compose("up", "-d"); err != nil {
			t.Fatalf("docker compose up -d: %v\n%s", err, out)
		}
	}
	type state struct {
		ID, Image  string
		Config     struct{ User string }
		HostConfig struct {
			CapDrop, SecurityOpt []string
			RestartPolicy        struct{ Name string }
			PortBindings         map[string]any
		}
		Mounts []struct {
			Type, Source, Destination string
			RW                        bool
		}
		NetworkSettings struct{ Networks map[string]any }
	}
	inspect := func() state {
		t.Helper()
		var s []state
		if err := json.Unmarshal([]byte(docker(t, "inspect", unit)), &s); err != nil || len(s) != 1 {
			t.Fatalf("docker inspect %s: %v", unit, err)
		}
		return s[0]
	}

	write(ref1)
	if out, err := compose("config", "-q"); err != nil {
		t.Fatalf("docker compose config -q: %v\n%s", err, out)
	}
	up()
	first := inspect()
	if first.Image != d1 || first.Config.User != "65532:65532" || !slices.Equal(first.HostConfig.CapDrop, []string{"ALL"}) ||
		!slices.Equal(first.HostConfig.SecurityOpt, []string{"no-new-privileges:true"}) ||
		(first.HostConfig.RestartPolicy.Name != "no" && first.HostConfig.RestartPolicy.Name != "") || len(first.HostConfig.PortBindings) != 0 {
		t.Errorf("the container of the fragment: %+v", first)
	}
	if len(first.Mounts) != 1 || first.Mounts[0].Type != "bind" || first.Mounts[0].Source != instance ||
		first.Mounts[0].Destination != "/aiops/identity" || first.Mounts[0].RW {
		t.Errorf("the mounts of the container: %+v; want the instance directory alone, read-only", first.Mounts)
	}
	if len(first.NetworkSettings.Networks) != 1 || first.NetworkSettings.Networks[unit] == nil {
		t.Errorf("the networks of the container: %v; want %s alone", first.NetworkSettings.Networks, unit)
	}
	want := "true false map[com.docker.network.bridge.gateway_mode_ipv4:isolated com.docker.network.bridge.gateway_mode_ipv6:isolated]"
	if got := docker(t, "network", "inspect", "--format", "{{.Internal}} {{.EnableIPv6}} {{.Options}}", unit); got != want {
		t.Errorf("the network of the fragment: %q; want %q", got, want)
	}

	up()
	if again := inspect(); again.ID != first.ID {
		t.Errorf("a second up replaced the container %s with %s; want the same container", first.ID, again.ID)
	}

	write(ref2)
	up()
	if changed := inspect(); changed.ID == first.ID || changed.Image != d2 {
		t.Errorf("after the digest changed the container is %s of %s; want a new container of %s", changed.ID, changed.Image, d2)
	}

	if out, err := compose("down"); err != nil {
		t.Fatalf("docker compose down: %v\n%s", err, out)
	}
	other := docker(t, "run", "-d", "--name", unit, "--network", "none", ref1)
	if out, err := compose("up", "-d"); err == nil || !strings.Contains(out, "already in use") {
		t.Errorf("up with a container of the unit name that Compose did not create: %v\n%s\nwant a refusal that names the conflict", err, out)
	}
	if got := docker(t, "inspect", "--format", "{{.Id}} {{.State.Running}}", unit); got != other+" true" {
		t.Errorf("the container that Compose did not create reads %q; want %q, untouched", got, other+" true")
	}
	docker(t, "rm", "-f", unit)
	_, _ = compose("down")

	docker(t, "network", "create", unit)
	out, err := compose("up", "-d")
	if err != nil || !strings.Contains(out, "exists but was not created by compose") {
		t.Errorf("up on a network of the unit name that Compose did not create: %v\n%s\nwant the warning and exit 0", err, out)
	}
}
