// SPDX-License-Identifier: Apache-2.0

// Package release is the test release, the one of dist.yaml beside this file (ADR-060 decision
// 38), for the tests that need a release and not its build. Build builds it, which runs the
// suites of every plugin of its table twice. In CI the job test-release does so once for a
// commit, and the other jobs take its file by Given (ADR-064, the note of 2026-12-25). It is
// test code: no shipped distribution links it.
package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// Version is the version of the test release, and of the modules that it is built of: a
// pre-release that no tag carries and that the SDK of either language can have (G5-D6).
const Version = "v0.0.0-rc.1"

// FileVar names the file that make test-release wrote, and DigestVar its SHA-256 in hex as the
// job that built it gave it, apart from the file. With neither a test builds the release.
const (
	FileVar   = "AIOPS_TEST_RELEASE"
	DigestVar = "AIOPS_TEST_RELEASE_SHA256"
)

// Request is one build. Source is a module source that holds the modules of Repo at Version and
// all that they need, and Out the directory that Build writes.
type Request struct {
	Repo, Source, Cache, Out string
	DSN, S3                  string                  // the stores of the suites
	Output                   func([]byte)            // reads what each phase printed before a failure reports it; may be nil
	OnSigned                 func(func([]byte) bool) // gets the check for the release key before the second phase; may be nil
}

// Build builds the test release in its two phases, with a throwaway release key that signs the
// manifest and the server image. No file of Out holds that key.
func Build(t testing.TB, r Request) {
	t.Helper()
	input, err := os.ReadFile(filepath.Join(r.Repo, "test", "release", "dist.yaml"))
	def, derr := os.ReadFile(filepath.Join(r.Repo, "dist", "builder", "image.yaml"))
	if err := errors.Join(err, derr); err != nil {
		t.Fatal(err)
	}
	var progress bytes.Buffer
	dsn, s3 := r.DSN, r.S3
	q := builder.Request{Input: input, Root: Version, ModCache: r.Source, Cache: r.Cache, DSN: dsn, S3: s3, Out: filepath.Join(t.TempDir(), "first"), Progress: &progress}
	phase := func(name string) builder.Result {
		t.Helper()
		progress.Reset()
		res, err := builder.Build(context.Background(), q)
		if r.Output != nil {
			r.Output(progress.Bytes())
		}
		if err != nil {
			t.Fatalf("the test release, its %s phase: %v\n%s", name, err, progress.String())
		}
		return res
	}
	first := phase("first")
	bundle, pub := trusted.Sign(t, first.Manifest)
	holds := trusted.ReleaseKeyCheck(t)
	if r.OnSigned != nil {
		r.OnSigned(holds)
	}
	q.Out, q.Signed = r.Out, &builder.Signed{Manifest: first.Manifest, Bundle: bundle, Key: pub, Definition: def}
	phase("second")
	trusted.SignImage(t, filepath.Join(r.Out, "image"))
	if err := without(r.Out, holds); err != nil {
		t.Fatal(err)
	}
}

// without refuses a file below dir that holds the key of the check holds, in one line or in
// several, as PEM has it, also where the ends of the lines are the escapes of a string.
func without(dir string, holds func([]byte) bool) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		found := holds(b)
		b = bytes.ReplaceAll(bytes.ReplaceAll(b, []byte(`\n`), nil), []byte(`\r`), nil)
		b = bytes.Join(bytes.FieldsFunc(b, func(r rune) bool { return r < unicode.MaxASCII && unicode.IsSpace(r) }), nil)
		if found || holds(b) {
			return fmt.Errorf("%s holds the private key of the release", d.Name())
		}
		return nil
	})
}

// Given writes the release that FileVar names into dir, and reports whether one is named. It
// fails the test unless the file is the one that DigestVar gives, the release passes dist use as
// on a site, and it is built of the modules that source holds at Version, those of this checkout.
func Given(t testing.TB, source, dir string) bool {
	t.Helper()
	file := os.Getenv(FileVar)
	if file == "" {
		return false
	}
	if err := take(file, os.Getenv(DigestVar), source, dir); err != nil {
		t.Fatalf("the test release that %s names: %v", FileVar, err)
	}
	return true
}

func take(file, digest, source, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", sum.Sum(nil)); got != digest {
		return fmt.Errorf("its SHA-256 is %s, and %s gives %q", got, DigestVar, digest)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if out, err := exec.Command("tar", "-C", dir, "-xf", file).CombinedOutput(); err != nil {
		return fmt.Errorf("tar: %v\n%s", err, out)
	}

	// With no trust.yaml the aiopsctl trusts the release key that it carries (ADR-020 decision 13).
	home, err := os.MkdirTemp("", "test-release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	use := exec.Command(filepath.Join(dir, "aiopsctl", "aiopsctl"), "dist", "use", filepath.Join(dir, "image"))
	use.Env = append(os.Environ(), "AIOPS_HOME="+home)
	if out, err := use.CombinedOutput(); err != nil {
		return fmt.Errorf("dist use: %v\n%s", err, out)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "distribution.yaml"))
	used, uerr := boot.ReadCurrent(os.DirFS(home))
	if err := errors.Join(err, uerr); err != nil {
		return err
	}
	if got := fmt.Sprintf("sha256:%x", sha256.Sum256(manifest)); got != used {
		return fmt.Errorf("its distribution.yaml is %s, and dist use verified %s", got, used)
	}
	d, err := boot.ReadDistribution("the manifest of the test release", manifest)
	if err != nil {
		return err
	}
	return madeOf(d, source)
}

// madeOf holds the release d to the module source source: the sum of the zip of each of its six
// modules, which covers every file of the checkout but the hidden ones, so another commit fails.
func madeOf(d boot.Distribution, source string) error {
	var errs []error
	own := 0
	for _, p := range d.Pins {
		if p.Path != dist.ModulePath && !strings.HasPrefix(p.Path, dist.ModulePath+"/") {
			continue
		}
		own++
		if sum, err := modsrc.Sum(source, p.Path, p.Version); err != nil || sum != p.Sum {
			errs = append(errs, fmt.Errorf("it is not of this commit: it was built of %s %s %s, and the checkout gives %q (%v)", p.Path, p.Version, p.Sum, sum, err))
		}
	}
	if own != 6 {
		errs = append(errs, fmt.Errorf("its manifest pins %d of the six modules of the repository", own))
	}
	return errors.Join(errs...)
}
