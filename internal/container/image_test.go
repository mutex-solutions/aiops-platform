// SPDX-License-Identifier: Apache-2.0

package container

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The part Image of the toolbox (ADR-047 decisions 24 and 41; G3-D16, G3-D36 and
// G3-D40). The T1 cases replay what the runtime answered in the runs of ADR-047
// decision 39 and of the machine of ADR-020's fence run (row F-MACHINE): the server of
// Docker Engine 29.10.0 and the server Podman Engine 6.1.3 at API 1.44 that its socket
// reports; the runtime cases build examples/echoer-remote on the pinned runtime of make
// remote-runtime.

// The servers that docker version --format {{json .Server}} printed, in the fields that
// Image reads.
const (
	dockerServer = `{"Platform":{"Name":"Docker Engine - Community"},"Version":"29.10.0","Os":"linux","Arch":"amd64",` +
		`"Components":[{"Name":"Engine","Version":"29.10.0"},{"Name":"containerd","Version":"v2.4.2"},{"Name":"runc","Version":"1.5.3"},{"Name":"docker-init","Version":"0.19.0"}]}`
	podmanServer = `{"Platform":{"Name":"linux/amd64/fedora-45"},"Version":"6.1.3","ApiVersion":"1.44","Os":"linux","Arch":"amd64",` +
		`"Components":[{"Name":"Podman Engine","Version":"6.1.3","Details":{"APIVersion":"6.1.3","Arch":"amd64","Os":"linux"}},` +
		`{"Name":"Conmon","Version":"conmon version 2.2.1"},{"Name":"OCI Runtime (crun)","Version":"crun version 1.29.1"}]}`
	// buildxOCI is the refusal of buildx v0.39.1 of an OCI export on a server that reports
	// no containerd image store, the first line of its error.
	buildxOCI = "ERROR: OCI exporter is not supported for the docker driver."
)

// fake answers each command that Image runs, as the runtime of a case would, and keeps
// the calls and the files of the build context at the build.
type fake struct {
	server, gomod string // what docker version and go env GOMOD print; no server is an engine that does not answer
	index         string // the media type of the one descriptor that index.json of the build names
	build         error  // what the build fails with
	calls         []Cmd
	context       []string
	digest        string // the digest of the manifest that the build wrote
}

func (f *fake) exec(_ context.Context, c Cmd) ([]byte, error) {
	f.calls = append(f.calls, c)
	switch line := c.Name + " " + strings.Join(c.Args, " "); {
	case line == "docker version --format {{json .Server}}":
		if f.server == "" {
			return nil, errors.New("exit status 1: Cannot connect to the Docker daemon. Is the docker daemon running?")
		}
		return []byte(f.server + "\n"), nil
	case line == "docker buildx version":
		return []byte("github.com/docker/buildx v0.39.1 334b63fe2bb0f0e89a8fd067704a0d113f57ec25\n"), nil
	case line == "go env GOMOD":
		return []byte(f.gomod + "\n"), nil
	case c.Name == "go" && len(c.Args) > 4 && c.Args[0] == "build":
		return nil, os.WriteFile(c.Args[slices.Index(c.Args, "-o")+1], []byte("\x7fELF a static binary"), 0o755)
	case strings.HasPrefix(line, "docker buildx build "):
		dir := c.Args[len(c.Args)-1]
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				f.context = append(f.context, filepath.ToSlash(rel))
			}
			return err
		})
		if f.build != nil {
			return nil, f.build
		}
		_, dest, _ := strings.Cut(c.Args[slices.Index(c.Args, "--output")+1], "dest=")
		f.digest = layout(dest, cmpOr(f.index, imageManifest))
		return nil, nil
	default:
		return nil, fmt.Errorf("the fake runtime runs no %s", line)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// layout writes an OCI image layout into dir, as a build exports it, whose index.json
// names one manifest of the media type mediaType, and returns its digest.
func layout(dir, mediaType string) string {
	blob := func(b []byte) string {
		sum := sha256.Sum256(b)
		h := hex.EncodeToString(sum[:])
		_ = os.MkdirAll(filepath.Join(dir, "blobs", "sha256"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "blobs", "sha256", h), b, 0o644)
		return "sha256:" + h
	}
	config := []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`)
	layer := []byte("a layer")
	m := fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":%q,"size":%d}]}`, mediaType, blob(config), len(config), blob(layer), len(layer))
	if mediaType != imageManifest {
		m = fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":%q,"size":%d}]}`, mediaType, imageManifest, blob(m), len(m))
	}
	d := blob(m)
	_ = os.WriteFile(filepath.Join(dir, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "index.json"), fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"mediaType":%q,"digest":%q,"size":%d}]}`, mediaType, d, len(m)), 0o644)
	return d
}

// plugin writes the plugin directory of a case: the manifest of examples/echoer-remote,
// its build file and main package, and beside them an artifact/ written by an earlier
// pack, a directory that holds an OCI image layout, one whose subdirectory holds one, and
// files that the context keeps.
func plugin(t testing.TB) string {
	t.Helper()
	manifest, err := os.ReadFile(filepath.Join("..", "..", "examples", "echoer-remote", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string]string{
		"plugin.yaml": string(manifest), "Containerfile": "FROM scratch\nCOPY echoer-remote /echoer-remote\nWORKDIR /\n",
		"bundle.yaml": "- insert: []\n", "cmd/echoer-remote/main.go": "package main\n", "notes/readme.md": "# notes\n",
		"artifact/index.json": "{}", "artifact/oci-layout": "{}", "cache/oci-layout": "{}", "cache/blobs/sha256/ab": "x",
		"deep/keep.txt": "kept", "deep/a/oci-layout": "{}", "deep/a/index.json": "{}",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Image compiles ./cmd/<name> of the plugin directory, inside the module that holds it,
// as one static binary at the first word of entrypoint in a build context of its own:
// the plugin directory without artifact/ and without any directory that holds an
// oci-layout file, with no flag of GOFLAGS of the environment of aiopsctl, as -race under
// make remote-runtime, which would ask for cgo. It builds with buildx for the platform of
// the runtime with no attestation, returns the layout with its one image manifest, and
// leaves no context.
func TestImage(t *testing.T) {
	t.Run("the context", func(t *testing.T) {
		dir, out := plugin(t), filepath.Join(t.TempDir(), "image")
		f := &fake{server: dockerServer, gomod: filepath.Join(filepath.Dir(dir), "go.mod")}
		l, err := Runtime{Exec: f.exec}.Image(t.Context(), launch.ImageRequest{Dir: dir, Out: out})
		if err != nil || l != (launch.ImageLayout{Layout: out, Digest: f.digest, Platform: "linux/amd64"}) || f.digest == "" {
			t.Fatalf("Image = %+v, %v; want the layout %s of %s for linux/amd64", l, err, out, f.digest)
		}
		build := f.calls[len(f.calls)-1]
		ctx := build.Args[len(build.Args)-1]
		want := []string{"buildx", "build", "--platform", "linux/amd64", "--provenance=false", "-f", filepath.Join(ctx, "Containerfile"),
			"--output", "type=oci,tar=false,dest=" + out, ctx}
		if !slices.Equal(build.Args, want) || build.Name != "docker" {
			t.Errorf("the build ran %s %q; want docker %q", build.Name, build.Args, want)
		}
		slices.Sort(f.context)
		if want := []string{"Containerfile", "bundle.yaml", "cmd/echoer-remote/main.go", "deep/keep.txt", "echoer-remote", "notes/readme.md", "plugin.yaml"}; !slices.Equal(f.context, want) {
			t.Errorf("the build context held %q; want %q", f.context, want)
		}
		i := slices.IndexFunc(f.calls, func(c Cmd) bool { return c.Name == "go" && c.Args[0] == "build" })
		if i < 0 {
			t.Fatalf("no go build ran: %+v", f.calls)
		}
		gobuild := f.calls[i]
		if want := []string{"build", "-trimpath", "-tags=grpcnotrace", "-o", filepath.Join(ctx, "echoer-remote"), "./cmd/echoer-remote"}; gobuild.Dir != dir || !slices.Equal(gobuild.Args, want) ||
			!slices.Contains(gobuild.Env, "CGO_ENABLED=0") || !slices.Contains(gobuild.Env, "GOOS=linux") || !slices.Contains(gobuild.Env, "GOARCH=amd64") ||
			!slices.Contains(gobuild.Env, "GOFLAGS=-trimpath") {
			t.Errorf("the compile ran %+v; want go %q in %s with CGO_ENABLED=0, GOOS=linux, GOARCH=amd64 and GOFLAGS=-trimpath", gobuild, want, dir)
		}
		if _, err := os.Stat(ctx); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the build context %s is left: %v", ctx, err)
		}
	})
	t.Run("the go env file", func(t *testing.T) {
		// GOFLAGS of the go env file, which go env -w writes, does not reach the compile
		// either: go reads that file where the variable is empty.
		dir := plugin(t)
		f := &fake{server: dockerServer, gomod: filepath.Join(filepath.Dir(dir), "go.mod")}
		if _, err := (Runtime{Exec: f.exec}).Image(t.Context(), launch.ImageRequest{Dir: dir, Out: filepath.Join(t.TempDir(), "image")}); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(f.calls, func(c Cmd) bool { return c.Name == "go" && c.Args[0] == "build" })
		env := filepath.Join(t.TempDir(), "go.env")
		if err := os.WriteFile(env, []byte("GOFLAGS=-race\n"), 0o600); err != nil || i < 0 {
			t.Fatalf("no go build ran (%v): %+v", err, f.calls)
		}
		cmd := exec.Command("go", "env", "GOFLAGS")
		cmd.Env = append(append(os.Environ(), "GOENV="+env), f.calls[i].Env...)
		if out, err := cmd.Output(); err != nil || strings.Contains(string(out), "-race") {
			t.Errorf("under the environment of the compile %q, a go env file with GOFLAGS=-race gives GOFLAGS %q, %v", f.calls[i].Env, out, err)
		}
	})
	t.Run("no module", func(t *testing.T) {
		f := &fake{server: dockerServer, gomod: os.DevNull}
		if _, err := (Runtime{Exec: f.exec}).Image(t.Context(), launch.ImageRequest{Dir: plugin(t), Out: filepath.Join(t.TempDir(), "image")}); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(f.calls, func(c Cmd) bool { return c.Name == "go" && c.Args[0] == "build" }) || slices.Contains(f.context, "echoer-remote") {
			t.Errorf("a plugin directory in no Go module compiled %+v and gave the context %q; want no compile", f.calls, f.context)
		}
	})
	// A path of the plugin directory at the entrypoint's first word, as the fixtures/ of a
	// plugin named fixtures, is where the binary would go: go build would write it inside
	// that directory, and the image would run a directory (ADR-048 decision 28).
	t.Run("a path where the binary goes", func(t *testing.T) {
		dir := plugin(t)
		if err := errors.Join(os.Mkdir(filepath.Join(dir, "echoer-remote"), 0o755), os.WriteFile(filepath.Join(dir, "echoer-remote", "README.md"), []byte("# x\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
		f := &fake{server: dockerServer, gomod: filepath.Join(filepath.Dir(dir), "go.mod")}
		_, err := Runtime{Exec: f.exec}.Image(t.Context(), launch.ImageRequest{Dir: dir, Out: filepath.Join(t.TempDir(), "image")})
		if err == nil || !strings.Contains(err.Error(), "holds echoer-remote, where the binary of ./cmd/echoer-remote goes") ||
			slices.ContainsFunc(f.calls, func(c Cmd) bool {
				return c.Name == "go" && c.Args[0] == "build" || c.Name == "docker" && c.Args[0] == "buildx" && c.Args[1] == "build"
			}) {
			t.Errorf("a plugin directory with a directory echoer-remote: %v, calls %+v; want a refusal that names it, before any build", err, f.calls)
		}
	})
	// The image of a plugin whose entrypoint names no binary, the Python form of ADR-061
	// decision 51: Image compiles nothing, the build context is the plugin directory
	// without artifact/ and without any directory that holds an oci-layout, with wheels/
	// kept, which the Containerfile installs from, and the build runs with the arguments
	// of the Go form (ADR-047 decision 24, its note of 2026-12-11; G4-D24).
	t.Run("a plugin whose entrypoint names no binary", func(t *testing.T) {
		manifest := "manifestVersion: \"1.0\"\nid: acme/pyprobe\nversion: 0.1.0\ntitle: Pyprobe\nlicense: Apache-2.0\n" +
			"publisher: {id: acme}\nstability: experimental\nscope: [process]\nruntimes: [remote]\n" +
			"entrypoint: python -m acme_pyprobe\nuses:\n  - {key: probe, major: 0, as: need}\nprovides: []\n" +
			"registers: []\nhooks: []\nconfigSchema: {}\ndurable: []\nrequires: {remoteProtocol: [0], definitions: {}}\n"
		dir, out := t.TempDir(), filepath.Join(t.TempDir(), "image")
		for name, data := range map[string]string{
			"plugin.yaml": manifest, "plugin.toml": "id = \"acme/pyprobe\"\n",
			"Containerfile":            "FROM python@sha256:4a68d316\nCOPY . /plugin\nWORKDIR /plugin\n",
			"acme_pyprobe/__init__.py": "", "notes/readme.md": "# notes\n",
			"wheels/aiops_sdk-0.1.0-py3-none-any.whl":          "a wheel",
			"wheels/protobuf-7.36.2-cp312-cp312-manylinux.whl": "a wheel",
			"artifact/oci-layout":                              "{}", "artifact/index.json": "{}", "cache/oci-layout": "{}",
		} {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o644)); err != nil {
				t.Fatal(err)
			}
		}
		f := &fake{server: dockerServer, gomod: os.DevNull}
		l, err := Runtime{Exec: f.exec}.Image(t.Context(), launch.ImageRequest{Dir: dir, Out: out})
		if err != nil || l != (launch.ImageLayout{Layout: out, Digest: f.digest, Platform: "linux/amd64"}) || f.digest == "" {
			t.Fatalf("Image = %+v, %v; want the layout %s of %s for linux/amd64", l, err, out, f.digest)
		}
		// Nothing of the plugin's code is compiled: no program of the Go toolchain runs.
		if slices.ContainsFunc(f.calls, func(c Cmd) bool { return c.Name == "go" }) {
			t.Errorf("the image of a plugin with no binary ran %+v; want no compile", f.calls)
		}
		build := f.calls[len(f.calls)-1]
		ctx := build.Args[len(build.Args)-1]
		want := []string{"buildx", "build", "--platform", "linux/amd64", "--provenance=false", "-f", filepath.Join(ctx, "Containerfile"),
			"--output", "type=oci,tar=false,dest=" + out, ctx}
		if !slices.Equal(build.Args, want) || build.Name != "docker" {
			t.Errorf("the build ran %s %q; want docker %q", build.Name, build.Args, want)
		}
		slices.Sort(f.context)
		if want := []string{"Containerfile", "acme_pyprobe/__init__.py", "notes/readme.md", "plugin.toml", "plugin.yaml",
			"wheels/aiops_sdk-0.1.0-py3-none-any.whl", "wheels/protobuf-7.36.2-cp312-cp312-manylinux.whl"}; !slices.Equal(f.context, want) {
			t.Errorf("the build context held %q; want %q: the plugin directory without artifact/ and the layout, with wheels/ kept", f.context, want)
		}
		if _, err := os.Stat(ctx); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the build context %s is left: %v", ctx, err)
		}
	})
	t.Run("an index", func(t *testing.T) {
		f := &fake{server: dockerServer, gomod: os.DevNull, index: "application/vnd.oci.image.index.v1+json"}
		_, err := Runtime{Exec: f.exec}.Image(t.Context(), launch.ImageRequest{Dir: plugin(t), Out: filepath.Join(t.TempDir(), "image")})
		if err == nil || !strings.Contains(err.Error(), "application/vnd.oci.image.index.v1+json") || errors.Is(err, launch.ErrNoRuntime) {
			t.Errorf("a build that exports an index: %v; want a refusal that names the media type", err)
		}
	})
}

// With no container runtime Image answers ErrNoRuntime, whose text names the program and
// its error; on a socket where buildx cannot build, as Podman's, it names docker buildx
// (G3-D40). A build of the author's file that fails on Docker is no missing runtime.
func TestImageWithNoRuntime(t *testing.T) {
	q := func(t testing.TB) launch.ImageRequest {
		return launch.ImageRequest{Dir: plugin(t), Out: filepath.Join(t.TempDir(), "image")}
	}
	t.Run("no docker", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := Runtime{}.Image(t.Context(), q(t))
		if !errors.Is(err, launch.ErrNoRuntime) || !strings.HasPrefix(err.Error(), "no container runtime: docker: ") {
			t.Errorf("Image under a PATH with no docker: %v; want ErrNoRuntime, 'no container runtime: docker: <error>'", err)
		}
	})
	t.Run("no daemon", func(t *testing.T) {
		f := &fake{}
		_, err := Runtime{Exec: f.exec}.Image(t.Context(), q(t))
		if !errors.Is(err, launch.ErrNoRuntime) || !strings.Contains(err.Error(), "no container runtime: docker: exit status 1: Cannot connect") {
			t.Errorf("Image with an engine that does not answer: %v; want ErrNoRuntime naming docker and its error", err)
		}
	})
	t.Run("Podman", func(t *testing.T) {
		f := &fake{server: podmanServer, gomod: os.DevNull, build: errors.New("exit status 1: " + buildxOCI)}
		_, err := Runtime{Exec: f.exec}.Image(t.Context(), q(t))
		if !errors.Is(err, launch.ErrNoRuntime) || !strings.HasPrefix(err.Error(), "no container runtime: docker buildx: ") || !strings.Contains(err.Error(), buildxOCI) {
			t.Errorf("Image on the socket of Podman: %v; want ErrNoRuntime naming docker buildx and its error", err)
		}
		f = &fake{server: dockerServer, gomod: os.DevNull, build: errors.New("exit status 1: ERROR: failed to build: COPY failed")}
		if _, err := (Runtime{Exec: f.exec}).Image(t.Context(), q(t)); err == nil || errors.Is(err, launch.ErrNoRuntime) || !strings.Contains(err.Error(), "COPY failed") {
			t.Errorf("a failed build on Docker: %v; want its error, and no ErrNoRuntime", err)
		}
	})
	// On the classic image store of Docker the docker driver of buildx exports no OCI
	// layout, and buildx refuses the build before it reads the author's file: buildx
	// cannot build against the socket, which is no failed build (ADR-047 decision 24, its
	// note of 2026-12-07).
	t.Run("the classic image store of Docker", func(t *testing.T) {
		refusal := "exit status 1: ERROR: failed to build: OCI exporter is not supported for the docker driver. " +
			"Switch to a different driver, or turn on the containerd image store, and try again."
		f := &fake{server: dockerServer, gomod: os.DevNull, build: errors.New(refusal)}
		_, err := Runtime{Exec: f.exec}.Image(t.Context(), q(t))
		if !errors.Is(err, launch.ErrNoRuntime) || !strings.HasPrefix(err.Error(), "no container runtime: docker buildx: ") || !strings.Contains(err.Error(), "OCI exporter is not supported") {
			t.Errorf("Image on the classic store of Docker: %v; want ErrNoRuntime naming docker buildx and its error", err)
		}
	})
}

// remoteRuntime skips t unless make remote-runtime runs it.
func remoteRuntime(t testing.TB) {
	t.Helper()
	if testing.Short() {
		t.Skip("needs a container runtime; make remote-runtime runs it")
	}
	if os.Getenv("AIOPS_REMOTE_RUNTIME") == "" {
		t.Skip("AIOPS_REMOTE_RUNTIME is not set; make remote-runtime sets it on the pinned container runtime")
	}
}

// files returns the files of the image of the layout l by path, the content of each,
// from its layers, which the build compresses with gzip.
func files(t testing.TB, l launch.ImageLayout) map[string][]byte {
	t.Helper()
	read := func(d string) []byte {
		b, err := os.ReadFile(filepath.Join(l.Layout, "blobs", "sha256", strings.TrimPrefix(d, "sha256:")))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var m struct {
		MediaType string
		Layers    []struct{ Digest string }
	}
	if err := json.Unmarshal(read(l.Digest), &m); err != nil || m.MediaType != imageManifest {
		t.Fatalf("the manifest %s of %s: %s, %v", l.Digest, l.Layout, m.MediaType, err)
	}
	out := map[string][]byte{}
	for _, layer := range m.Layers {
		z, err := gzip.NewReader(bytes.NewReader(read(layer.Digest)))
		if err != nil {
			t.Fatal(err)
		}
		for r := tar.NewReader(z); ; {
			h, err := r.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.Typeflag == tar.TypeReg {
				out[h.Name], _ = io.ReadAll(r)
			}
		}
	}
	return out
}

// On the pinned runtime, examples/echoer-remote builds one image manifest, for the
// platform of the runtime, holding the static binary at the first word of entrypoint; and
// a plugin directory with an artifact/ directory and another layout builds the same image
// as without them (ADR-047 decision 41).
func TestRemoteRuntimeImage(t *testing.T) {
	var echoer []byte
	t.Run("one image manifest", func(t *testing.T) {
		remoteRuntime(t)
		dir, err := filepath.Abs(filepath.Join("..", "..", "examples", "echoer-remote"))
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "image")
		l, err := Runtime{}.Image(t.Context(), launch.ImageRequest{Dir: dir, Out: out})
		if err != nil || l.Layout != out || !strings.HasPrefix(l.Platform, "linux/") {
			t.Fatalf("Image of %s = %+v, %v", dir, l, err)
		}
		var index struct {
			Manifests []struct{ MediaType, Digest string }
		}
		b, err := os.ReadFile(filepath.Join(out, "index.json"))
		if err == nil {
			err = json.Unmarshal(b, &index)
		}
		if err != nil || len(index.Manifests) != 1 || index.Manifests[0].MediaType != imageManifest || index.Manifests[0].Digest != l.Digest {
			t.Fatalf("index.json of the build names %+v (%v); want the one image manifest %s", index.Manifests, err, l.Digest)
		}
		got := files(t, l)
		if echoer = got["echoer-remote"]; len(got) != 1 || !bytes.HasPrefix(echoer, []byte("\x7fELF")) {
			t.Errorf("the image holds %d files; want the one static binary echoer-remote", len(got))
		}
	})
	t.Run("the same image beside artifact", func(t *testing.T) {
		remoteRuntime(t)
		if echoer == nil {
			t.Fatal("no binary of echoer-remote was built")
		}
		manifest, err := os.ReadFile(filepath.Join("..", "..", "examples", "echoer-remote", "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		// A context copied whole into the image, outside any Go module, so that what
		// the context holds is what the image holds.
		dir := t.TempDir()
		write := func(files map[string]string) {
			for name, data := range files {
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o755)); err != nil {
					t.Fatal(err)
				}
			}
		}
		write(map[string]string{"plugin.yaml": string(manifest), "Containerfile": "FROM scratch\nCOPY . /\n", "echoer-remote": string(echoer)})
		build := func() map[string][]byte {
			l, err := Runtime{}.Image(t.Context(), launch.ImageRequest{Dir: dir, Out: filepath.Join(t.TempDir(), "image")})
			if err != nil {
				t.Fatal(err)
			}
			return files(t, l)
		}
		without := build()
		write(map[string]string{"artifact/oci-layout": "{}", "artifact/index.json": "{}", "cache/sub/oci-layout": "{}", "cache/sub/blob": "x"})
		with := build()
		if len(without) != 3 || len(with) != len(without) {
			t.Fatalf("the image holds %d files without artifact/ and %d with it; want the 3 of the context both times", len(without), len(with))
		}
		for name, b := range without {
			if !bytes.Equal(with[name], b) {
				t.Errorf("%s differs between the two builds", name)
			}
		}
	})
}
