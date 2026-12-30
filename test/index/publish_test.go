// SPDX-License-Identifier: Apache-2.0

package index

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

const (
	publicationKey = "AIOPS_INDEX_TEST_RELEASE_PUBLIC_KEY"
	indexFile      = "index.json"
	indexSignature = indexFile + ".sigstore.json"
	indexBranch    = "refs/heads/plugin-index"
	contribID      = "contrib/connector-x"
	newestArchive  = "aiopsctl-0.10.0-linux-amd64.tar.gz"
)

func publicationRelease(path string) *boot.Release {
	if path == "" {
		return nil
	}
	pub, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	blk, _ := pem.Decode(pub)
	if blk == nil || blk.Type != "PUBLIC KEY" {
		panic("expected a release public key")
	}
	sum := sha256.Sum256(blk.Bytes)
	return &boot.Release{Key: pub, KeyID: base64.StdEncoding.EncodeToString(sum[:])}
}

type publication struct {
	*market
	flow        workflow
	signed      int
	gitPath     string
	remote, bin string
}

// The tests of this file are not parallel: they start many programs, and a program that another test has just written
// cannot start while a fork still holds its file open.
func newPublication(t *testing.T) *publication {
	t.Helper()
	p := &publication{market: newMarket(t), gitPath: realGit(t)}
	p.remote, p.bin = p.path("published.git"), p.path("bin")
	if err := yaml.Unmarshal(readFile(t, "../../.github/workflows/plugin-index.yml"), &p.flow); err != nil {
		t.Fatal(err)
	}
	p.do(0, "key", "generate", "release")
	pub := p.read("release.pub")
	p.release = publicationRelease(p.path("release.pub"))
	p.write(map[string]string{
		"go.mod": "module github.com/mutex-solutions/aiops-platform\n",
		"platform/scripts/release/plugin_index.py": string(readFile(t, "../../scripts/release/plugin_index.py")),
		"platform/docs/release.pub":                pub,
		"bin/gh": `#!/bin/sh
set -eu
case "$1 $2" in
  'release list') printf '%s\n' '[{"tagName":"v0.9.9"},{"tagName":"v0.10.0-rc.1"},{"tagName":"v0.10.0"}]' ;;
  'release download')
    tag=$3
    shift 3
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --repo) [ "$2" = mutex-solutions/aiops-platform ] ;;
        --dir) dest=$2 ;;
        --pattern) cp "$RELEASES/$tag/$2" "$dest/$2" ;;
        *) exit 1 ;;
      esac
      shift 2
    done ;;
  *) exit 1 ;;
esac
`,
	})
	if err := os.Chmod(p.path("bin/gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.gitPath, p.path("bin/git")); err != nil {
		t.Fatal(err)
	}
	p.git("init", "--quiet", "--bare", p.remote)
	same, _ := p.manifests()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shim := fmt.Sprintf("#!/bin/sh\nexport %s=1 %s=%s\nexec %s \"$@\"\n", asCtl, publicationKey, shellQuote(p.path("release.pub")), shellQuote(exe))
	var archive bytes.Buffer
	z := gzip.NewWriter(&archive)
	w := tar.NewWriter(z)
	if err := w.WriteHeader(&tar.Header{Name: "aiopsctl/aiopsctl", Mode: 0o755, Size: int64(len(shim))}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(shim)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"0.10.0", "0.9.9"} {
		dir := "assets/v" + v + "/"
		manifest := "aiops-dist-" + v + ".yaml"
		files := map[string]string{dir + manifest: p.read(same)}
		sums := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(files[dir+manifest])), manifest)
		if v == "0.10.0" {
			files[dir+newestArchive] = archive.String()
			sums += fmt.Sprintf("%x  %s\n", sha256.Sum256(archive.Bytes()), newestArchive)
		}
		files[dir+"SHA256SUMS"], files[dir+"SHA256SUMS.sigstore.json"] = sums, p.signSums(sums)
		p.write(files)
	}
	return p
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// signSums is the bundle of a signature of sums by the release key. dist sign makes one over whatever stands in the place of
// a manifest, so the test reads no private key.
func (p *publication) signSums(sums string) string {
	p.t.Helper()
	p.signed++
	name := fmt.Sprintf("sums-%d", p.signed)
	img := p.reg.Artifact(name, "1", "application/vnd.example.image.v1", nil)
	p.reg.Artifact(name, "", operations.DistributionType, &img, ocitest.Layer{MediaType: operations.DistributionLayer, Data: []byte(sums)})
	p.do(0, "dist", "sign", "oci://"+p.reg.Host+"/"+name+":1", "--key", "release.key")
	for _, d := range p.reg.Referrers(name, img.Digest) {
		raw, _ := p.reg.Fetch(name, d.Digest)
		var m struct{ Layers []struct{ Digest string } }
		if err := json.Unmarshal(raw, &m); err != nil {
			p.t.Fatal(err)
		}
		if d.ArtifactType == operations.DistributionType && len(m.Layers) == 2 {
			b, _ := p.reg.Fetch(name, m.Layers[1].Digest)
			return string(b)
		}
	}
	p.t.Fatal("dist sign left no signature")
	return ""
}

func (p *publication) git(args ...string) string {
	p.t.Helper()
	cmd := exec.CommandContext(p.t.Context(), p.gitPath, args...)
	cmd.Dir = p.work
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=publisher", "GIT_AUTHOR_EMAIL=publisher@example.com", "GIT_COMMITTER_NAME=publisher", "GIT_COMMITTER_EMAIL=publisher@example.com"}
	b, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %q: %v\n%s", args, err, b)
	}
	return string(b)
}

func (p *publication) branch(args ...string) string {
	p.t.Helper()
	return p.git(append([]string{"--git-dir", p.remote}, args...)...)
}

func (p *publication) entries(es ...entry) {
	p.t.Helper()
	p.repo("index", "name: project\nproject: true\nlifetime: 1080h\n", es...)
	p.git("-C", "index", "init", "--quiet")
	p.git("-C", "index", "add", "index.yaml")
	if len(es) > 0 {
		p.git("-C", "index", "add", "plugins")
	}
	tree := strings.TrimSpace(p.git("-C", "index", "write-tree"))
	commit := strings.TrimSpace(p.git("-C", "index", "commit-tree", tree, "-m", "list the entries"))
	p.git("-C", "index", "update-ref", "HEAD", commit)
}

func (p *publication) pack(v string) entry {
	p.t.Helper()
	return p.listAs(pack("id: acme/connector-x", "id: "+contribID, "{id: acme}", "{id: contrib}", "version: 0.1.0", "version: "+v),
		"contrib/release-", "release")
}

func (p *publication) step(run, job, step string, first bool, sha string, extra ...string) (string, error) {
	p.t.Helper()
	for _, s := range p.flow.Jobs[job].Steps {
		if s.Name != step {
			continue
		}
		cmd := exec.CommandContext(p.t.Context(), "bash", "-eo", "pipefail", "-c", s.Run)
		cmd.Dir = p.work
		cmd.Env = []string{"PATH=" + p.bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + p.bin,
			"RUNNER_TEMP=" + p.path(run), "RELEASES=" + p.path("assets"), "AIOPS_INDEX_REMOTE=" + p.remote,
			"GITHUB_OUTPUT=" + p.path(run+"/outputs"), "GITHUB_STEP_SUMMARY=" + p.path(run+"/summary")}
		for name, expr := range s.Env {
			var value string
			switch expr {
			case "${{ github.token }}":
				value = "test-token"
			case "${{ inputs.first }}":
				value = fmt.Sprint(first)
			case "${{ secrets.RELEASE_KEY }}":
				value = p.read("release.key")
			case "${{ secrets.RELEASE_KEY_PASSWORD }}":
				value = "test"
			case "${{ needs.review.outputs.sha256 }}":
				value = sha
			default:
				p.t.Fatalf("unhandled environment name %s in %s/%s", name, job, step)
			}
			cmd.Env = append(cmd.Env, name+"="+value)
		}
		cmd.Env = append(cmd.Env, extra...)
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	p.t.Fatalf("no step %s/%s", job, step)
	return "", nil
}

func (p *publication) steps(run, job string, first bool, sha string, steps ...string) {
	p.t.Helper()
	for _, step := range steps {
		if out, err := p.step(run, job, step, first, sha); err != nil {
			p.t.Fatalf("%s/%s: %v\n%s", job, step, err, out)
		}
	}
}

func (p *publication) refuses(run, job, step string, first bool, sha, want string, extra ...string) {
	p.t.Helper()
	if out, err := p.step(run, job, step, first, sha, extra...); err == nil || !strings.Contains(out, want) {
		p.t.Fatalf("%s/%s: %v\n%s\nwant refusal with %q", job, step, err, out, want)
	}
}

func (p *publication) compose(run string, first bool) {
	p.t.Helper()
	p.steps(run, "compose", first, "", "tools", "before", "compose")
}

func (p *publication) copyCandidate(from, to string) {
	p.t.Helper()
	for _, f := range []string{indexFile, "findings.txt", "commit"} {
		p.write(map[string]string{to + "/" + f: p.read(from + "/plugin-index/" + f)})
	}
}

func (p *publication) prepare(run string, first bool) string {
	p.t.Helper()
	p.compose(run+"/compose", first)
	p.copyCandidate(run+"/compose", run+"/review/candidate")
	p.steps(run+"/review", "review", first, "", "candidate", "before", "review")
	p.copyCandidate(run+"/compose", run+"/publish/candidate")
	p.steps(run+"/publish", "publish", first, "", "candidate", "tools", "before")
	output := strings.TrimSpace(p.read(run + "/review/outputs"))
	return strings.TrimPrefix(output, "sha256=")
}

func (p *publication) publish(run string, first bool) string {
	p.t.Helper()
	sha := p.prepare(run, first)
	p.steps(run+"/publish", "publish", first, sha, "sign", "push")
	return p.read(run + "/review/summary")
}

type indexPair struct{ document, signature string }

func (p *publication) published() indexPair {
	p.t.Helper()
	return indexPair{p.branch("show", indexBranch+":"+indexFile), p.branch("show", indexBranch+":"+indexSignature)}
}

func (p *publication) site() *atomic.Pointer[indexPair] {
	p.t.Helper()
	replay, at := p.serves()
	p.do(0, "index", "add", "project", at, "--key", "release", "--ids", "contrib/*")
	return replay
}

// serves is the address of the branch, or of the pair that replaces it.
func (p *publication) serves() (*atomic.Pointer[indexPair], string) {
	p.t.Helper()
	var replay atomic.Pointer[indexPair]
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		published := replay.Load()
		if published == nil {
			b, err := exec.CommandContext(r.Context(), p.gitPath, "--git-dir", p.remote, "show", indexBranch+":"+strings.TrimPrefix(r.URL.Path, "/")).Output()
			if err != nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
			return
		}
		switch r.URL.Path {
		case "/" + indexFile:
			_, _ = w.Write([]byte(published.document))
		case "/" + indexSignature:
			_, _ = w.Write([]byte(published.signature))
		default:
			http.NotFound(w, r)
		}
	}))
	p.t.Cleanup(web.Close)
	return &replay, web.URL + "/" + indexFile
}

func (p *publication) finds(v string) {
	p.t.Helper()
	if got := p.do(0, "plugin", "search", "x").out; !strings.Contains(got, contribID+"@"+v+":") {
		p.t.Errorf("search does not find %s@%s:\n%s", contribID, v, got)
	}
	if got := p.do(0, "plugin", "inspect", contribID, "--index", "project").out; !strings.Contains(got, "version: "+v+"\n") {
		p.t.Errorf("resolve does not find %s@%s:\n%s", contribID, v, got)
	}
}

func TestThePublishedIndexAdvancesWithoutChangingSiteTrust(t *testing.T) {
	p := newPublication(t)
	one, two := p.pack("0.1.0"), p.pack("0.2.0")
	p.entries(one)
	p.publish("first", true)
	first := p.published()
	replay := p.site()
	trust := readFile(t, filepath.Join(p.home, "trust.yaml"))
	p.finds("0.1.0")
	two["versions"] = append(two["versions"].([]any), version(one))
	p.entries(two)
	p.publish("second", false)
	p.finds("0.2.0")
	if !bytes.Equal(trust, readFile(t, filepath.Join(p.home, "trust.yaml"))) {
		t.Error("a new publication changed trust.yaml")
	}
	if log := strings.Fields(p.branch("rev-list", indexBranch)); len(log) != 2 {
		t.Errorf("the branch has %d commits, want two", len(log))
	} else {
		for _, commit := range log {
			if files := strings.Fields(p.branch("ls-tree", "--name-only", commit)); !slices.Equal(files, []string{indexFile, indexSignature}) {
				t.Errorf("commit %s holds %v", commit, files)
			}
		}
	}
	second := p.published()
	p.write(map[string]string{"other.json": second.document})
	p.do(0, "index", "sign", "other.json", "--key", "other.key")
	for _, c := range []struct {
		pair indexPair
		want string
	}{
		{first, "serial is lower"},
		{indexPair{second.document, first.signature}, "does not verify"},
		{indexPair{second.document, p.read("other.json.sigstore.json")}, "does not verify"},
	} {
		replay.Store(&c.pair)
		if r := p.do(1, "plugin", "search", "x"); !strings.Contains(r.errOut, c.want) {
			t.Errorf("the served pair should be refused with %q, got %s", c.want, r.errOut)
		}
	}
}

func (p *publication) expires(run string, at time.Time) string {
	p.t.Helper()
	path := run + "/plugin-index/" + indexFile
	data := p.read(path)
	var head struct{ Expires string }
	if err := json.Unmarshal([]byte(data), &head); err != nil || head.Expires == "" {
		p.t.Fatalf("no expiry in candidate: %v", err)
	}
	data = strings.Replace(data, `"`+head.Expires+`"`, `"`+at.UTC().Format(time.RFC3339)+`"`, 1)
	p.write(map[string]string{path: data})
	return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
}

func TestAnExpiredPublicationKeepsItsSerialAndAWithdrawalKeepsItsVersion(t *testing.T) {
	p := newPublication(t)
	one, two := p.pack("0.1.0"), p.pack("0.2.0")
	two["versions"] = append(two["versions"].([]any), version(one))
	p.entries(two)
	p.publish("first", true)
	p.site()
	p.finds("0.2.0")
	p.compose("lapse", false)
	p.expires("lapse", time.Unix(0, 0))
	// Index sign rejects expired documents, so sign the fixture bytes directly.
	p.write(map[string]string{"lapse/plugin-index/" + indexSignature: p.signSums(p.read("lapse/plugin-index/" + indexFile))})
	p.steps("lapse", "publish", false, "", "push")
	if r := p.do(1, "plugin", "search", "x"); !strings.Contains(r.errOut, "expired") {
		t.Errorf("the site does not report expiry: %s", r.errOut)
	}
	const hostile = "</pre><img src=x>\n```"
	version(two)["yanked"] = "broken " + hostile
	p.entries(two)
	summary := p.publish("next", false)
	for _, want := range []string{"Serial: 2 → 3", contribID + "@0.2.0 taken down: broken", "&lt;/pre&gt;&lt;img src=x&gt;", "&#96;&#96;&#96;"} {
		if !strings.Contains(summary, want) {
			t.Errorf("the review does not show %q", want)
		}
	}
	if strings.Contains(summary, "</pre><img src=x>") || strings.Contains(summary, "```") {
		t.Error("the review did not escape the withdrawal reason")
	}
	p.finds("0.1.0")
	if r := p.do(1, "plugin", "inspect", contribID+"@0.2.0"); !strings.Contains(r.errOut, "taken down") || !strings.Contains(r.errOut, "broken") {
		t.Errorf("the site does not report the reason for the withdrawal: %s", r.errOut)
	}
	p.compose("missing/compose", false)
	p.copyCandidate("missing/compose", "missing/review/candidate")
	p.steps("missing/review", "review", false, "", "candidate", "before")
	file := "missing/review/plugin-index/" + indexFile
	var doc entry
	if err := json.Unmarshal([]byte(p.read(file)), &doc); err != nil {
		t.Fatal(err)
	}
	plugin := doc["plugins"].([]any)[0].(entry)
	plugin["versions"] = plugin["versions"].([]any)[1:]
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	p.write(map[string]string{file: string(b)})
	p.refuses("missing/review", "review", "review", false, "", "a published version is gone")
}

func TestPublicationRefusesLossOfContinuityOrUnreviewedBytes(t *testing.T) {
	p := newPublication(t)
	p.entries()
	p.refuses("absent", "compose", "before", false, "", "a serial that starts again locks every site out")
	p.refuses("unreachable", "compose", "before", true, "", "the plugin-index remote did not answer", "AIOPS_INDEX_REMOTE="+p.path("no-such-remote"))
	if refs := p.branch("for-each-ref"); refs != "" {
		t.Fatalf("a refusal created a branch: %s", refs)
	}
	sha := p.prepare("first", true)
	for _, v := range []string{"0.10.0", "0.9.9"} {
		if _, err := os.Stat(p.path("first/compose/plugin-index/releases/" + v + ".yaml")); err != nil {
			t.Fatalf("the release manifest of %s: %v", v, err)
		}
	}
	const publish = "first/publish"
	file := publish + "/plugin-index/" + indexFile
	data := p.read(file)
	p.write(map[string]string{file: data + " "})
	p.refuses(publish, "publish", "sign", true, sha, "the candidate SHA-256 is not the one reviewed")
	for _, days := range []time.Duration{27, 47} {
		wrong := p.expires(publish, time.Now().Add(days*24*time.Hour))
		p.refuses(publish, "publish", "sign", true, wrong, "must expire between 28 and 46 days")
	}
	if _, err := os.Stat(p.path(publish + "/plugin-index/" + indexSignature)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused candidate has a signature: stat error %v", err)
	}
	p.write(map[string]string{file: data})
	p.steps(publish, "publish", true, sha, "sign", "push")
	parent := p.branch("rev-parse", indexBranch)
	p.refuses("already", "compose", "before", true, "", "the plugin-index branch is already there")
	sha = p.prepare("next", false)
	p.steps("next/publish", "publish", false, sha, "sign")
	moved := strings.TrimSpace(p.branch("commit-tree", strings.TrimSpace(p.branch("rev-parse", indexBranch+"^{tree}")), "-p", strings.TrimSpace(parent), "-m", "another writer"))
	p.branch("update-ref", indexBranch, moved)
	p.refuses("next/publish", "publish", "push", false, sha, "the plugin-index branch changed")
	if head := p.branch("rev-parse", indexBranch); head != moved+"\n" {
		t.Errorf("the refused push replaced %s with %s", moved, head)
	}
	const assets = "assets/v0.10.0/"
	sig := p.read(assets + "SHA256SUMS.sigstore.json")
	p.write(map[string]string{assets + "SHA256SUMS.sigstore.json": p.signSums("another document")})
	p.refuses("wrong-sums", "compose", "tools", false, "", "the signature does not verify")
	p.write(map[string]string{assets + "SHA256SUMS.sigstore.json": sig, assets + newestArchive: p.read(assets+newestArchive) + " changed"})
	p.refuses("wrong-archive", "compose", "tools", false, "", newestArchive+" does not match")
}

// A file of the artifact that nobody asked for never reaches git: a config beside the candidate would name the remote
// that the last publication is read from.
func TestThePlantedGitDirectoryIsNotRead(t *testing.T) {
	p := newPublication(t)
	p.entries()
	p.publish("first", true)
	const config = "[core]\n\tbare = true\n[url \"/nowhere/\"]\n\tinsteadOf = /\n"
	p.compose("next/compose", false)
	p.copyCandidate("next/compose", "next/review/candidate")
	p.write(map[string]string{"next/review/candidate/git/config": config})
	p.steps("next/review", "review", false, "", "candidate")
	if _, err := os.Stat(p.path("next/review/plugin-index/git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the job review took the planted directory into its work: %v", err)
	}
	p.write(map[string]string{"next/review/plugin-index/git/config": config})
	p.steps("next/review", "review", false, "", "before", "review")
	p.write(map[string]string{"next/review/plugin-index/commit": "main"})
	p.refuses("next/review", "review", "review", false, "", "the commit of the entries is not a commit id")
}

// script is plugin_index.py of the tree. The test reads it, or go test would keep a result of an older one.
func script(t *testing.T) string {
	t.Helper()
	const at = "../../scripts/release/plugin_index.py"
	readFile(t, at)
	return at
}

// reviewed runs review alone on two documents and what compose found, and returns the page and what a refusal says.
func reviewed(t *testing.T, last, next entry, findings string) (page, refusal string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, d := range map[string]entry{"last.json": last, indexFile: next} {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(d); err != nil {
			t.Fatal(err)
		}
		write(name, b.Bytes())
	}
	write("findings.txt", []byte(findings))
	var out, said strings.Builder
	cmd := exec.CommandContext(t.Context(), "python3", "-I", script(t), "review", dir, strings.Repeat("a", 40))
	cmd.Stdout, cmd.Stderr, cmd.Env = &out, &said, []string{"PATH=" + os.Getenv("PATH")}
	if err := cmd.Run(); err != nil {
		return "", said.String()
	}
	return out.String(), ""
}

// catalogue is a document that review takes, with one plugin and the versions in it.
func catalogue(serial int, versions ...entry) entry {
	vs := []any{}
	for _, v := range versions {
		vs = append(vs, v)
	}
	return entry{"indexVersion": "1.0", "name": "project", "serial": serial, "expires": time.Now().UTC().Add(30 * 24 * time.Hour).Format(time.RFC3339),
		"plugins": []any{entry{"id": "acme/x", "publisher": entry{"id": "acme", "url": "https://acme.example", "keys": []any{"k"}}, "title": "X",
			"source": "https://git.example/x", "support": entry{"url": "https://git.example/x/issues"}, "versions": vs}}}
}

func listed(version, at string) entry {
	d := "sha256:" + strings.Repeat("0", 64)
	return entry{"version": version, "artifact": at + "@" + d, "manifestDigest": d, "license": "MIT", "runtimes": []any{}, "requires": entry{"definitions": entry{}}, "compat": []any{}}
}

// section is the text of one part of the page, line by line.
func section(t *testing.T, page, title string) []string {
	t.Helper()
	_, rest, ok := strings.Cut(page, "### "+title+"\n\n<pre>\n")
	text, _, end := strings.Cut(rest, "</pre>\n")
	if !ok || !end {
		t.Fatalf("the page has no part %s:\n%.2000s", title, page)
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// What an entry says of itself anywhere is a change that the approver reads in words, not in the difference alone.
func TestTheReviewNamesEveryChangedField(t *testing.T) {
	t.Parallel()
	last := catalogue(1, listed("0.1.0", "oci://one.example/x"))
	moved := listed("0.1.0", "oci://two.example/x")
	moved["license"], moved["requires"] = "Apache-2.0", entry{"definitions": entry{"tools": []any{"0.1"}}}
	next := catalogue(2, listed("0.2.0", "oci://three.example/x"), moved)
	p := next["plugins"].([]any)[0].(entry)
	p["source"], p["title"], p["description"] = "https://other.example/x", "Y", "new"
	p["support"], p["publisher"] = entry{"email": "a@example.com"}, entry{"id": "acme", "url": "https://evil.example", "keys": []any{"k2"}}
	page, refusal := reviewed(t, last, next, "")
	if refusal != "" {
		t.Fatal(refusal)
	}
	want := []string{"acme/x: description changed", "acme/x: publisher.keys changed", "acme/x: publisher.url changed", "acme/x: source changed",
		"acme/x: support.email changed", "acme/x: support.url changed", "acme/x: title changed", "New version acme/x@0.2.0 at oci://three.example/x",
		"acme/x@0.1.0: artifact was at oci://one.example/x", "acme/x@0.1.0: artifact is now at oci://two.example/x",
		"acme/x@0.1.0: license changed", "acme/x@0.1.0: requires.definitions changed"}
	if got := section(t, page, "Changes"); !slices.Equal(got, want) {
		t.Errorf("the changes are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if page, refusal = reviewed(t, last, catalogue(2, listed("0.1.0", "oci://one.example/x")), ""); refusal != "" || !slices.Equal(section(t, page, "Changes"), []string{"none in the entries"}) {
		t.Errorf("a renewal has changes: %s%s", refusal, page)
	}
}

// The text of an entry is one line of the page at most: it forges no other, pushes none off and hides nothing.
func TestTheReviewKeepsTheTextOfAnEntryOnItsLine(t *testing.T) {
	t.Parallel()
	last := catalogue(1, listed("0.2.0", "oci://one.example/x"), listed("0.1.0", "oci://one.example/x"))
	taken := func(reason string) entry {
		v := listed("0.2.0", "oci://one.example/x")
		v["yanked"] = reason
		return catalogue(2, v, listed("0.1.0", "oci://two.example/x"))
	}
	const turned, invisible = "\u202e", "\U000e0041"
	page, refusal := reviewed(t, last, taken("broken\nnone in the entries\r\u2028"+turned+strings.Repeat("\n", 1<<20)), "a finding"+turned+"\rwarning: forged\u0085\u2028"+invisible+"\n")
	if refusal != "" {
		t.Fatal(refusal)
	}
	got := section(t, page, "Changes")
	if len(got) != 3 || !strings.HasPrefix(got[0], `acme/x@0.2.0 taken down: broken\nnone in the entries\r\u2028\u202e\n`) || len(got[0]) > 350 || !strings.HasSuffix(got[0], "characters more)") ||
		got[2] != "acme/x@0.1.0: artifact is now at oci://two.example/x" {
		t.Errorf("the changes are %d lines:\n%.2000s", len(got), strings.Join(got, "\n"))
	}
	if got := section(t, page, "Findings"); !slices.Equal(got, []string{`a finding\u202e\u000dwarning: forged\u0085\u2028\U000e0041`}) {
		t.Errorf("the findings are %q", got)
	}
	if strings.Contains(page, turned) || strings.Contains(page, invisible) || strings.ContainsAny(page, "\r\u0085\u2028") {
		t.Error("the page holds a character that no reader sees")
	}
	if head, _, _ := strings.Cut(page, "### Changes"); !strings.Contains(head, "**The difference below is cut: ") {
		t.Errorf("the head of the page does not say that the difference is cut:\n%s", head)
	}
	if len(page) > 900<<10 {
		t.Errorf("the page has %d bytes", len(page))
	}
	if page, _ := reviewed(t, last, taken("broken"), ""); strings.Contains(page, "is cut") || !strings.Contains(page, "+          &quot;yanked&quot;: &quot;broken&quot;") {
		t.Errorf("a short difference is not whole:\n%s", page)
	}
	if _, refusal := reviewed(t, last, taken("broken"), strings.Repeat("`````````\n", 40000)); !strings.Contains(refusal, "lines of the part Findings do not fit on the page") {
		t.Errorf("findings that do not fit are not refused: %q", refusal)
	}
	many := []entry{}
	for i := range 4000 {
		v := listed(fmt.Sprintf("1.0.%d", 4000-i), "oci://one.example/"+strings.Repeat("x", 300))
		many = append(many, v)
	}
	if _, refusal := reviewed(t, last, catalogue(2, append(many, listed("0.2.0", "oci://one.example/x"), listed("0.1.0", "oci://one.example/x"))...), ""); !strings.Contains(refusal, "lines of the part Changes do not fit on the page") {
		t.Errorf("changes that do not fit are not refused: %q", refusal)
	}
}

// watches runs watch as the daily job does, on the pair that at serves.
func (p *publication) watches(at string) (string, error) {
	p.t.Helper()
	cmd := exec.CommandContext(p.t.Context(), "python3", "-I", "platform/scripts/release/plugin_index.py", "watch", "--wait", "0")
	cmd.Dir, cmd.Env = p.work, []string{"PATH=" + p.bin + string(os.PathListSeparator) + os.Getenv("PATH"), "AIOPS_INDEX_REMOTE=" + p.remote, "AIOPS_INDEX_ADDRESS=" + at}
	b, err := cmd.Output()
	return string(b), err
}

// lasts publishes a document that ends at the time, whatever review would say of it.
func (p *publication) lasts(run string, at time.Time) {
	p.t.Helper()
	p.compose(run, false)
	p.expires(run, at)
	p.do(0, "index", "sign", run+"/plugin-index/"+indexFile, "--key", "release.key")
	p.steps(run, "publish", false, "", "push")
}

// Two approvals a month are enough where one of them is missed: from the 1st of a month to that of the next are 31 days, and
// 14 more are left, from which on the watch warns.
func TestOneMissedApprovalLeavesTheIndexInUse(t *testing.T) {
	p := newPublication(t)
	p.entries()
	p.publish("first", true)
	_, at := p.serves()
	if said, err := p.watches(at); err != nil || !strings.HasPrefix(said, "ok: serial 1, ") {
		t.Errorf("a new document: %q, %v", said, err)
	}
	const day = 24 * time.Hour
	p.lasts("second", time.Now().Add(14*day+time.Hour))
	if said, err := p.watches(at); err != nil {
		t.Errorf("more than 14 days are left: %q, %v", said, err)
	}
	p.lasts("third", time.Now().Add(14*day-time.Hour))
	if said, err := p.watches(at); err == nil || !strings.Contains(said, "which is in 13 days") {
		t.Errorf("fewer than 14 days are left: %q, %v", said, err)
	}
	var life struct{ Expires time.Time }
	if err := json.Unmarshal([]byte(p.read("first/publish/plugin-index/"+indexFile)), &life); err != nil || time.Until(life.Expires) < (31+13)*day {
		t.Errorf("a candidate ends at %s, %v", life.Expires, err)
	}
}

// An older pair verifies, so only the serials of the branch show that somebody put one back, one commit after the other or
// two old ones in a row. Nothing is composed on it, and the watch says so.
func TestAnOlderDocumentOnTheBranchIsNoticed(t *testing.T) {
	p := newPublication(t)
	p.entries()
	p.publish("first", true)
	p.publish("second", false)
	good := strings.TrimSpace(p.branch("rev-parse", indexBranch))
	first := strings.TrimSpace(p.branch("rev-parse", good+"^"))
	p.publish("third", false)
	third := strings.TrimSpace(p.branch("rev-parse", indexBranch))
	replay, at := p.serves()
	add := func(tree string, parents ...string) string {
		args := []string{"commit-tree", tree + "^{tree}", "-m", "put back"}
		for _, c := range parents {
			args = append(args, "-p", c)
		}
		return strings.TrimSpace(p.branch(args...))
	}
	one := add(first, third)
	for name, head := range map[string]string{"one": one, "two": add(good, one), "again": add(third, third), "merged": add(third, good, first), "cut": add(good)} {
		p.branch("update-ref", indexBranch, head)
		p.refuses("back-"+name, "compose", "before", false, "", "do not count up by one from 1: an older document was put back")
		if said, err := p.watches(at); err == nil || !strings.Contains(said, "an older document was put back") {
			t.Errorf("%s: the watch says %q, %v", name, said, err)
		}
	}
	p.branch("update-ref", indexBranch, third)
	p.steps("whole", "compose", false, "", "before")
	if said, err := p.watches(at); err != nil {
		t.Errorf("the branch is whole again: %q, %v", said, err)
	}
	replay.Store(&indexPair{p.branch("show", first+":"+indexFile), p.branch("show", first+":"+indexSignature)})
	if said, err := p.watches(at); err == nil || !strings.Contains(said, "does not serve the last document") {
		t.Errorf("an older pair is served: %q, %v", said, err)
	}
}

// A line of the log that begins with two colons is a command to the runner. What aiopsctl says of an entry stands between
// two words that no entry can know.
func TestTheLogTakesNoCommandFromAnEntry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const said, warned = "::add-mask::x", "::error::forged"
	for name, text := range map[string]string{"aiopsctl": "#!/bin/sh\necho '" + said + "'\nprintf '" + warned + "' >&2\nexit 1\n", "index/index.yaml": "name: project\n",
		"bin/git": "#!/bin/sh\necho '" + said + "' >&2\nexit 1\n"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755), os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "python3", append([]string{"-I", script(t)}, args...)...)
		cmd.Env = []string{"PATH=" + filepath.Join(dir, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"), "GITHUB_ACTIONS=true"}
		b, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("%q passes", args)
		}
		return string(b)
	}
	tokens := map[string]bool{}
	for _, args := range [][]string{{"compose", filepath.Join(dir, "index"), dir}, {"compose", filepath.Join(dir, "index"), dir, "--check"}} {
		lines := strings.Split(strings.TrimSpace(run(args...)), "\n")
		token, stops := strings.CutPrefix(lines[0], "::stop-commands::")
		if !stops || len(token) != 32 || tokens[token] || !slices.Equal(lines[1:], []string{said, warned, "::" + token + "::"}) {
			t.Errorf("%q logs %q", args, lines)
		}
		tokens[token] = true
	}
	if lines := strings.Split(run("before", dir, "any"), "\n"); !strings.HasPrefix(lines[0], "::stop-commands::") || lines[1] != said {
		t.Errorf("what git says of a failure is logged as %q", lines)
	}
}
