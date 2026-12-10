// SPDX-License-Identifier: Apache-2.0

// Package container is the part of the toolbox of aiopsctl that runs the container
// runtime (ADR-061 decision 47; ADR-047 decision 38): the programs docker, docker buildx
// and docker compose against the socket of the invocation, and where that socket is
// Podman's, podman too (G3-D10). Each program is run through one exec seam and none is
// linked. It is on the toolbox list of internal/vet, so no server binary links it and no
// server process builds an image, starts or stops a unit or changes a network.
package container

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/boot"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// Cmd is one run of a program: Name with Args, in Dir, the working directory where "",
// with Env added to the environment of aiopsctl.
type Cmd struct {
	Dir, Name string
	Args, Env []string
}

// Exec runs c and returns its standard output; an error holds its standard error.
type Exec func(ctx context.Context, c Cmd) ([]byte, error)

// Runtime is the container runtime at hand, reached through Exec, os/exec where nil.
// UID and Addrs are what Unit reads of the host beside the runtime, the seams of a test:
// the uid of a process as the host sees it, from /proc where nil, and the addresses of
// the interfaces of the host, from the system where nil.
type Runtime struct {
	Exec  Exec
	UID   func(pid int) (int, error)
	Addrs func() ([]netip.Addr, error)
}

// run runs c through the seam. No variable COMPOSE_* of the environment of aiopsctl
// reaches the program: Compose ranks COMPOSE_PROJECT_NAME above the top-level name of
// the fragment, and COMPOSE_FILE and COMPOSE_PROFILES above what the command line and
// the file give, so the project of a unit is the unit name whatever the shell of the
// operator sets (G3-D19; ADR-047 decision 31).
func (r Runtime) run(ctx context.Context, c Cmd) ([]byte, error) {
	if r.Exec != nil {
		return r.Exec(ctx, c)
	}
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "COMPOSE_") })
	cmd.Dir, cmd.Env = c.Dir, append(env, c.Env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if msg := bytes.TrimSpace(stderr.Bytes()); err != nil && len(msg) > 0 {
		err = fmt.Errorf("%w: %s", err, msg)
	}
	return out, err
}

// csvField writes s as one field of a record of encoding/csv, the form in which docker
// reads the value of --output and of --mount.
func csvField(s string) string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{s})
	w.Flush()
	return strings.TrimSuffix(b.String(), "\n")
}

// server is what the engine reports of itself: its platform and its components, among
// them "Podman Engine" on the socket of Podman (G3-D10).
type server struct {
	Os, Arch   string
	Components []struct{ Name string }
}

func (s server) podman() bool {
	return slices.ContainsFunc(s.Components, func(c struct{ Name string }) bool { return c.Name == "Podman Engine" })
}

// server reads the engine at the socket of the invocation; with none that answers it is
// ErrNoRuntime, whose text names docker and its error.
func (r Runtime) server(ctx context.Context) (server, error) {
	var s server
	out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"version", "--format", "{{json .Server}}"}})
	if err == nil {
		err = json.Unmarshal(out, &s)
	}
	if err == nil && (s.Os == "" || s.Arch == "") {
		err = fmt.Errorf("the engine reports no platform: %s", bytes.TrimSpace(out))
	}
	if err != nil {
		return s, fmt.Errorf("%w: docker: %v", launch.ErrNoRuntime, err)
	}
	return s, nil
}

const imageManifest = "application/vnd.oci.image.manifest.v1+json"

// Image builds the plugin image of the plugin directory q.Dir into the OCI image layout
// q.Out (ADR-047 decision 24, its note of 2026-12-07), for the platform of the engine.
// The build context is a temporary directory: the plugin directory without artifact/ and
// without any directory that holds an oci-layout file, and, where the first word of
// entrypoint is ./<name> of a plugin directory inside a Go module, the static binary of
// ./cmd/<name> at that word, compiled from the plugin directory (G3-D16, G3-D36). The
// build is docker buildx build of Containerfile with no attestation and an OCI export,
// and its layout names exactly one image manifest. With no engine, or no buildx, the
// answer is ErrNoRuntime; on the socket of Podman, where buildx does not build, a failed
// build is ErrNoRuntime naming docker buildx and its error (G3-D40), and so is the
// refusal of the docker driver of buildx to export an OCI layout, as on the classic
// image store of Docker, which comes before any step of the author's file.
func (r Runtime) Image(ctx context.Context, q launch.ImageRequest) (launch.ImageLayout, error) {
	raw, err := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	var m boot.Manifest
	if err == nil {
		m, err = boot.ReadManifest("plugin.yaml", raw, boot.ManifestLenient)
	}
	if err != nil {
		return launch.ImageLayout{}, err
	}
	s, err := r.server(ctx)
	if err != nil {
		return launch.ImageLayout{}, err
	}
	if _, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"buildx", "version"}}); err != nil {
		return launch.ImageLayout{}, fmt.Errorf("%w: docker buildx: %v", launch.ErrNoRuntime, err)
	}
	dir, err := os.MkdirTemp("", "aiopsctl-image-")
	if err != nil {
		return launch.ImageLayout{}, err
	}
	defer os.RemoveAll(dir)
	if err := buildContext(q.Dir, dir); err != nil {
		return launch.ImageLayout{}, fmt.Errorf("the build context of %s: %w", q.Dir, err)
	}
	if err := r.compile(ctx, q.Dir, dir, m.Entrypoint, s.Arch); err != nil {
		return launch.ImageLayout{}, err
	}
	platform := s.Os + "/" + s.Arch
	_, err = r.run(ctx, Cmd{Name: "docker", Args: []string{"buildx", "build", "--platform", platform, "--provenance=false",
		"-f", filepath.Join(dir, "Containerfile"), "--output", "type=oci,tar=false," + csvField("dest="+q.Out), dir}})
	switch {
	case err != nil && (s.podman() || strings.Contains(err.Error(), "OCI exporter is not supported")):
		return launch.ImageLayout{}, fmt.Errorf("%w: docker buildx: %v", launch.ErrNoRuntime, err)
	case err != nil:
		return launch.ImageLayout{}, fmt.Errorf("docker buildx build of %s: %w", q.Dir, err)
	}
	d, err := oneManifest(q.Out)
	return launch.ImageLayout{Layout: q.Out, Digest: d, Platform: platform}, err
}

// buildContext copies the plugin directory src into dst, without artifact/ and without
// any directory under it that holds an oci-layout file, so that a second pack builds from
// the bytes of the first (ADR-047 decision 24). A symbolic link is copied as a link, and
// what is neither a file, a directory nor a link does not enter.
func buildContext(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == src {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if _, lerr := os.Lstat(filepath.Join(p, "oci-layout")); rel == "artifact" || lerr == nil {
				return filepath.SkipDir
			}
			return os.Mkdir(target, 0o755)
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err == nil {
				err = os.Symlink(l, target)
			}
			return err
		case !d.Type().IsRegular():
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// compile writes the static binary of ./cmd/<name> at <name> in the context ctxDir, where
// the first word of entrypoint is ./<name> and the plugin directory dir holds cmd/<name>/
// inside a Go module, which go env GOMOD run there finds (G3-D36); for any other plugin
// it compiles nothing, and the build file builds what it names. GOFLAGS of the
// environment of aiopsctl and of the go env file does not reach the compile, so that a
// flag such as -race, which needs cgo, neither fails the static build nor changes its
// bytes: go reads the file where the variable is empty, so the variable holds -trimpath,
// which the command line gives too, and the other settings of the file stay.
func (r Runtime) compile(ctx context.Context, dir, ctxDir, entrypoint, arch string) error {
	first, _, _ := strings.Cut(entrypoint, " ")
	name, ok := strings.CutPrefix(first, "./")
	if st, err := os.Stat(filepath.Join(dir, "cmd", name)); !ok || name == "" || strings.Contains(name, "/") || err != nil || !st.IsDir() {
		return nil
	}
	out, err := r.run(ctx, Cmd{Dir: dir, Name: "go", Args: []string{"env", "GOMOD"}})
	if err != nil {
		return fmt.Errorf("go env GOMOD in %s: %w", dir, err)
	}
	if mod := strings.TrimSpace(string(out)); mod == "" || mod == os.DevNull {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(ctxDir, name)); err == nil {
		return fmt.Errorf("the plugin directory %s holds %s, where the binary of ./cmd/%s goes in the build context (ADR-048 decision 28): rename the plugin or that path", dir, name, name)
	}
	_, err = r.run(ctx, Cmd{Dir: dir, Name: "go", Args: []string{"build", "-trimpath", "-tags=grpcnotrace", "-o", filepath.Join(ctxDir, name), "./cmd/" + name},
		Env: []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + arch, "GOFLAGS=-trimpath"}})
	if err != nil {
		return fmt.Errorf("go build of ./cmd/%s in %s: %w", name, dir, err)
	}
	return nil
}

// oneManifest returns the digest of the one image manifest that index.json of the layout
// dir names, and refuses an index, a manifest of another type, more than one, and a blob
// that does not hash to its digest or is no image manifest (ADR-047 decision 24).
func oneManifest(dir string) (string, error) {
	var index struct {
		Manifests []struct{ MediaType, Digest string }
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err == nil {
		err = json.Unmarshal(b, &index)
	}
	if err != nil {
		return "", fmt.Errorf("the layout that the build exported: %w", err)
	}
	var types []string
	for _, m := range index.Manifests {
		types = append(types, m.MediaType)
	}
	if len(types) != 1 || types[0] != imageManifest {
		return "", fmt.Errorf("the build exported the manifests %q, and a plugin image is exactly one %s, with no index (ADR-047 decision 24)", types, imageManifest)
	}
	d := index.Manifests[0].Digest
	hexd, _ := strings.CutPrefix(d, "sha256:")
	var m struct{ MediaType string }
	blob, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", filepath.Base(hexd)))
	sum := sha256.Sum256(blob)
	if err == nil {
		err = json.Unmarshal(blob, &m)
	}
	if err != nil || hex.EncodeToString(sum[:]) != hexd || m.MediaType != imageManifest {
		return "", fmt.Errorf("the manifest %s that the build exported is not an image manifest that hashes to its digest: %v", d, err)
	}
	return d, nil
}
