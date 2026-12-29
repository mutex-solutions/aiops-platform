// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAVersionThatIsNone(t *testing.T) {
	for _, v := range []string{"0.1.0", "v0.1", "v0.1.0-alpha.1", "v0.1.0-rc.0", "v00.1.0", "latest", ""} {
		if err := run(t.Context(), []string{"provenance", v, "", ""}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "no version of a release") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

// The statement has each file with its sum, and the commit, and a list that is none is refused.
func TestTheProvenance(t *testing.T) {
	dir, sum, commit := t.TempDir(), fmt.Sprintf("%x", sha256.Sum256([]byte("a"))), strings.Repeat("ab", 20)
	t.Setenv(updateKeyVar, "")
	write(t, filepath.Join(dir, "SHA256SUMS"), sum+"  a.tar.gz\n")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"provenance", "v0.1.0-rc.1", commit, dir}, &out, &out); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Subject []struct {
			Name   string
			Digest map[string]string
		}
		Predicate struct {
			BuildDefinition struct {
				ResolvedDependencies []struct{ Digest map[string]string }
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil || len(st.Subject) != 1 || st.Subject[0].Name != "a.tar.gz" || st.Subject[0].Digest["sha256"] != sum ||
		st.Predicate.BuildDefinition.ResolvedDependencies[0].Digest["gitCommit"] != commit {
		t.Errorf("the statement is %s, %v", out.String(), err)
	}
	t.Setenv(updateKeyVar, "a file")
	var with bytes.Buffer
	if err := run(t.Context(), []string{"provenance", "v0.1.0-rc.1", commit, dir}, &with, &with); err != nil || !strings.Contains(out.String(), `"updateCheckKey": false`) || !strings.Contains(with.String(), `"updateCheckKey": true`) {
		t.Errorf("the statement does not say whether the servers have a key of the update check: %v\n%s\n%s", err, out.String(), with.String())
	}
	for _, text := range []string{"", "a.tar.gz\n", "zz  a.tar.gz\n"} {
		write(t, filepath.Join(dir, "SHA256SUMS"), text)
		if err := run(t.Context(), []string{"provenance", "v0.1.0", commit, dir}, &out, &out); err == nil {
			t.Errorf("the sums %q are taken", text)
		}
	}
}

// The key of the update check is 32 bytes or none, and a file that holds something else is refused without its text.
func TestTheKeyOfTheUpdateCheck(t *testing.T) {
	t.Setenv(updateKeyVar, "")
	if key, err := updateKey(); key != nil || err != nil {
		t.Errorf("with no file: %x, %v", key, err)
	}
	file := filepath.Join(t.TempDir(), "key")
	t.Setenv(updateKeyVar, file)
	if _, err := updateKey(); err == nil {
		t.Error("a file that is not there is taken for no key")
	}
	good := strings.Repeat("0a", 32)
	for text, ok := range map[string]bool{good: true, good + "\n": true, "": false, good[2:]: false, good + "0a": false, "zz" + good[2:]: false} {
		write(t, file, text)
		key, err := updateKey()
		if ok != (err == nil) || ok != bytes.Equal(key, bytes.Repeat([]byte{10}, 32)) || err != nil && text != "" && strings.Contains(err.Error(), text) {
			t.Errorf("%q: %x, %v", text, key, err)
		}
	}
}

// layout writes one image for each tag, "" for an untagged image and "referrer" for a referrer of the first image.
func layout(t *testing.T, tags ...string) string {
	t.Helper()
	dir := t.TempDir()
	put := func(b string) (string, int) {
		d := fmt.Sprintf("%x", sha256.Sum256([]byte(b)))
		write(t, filepath.Join(dir, "blobs", "sha256", d), b)
		return "sha256:" + d, len(b)
	}
	var all []string
	for i, tag := range tags {
		config, n := put(fmt.Sprintf(`{"i": %d}`, i))
		subject := ""
		if tag == "referrer" {
			tag = ""
			subject = `, "subject": ` + all[0]
		}
		d, size := put(fmt.Sprintf(`{"schemaVersion": 2, "mediaType": %q, "config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": %q, "size": %d}, "layers": []%s}`, ocitest.ManifestType, config, n, subject))
		all = append(all, fmt.Sprintf(`{"mediaType": %q, "digest": %q, "size": %d, "annotations": {"org.opencontainers.image.ref.name": %q}}`, ocitest.ManifestType, d, size, tag))
	}
	write(t, filepath.Join(dir, "oci-layout"), `{"imageLayoutVersion": "1.0.0"}`)
	write(t, filepath.Join(dir, "index.json"), `{"schemaVersion": 2, "manifests": [`+strings.Join(all, ", ")+`]}`)
	return dir
}

// A copy keeps every digest, tags the server image alone, and changes no version that is there.
func TestTheCopyToARegistry(t *testing.T) {
	t.Setenv("REGISTRY_PLAIN_HTTP", "1")
	reg := ocitest.New(t, ocitest.Options{})
	one, other := layout(t, "latest", "aiopsctl", ""), layout(t, "aiopsctl", "latest")
	push := func(from, name string) error {
		return run(t.Context(), []string{"push", "v0.1.0", from, reg.Host + "/" + name}, &bytes.Buffer{}, &bytes.Buffer{})
	}
	if err := push(one, "x/aiops"); err != nil {
		t.Fatal(err)
	}
	if err := push(one, "x/aiops"); err != nil {
		t.Errorf("the same copy again: %v", err)
	}
	if err := push(one+":aiopsctl", "x/aiopsctl"); err != nil {
		t.Error(err)
	}
	if err := push(other, "x/aiops"); err == nil || !strings.Contains(err.Error(), "a published version does not change") {
		t.Errorf("another image under a version that is there: %v", err)
	}
	if err := push(one+":none", "x/none"); err == nil {
		t.Error("an image that is not there is copied")
	}
	var index struct{ Manifests []struct{ Digest string } }
	b, err := os.ReadFile(filepath.Join(one, "index.json"))
	if err != nil || json.Unmarshal(b, &index) != nil {
		t.Fatal(err)
	}
	for i, m := range index.Manifests {
		if _, ok := reg.Fetch("x/aiops", m.Digest); !ok {
			t.Errorf("the manifest %d is not there", i)
		}
		if _, ok := reg.Fetch("x/aiopsctl", m.Digest); ok != (i == 1) {
			t.Errorf("the repository of aiopsctl has the manifest %d: %t", i, ok)
		}
	}
}

func TestTheCopyKeepsBothReferrersWithoutTheAPI(t *testing.T) {
	t.Setenv("REGISTRY_PLAIN_HTTP", "1")
	reg := ocitest.New(t, ocitest.Options{NoReferrers: true})
	if err := push(t.Context(), "v0.1.0", layout(t, "latest", "referrer", "referrer"), reg.Host+"/x/aiops", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	image, ok := reg.Fetch("x/aiops", "0.1.0")
	if !ok || len(reg.Referrers("x/aiops", ocitest.Digest(image))) != 2 {
		t.Error("the version has no image with both referrers")
	}
}

// Without the exact words of the owner publish.sh does nothing, whatever else it is given.
func TestNothingIsPublishedWithoutTheWords(t *testing.T) {
	for _, words := range []string{"", "yes", "publish v0.1.0", "publish v0.1.1 to registry.example.com/x", "Publish v0.1.0 to registry.example.com/x"} {
		cmd := exec.Command("bash", "../../scripts/release/publish.sh", "v0.1.0", "registry.example.com/x", t.TempDir(), words)
		cmd.Env = append(os.Environ(), "COSIGN=/nonexistent")
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "not confirmed") {
			t.Errorf("%q: %v, %s", words, err, out)
		}
	}
}

// The archive deploy-<version>.tar.gz holds each file of the repository that one of its own names: a site
// that is set up from it alone gets the scripts that its page runs, the rules, the dashboards and the files
// that its containers mount.
func TestTheDeployArchiveIsWhole(t *testing.T) {
	script, err := os.ReadFile("../../scripts/release/prepare.sh")
	if err != nil {
		t.Fatal(err)
	}
	packed := regexp.MustCompile(`(?m)^pack "deploy-\$bare\.tar\.gz" \. (.+)$`).FindSubmatch(script)
	if packed == nil {
		t.Fatal("prepare.sh packs no archive deploy")
	}
	dir := t.TempDir()
	if out, err := exec.Command("bash", "-c", "set -o pipefail; tar -C ../.. -cf - "+string(packed[1])+" | tar -C \"$1\" -xf -", "bash", dir).CombinedOutput(); err != nil {
		t.Fatalf("the files of the archive: %v\n%s", err, out)
	}
	scripts, names := map[string]bool{}, 0
	each := func(do func(file, text string)) {
		if err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.Contains(file, "THIRD_PARTY_LICENSES") {
				return err
			}
			b, err := os.ReadFile(file)
			do(file, string(b))
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	each(func(file, _ string) { scripts[filepath.Base(file)] = true })
	const before, path = "(?m)(?:^|[\\s\"'`=:(|])", `([\w./*-]*[\w*])`
	beside := regexp.MustCompile(before + `((?:\$here"?|\.\.?)/)` + path)
	below := regexp.MustCompile(before + `((?:agent|deploy|dist)/[\w./*-]*[\w*])`)
	alone := regexp.MustCompile(before + `([\w-]+\.sh|values-[\w-]+\.yaml)\b`)
	each(func(file, text string) {
		own, _ := filepath.Rel(dir, file)
		holds := func(name, at string) {
			names++
			if found, err := filepath.Glob(at); err != nil || len(found) == 0 {
				t.Errorf("%s names %s, which is not in the archive", own, name)
			}
		}
		for _, m := range beside.FindAllStringSubmatch(text, -1) {
			if strings.HasPrefix(m[2], "test/") { // the package of a test, in a comment
				continue
			}
			holds(m[1]+m[2], filepath.Join(filepath.Dir(file), strings.TrimPrefix(strings.Replace(m[1], `"`, "", 1), "$here"), m[2]))
		}
		for _, m := range below.FindAllStringSubmatch(text, -1) {
			holds(m[1], filepath.Join(dir, m[1]))
		}
		for _, m := range alone.FindAllStringSubmatch(text, -1) {
			if names++; !scripts[m[1]] {
				t.Errorf("%s names %s, which is not in the archive", own, m[1])
			}
		}
	})
	if names < 50 {
		t.Errorf("the files name %d others: no test of what they need", names)
	}
}
