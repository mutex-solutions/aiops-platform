// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Packages builds the wheel for this exit's release, not the development
// wheel that python-env installed, and adds the eight checked wheels from
// its cache. Only this new directory is served to the authors (G5-D6 and G5-D7).
func (x *Exit) Packages(t *testing.T, python, pyDir, version string) string {
	t.Helper()
	dir := t.TempDir()
	pins := Read(t, filepath.Join(x.Repo, "python", "constraints.txt"))
	sum := sha256.Sum256([]byte(pins))
	cache := filepath.Join(pyDir, fmt.Sprintf("wheelhouse-%x", sum[:8])) // 16 hex digits, as in the Makefile
	if err := copyWheels(cache, dir, pins); err != nil {
		t.Fatal(err)
	}
	want, err := sdkWheel(version)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), python, "-I", "-B", "-c",
		`import sys; sys.path.insert(0, "python/_build"); import backend; print(backend.build_wheel(sys.argv[1]))`, dir)
	cmd.Dir = x.Repo
	cmd.Env = append(os.Environ(), "AIOPS_RELEASE="+version)
	out, err := cmd.CombinedOutput()
	checkOutput(t, x.CheckOutput, out)
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("the SDK wheel of %s: %v\n%s", version, err, out)
	}
	return dir
}

// sdkRelease is the form of the SDK release that the build backend of
// python/_build/backend.py accepts (ADR-041 decision 34), and sdkSuffix is what
// each pre-release becomes in the wheel name.
var sdkRelease = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-(alpha|beta|rc)\.([0-9]+))?$`)

var sdkSuffix = map[string]string{"alpha": "a", "beta": "b", "rc": "rc"}

// sdkWheel returns the file name of the SDK wheel that the release version names,
// by the mapping of the build backend: the leading v is dropped, and -alpha.N,
// -beta.N and -rc.N become aN, bN and rcN, so v0.0.0-rc.1 gives
// aiops_sdk-0.0.0rc1-py3-none-any.whl. Any other form is refused.
func sdkWheel(version string) (string, error) {
	m := sdkRelease.FindStringSubmatch(version)
	if m == nil {
		return "", fmt.Errorf("%q is no release of the SDK: the form is vX.Y.Z, vX.Y.Z-alpha.N, vX.Y.Z-beta.N or vX.Y.Z-rc.N", version)
	}
	v := m[1] + "." + m[2] + "." + m[3]
	if m[4] != "" {
		v += sdkSuffix[m[4]] + m[5]
	}
	return "aiops_sdk-" + v + "-py3-none-any.whl", nil
}

// copyWheels accepts the repository's one-file-per-pin format only. Hash
// the bytes actually copied; ignore unrelated files in the shared cache.
func copyWheels(cache, dir, pins string) error {
	entries, err := os.ReadDir(cache)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for line := range strings.Lines(strings.ReplaceAll(pins, "\\\n", " ")) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		name, version, ok := strings.Cut(f[0], "==")
		if len(f) != 2 || !ok || name == "" || version == "" || seen[name] {
			return fmt.Errorf("constraints.txt: expected one version and one hash per package, got %q", line)
		}
		prefix := strings.ReplaceAll(name, "-", "_") + "-" + version + "-"
		var wheel string
		for _, e := range entries {
			if e.Type().IsRegular() && strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".whl") {
				if wheel != "" {
					return fmt.Errorf("two wheels for %s: %s and %s", f[0], wheel, e.Name())
				}
				wheel = e.Name()
			}
		}
		if wheel == "" {
			return fmt.Errorf("no wheel for %s", f[0])
		}
		b, err := os.ReadFile(filepath.Join(cache, wheel))
		if err != nil {
			return err
		}
		if got := fmt.Sprintf("--hash=sha256:%x", sha256.Sum256(b)); got != f[1] {
			return fmt.Errorf("%s: got %s, want %s", wheel, got, f[1])
		}
		if err := os.WriteFile(filepath.Join(dir, wheel), b, 0o644); err != nil {
			return err
		}
		seen[name] = true
	}
	if len(seen) != 8 {
		return fmt.Errorf("constraints.txt has %d pins, want eight", len(seen))
	}
	return nil
}
