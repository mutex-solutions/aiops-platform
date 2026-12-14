// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"bytes"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// All inputs are generated inside this exit. The release signer supplies
// a predicate only. Keep the checks in memory and report no matched bytes.
type outputGuard struct {
	release  func([]byte) bool
	files    map[string]bool
	bodies   [][]byte
	commands int
	window   []byte // reused by the sequential walk, including small tar entries
}

func newOutputGuard(root string) *outputGuard {
	home := filepath.Join(root, "clean", "site", "home")
	files := map[string]bool{
		filepath.Join(root, "author", "work", "author.key"): false,
		filepath.Join(home, "remote", "kernel", "key.pem"):  false,
	}
	for _, id := range []string{"acme/echo", "acme/stamper-remote", majorID} {
		files[filepath.Join(home, "remote", "instances", id, "key.pem")] = false
	}
	return &outputGuard{files: files}
}

func TestExitChecksTheBodyOfEveryGeneratedKey(t *testing.T) {
	root := t.TempDir()
	g := newOutputGuard(root)
	var bodies [][]byte
	remote := filepath.Join("clean", "site", "home", "remote")
	for _, rel := range []string{"author/work/author.key", filepath.Join(remote, "kernel/key.pem"),
		filepath.Join(remote, "instances/acme/echo/key.pem"), filepath.Join(remote, "instances/acme/stamper-remote/key.pem"),
		filepath.Join(remote, "instances/acme/echo-major7/key.pem")} {
		// Distinct inert markers, not cryptographic keys.
		b := bytes.Repeat([]byte(rel), 5)
		exitenv.Write(t, filepath.Join(root, rel), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})))
		g.command(t, []byte("ordinary command output"))
		bodies = append(bodies, []byte(base64.StdEncoding.EncodeToString(b)))
		for _, body := range bodies {
			wrapped := bytes.Join([][]byte{body[:64], body[64:]}, []byte("\r\n"))
			if g.check(body, false) == nil || g.check(wrapped, false) == nil {
				t.Error("accepted a generated key body after a command completed")
			}
		}
	}
	if g.check(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("fixture")}), false) != nil {
		t.Error("public material was refused")
	}
}

// Discover each new key before logging the very command that generated
// it, including an install. With and Offline share this callback.
func (g *outputGuard) command(t *testing.T, data []byte) {
	t.Helper()
	for file, known := range g.files {
		if known {
			continue
		}
		b, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		block, rest := pem.Decode(b)
		if err != nil || block == nil || !strings.HasSuffix(block.Type, "PRIVATE KEY") || len(rest) != 0 || len(block.Bytes) < 64 {
			t.Fatal("could not register an exit key")
		}
		body := []byte(base64.StdEncoding.EncodeToString(block.Bytes))
		if slices.ContainsFunc(g.bodies, func(p []byte) bool { return bytes.Equal(p, body) }) {
			t.Fatal("two identities in the exit used the same key")
		}
		g.bodies = append(g.bodies, body, block.Bytes)
		g.files[file] = true
	}
	if err := g.check(data, false); err != nil {
		t.Fatal("private key in command output; output withheld")
	}
	if len(data) > 0 {
		g.commands++
	}
}

func (g *outputGuard) check(data []byte, allowHeader bool) error {
	if !allowHeader && exitenv.PrivateHeader(data) {
		return errors.New("private key header in exit output")
	}
	contains := func(b []byte) bool {
		return g.release != nil && g.release(b) || slices.ContainsFunc(g.bodies, func(p []byte) bool { return bytes.Contains(b, p) })
	}
	if contains(data) {
		return errors.New("private key body in exit output")
	}
	// PEM bodies also occur wrapped at 64 columns, with real newlines
	// or with the escapes of a JSON string, including inside a binary.
	if bytes.ContainsAny(data, "\r\n\\") {
		flat := make([]byte, 0, len(data))
		for i := 0; i < len(data); i++ {
			switch data[i] {
			case '\r', '\n', ' ', '\t':
				continue
			case '\\':
				if i+1 < len(data) && (data[i+1] == 'n' || data[i+1] == 'r') {
					i++
					continue
				}
			}
			flat = append(flat, data[i])
		}
		if contains(flat) {
			return errors.New("wrapped private key body in exit output")
		}
	}
	return nil
}

// Use overlapping windows: a private key split across reads must not
// escape inspection. The exit's largest PEM encoding is well under 4 KiB.
func (g *outputGuard) reader(r io.Reader) error {
	const overlap = 4096
	if g.window == nil {
		g.window = make([]byte, 128<<10)
	}
	b := g.window
	kept := 0
	for {
		n, err := r.Read(b[kept:])
		if e := g.check(b[:kept+n], false); e != nil {
			return e
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
		end := kept + n
		kept = copy(b, b[max(0, end-overlap):end])
	}
}

func (g *outputGuard) outputs(t *testing.T, x *exitenv.Exit, clean *exitenv.Machine, home string, server process, arts []artifact) {
	t.Helper()
	if g.release == nil || len(g.bodies) != 10 || g.commands == 0 || len(arts) != 4 {
		t.Fatal("expected the release, author, kernel and all three instance keys and command output")
	}
	m := clean.With()
	m.T = t
	checkFile := func(file string) {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := g.reader(f); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	for _, file := range []string{"author/g1-check.json", "python/p1-check.json", "python/p2-check.json", "author/p2-author-check.json", "release.yaml"} {
		checkFile(filepath.Join(x.Root, file))
	}
	checkFile(filepath.Join(home, "profiles", "dev", "plugins.lock"))
	for _, root := range []string{home, filepath.Join(x.Root, "copies")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == filepath.Join(home, "remote", "instances") {
				return filepath.SkipDir
			}
			if d.Type().IsRegular() && !g.files[path] {
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				defer f.Close()
				return g.blob(f, false, nil)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range arts {
		g.layout(t, a.signed, nil)
		if a.unsigned != "" {
			g.layout(t, a.unsigned, nil)
		}
	}
	for _, dir := range []string{"smoke/echoers", "smoke/stampers", "author/major-image", "python-base"} {
		g.layout(t, filepath.Join(x.Root, dir), nil)
	}
	g.layout(t, filepath.Join(x.Root, "release", "image"), goExamples(t, x.Proxy))
	for _, id := range []string{server.ID, checkUnit(t, home, arts[0]), checkUnit(t, home, arts[1]), checkUnit(t, home, arts[3])} {
		m.Must("", "docker", "logs", id)
	}
	x.CheckLogs(t)
	t.Logf("checked six test keys against eleven layouts, site files, logs and %d nonempty output streams", g.commands)
}
