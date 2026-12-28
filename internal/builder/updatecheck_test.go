// SPDX-License-Identifier: Apache-2.0

package builder_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
)

// updateCheckKey runs scripts/release/update_check_key.py with env and no other variable of this process but PATH, and
// returns whether it passes and what it prints.
func updateCheckKey(t *testing.T, env []string, args ...string) (bool, string) {
	t.Helper()
	cmd := exec.Command("python3", append([]string{"-I", filepath.Join("..", "..", "scripts", "release", "update_check_key.py")}, args...)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return err == nil, string(out)
}

// Each version has the key of the worked examples of the plugin, in a file for its owner alone, which the log hides.
// Without the master key there is a warning, in the log and on the page of the run, and no file.
func TestEachVersionHasItsOwnUpdateKey(t *testing.T) {
	var x struct {
		Master  string
		Vectors []struct{ Version, Key string }
	}
	text, err := os.ReadFile(filepath.Join("..", "..", "plugins", "update-check", "testdata", "request.json"))
	if err := errors.Join(err, json.Unmarshal(text, &x)); err != nil || len(x.Vectors) < 2 {
		t.Fatalf("the worked examples: %v, %+v", err, x)
	}
	dir := t.TempDir()
	file, output, page := filepath.Join(dir, "key"), filepath.Join(dir, "output"), filepath.Join(dir, "page")
	derive := func(master, version string) (bool, string) {
		return updateCheckKey(t, []string{"UPDATE_CHECK_MASTER=" + master, "GITHUB_OUTPUT=" + output, "GITHUB_STEP_SUMMARY=" + page}, "derive", "v"+version, file)
	}
	for _, master := range []string{"", " \n"} {
		ok, said := derive(master, "0.1.1")
		_, ferr := os.Stat(file)
		_, oerr := os.Stat(output)
		shown, _ := os.ReadFile(page)
		if !ok || !strings.HasPrefix(said, "::warning ") || !strings.Contains(string(shown), "no update check") || ferr == nil || oerr == nil {
			t.Errorf("with the master key %q: %t, %s, the page %q, %v, %v", master, ok, said, shown, ferr, oerr)
		}
	}
	for _, v := range x.Vectors {
		for _, master := range []string{x.Master, x.Master + "\n"} {
			ok, said := derive(master, v.Version)
			key, err := os.ReadFile(file)
			info, serr := os.Stat(file)
			if err := errors.Join(err, serr); err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			named, _ := os.ReadFile(output)
			if !ok || said != "::add-mask::"+v.Key+"\n" || string(key) != v.Key || info.Mode().Perm() != 0o600 || !strings.HasSuffix(string(named), "file="+file+"\n") {
				t.Errorf("%s: %t, %q, the key %s of mode %v, the output %q", v.Version, ok, said, key, info.Mode(), named)
			}
		}
	}
}

// A program that is linked with the file of a key signs as its version with it, and prepare.sh passes it, since the key is
// readable nowhere. It stops at a server without the key, with another one or of another version, at a key where there
// has to be none, at one in the clear in an image, a manifest or an archive, and at a search that is blind.
func TestTheUpdateKeyIsInTheServerAndCannotBeRead(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, data, 0o600)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The files enter the repository's module as an overlay, in a directory of their own.
	link := func(name string, key []byte) (string, []byte) {
		t.Helper()
		at := filepath.Join(repo, "internal", "builder", "testdata", "zz-"+name)
		files := map[string]string{filepath.Join(at, "main.go"): write(name+"/main.go", []byte(`package main

import (
	"os"

	updatecheck "github.com/mutex-solutions/aiops-platform/plugins/update-check"
)

func main() {
	if err := updatecheck.Describe(os.Stdout, os.Getenv); err != nil {
		panic(err)
	}
}
`))}
		if key != nil {
			files[filepath.Join(at, "update_check_key.go")] = write(name+"/key.go", key)
		}
		overlay, _ := json.Marshal(map[string]any{"Replace": files})
		program := filepath.Join(dir, name, "aiops")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-overlay", write(name+"/overlay.json", overlay), "-o", program, "./internal/builder/testdata/zz-"+name)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build of %s: %v\n%s", name, err, out)
		}
		b, err := os.ReadFile(program)
		if err != nil {
			t.Fatal(err)
		}
		return program, b
	}
	// 0x00 and equal bytes are the ones that a weak mask would show.
	key := append(make([]byte, 8), bytes.Repeat([]byte{0xa5, 0x5a, 0x17}, 8)...)
	first := builder.UpdateKeyGo("0.1.1", key)
	if bytes.Equal(first, builder.UpdateKeyGo("0.1.1", key)) {
		t.Error("two builds have the same bytes")
	}
	program, keyed := link("keyed", first)
	_, bare := link("bare", nil)
	said := signsAndHides(t, program, "0.1.1", key)
	// The same answer from a small script, which has the address in it, and from one that a search cannot read.
	small := "#!/bin/sh\n/bin/cat <<'EOF'\n" + said + "\nEOF\nexit 0\n"
	blind := "#!/bin/sh\n/bin/sed s/@/./ <<'EOF'\n" + strings.ReplaceAll(said, "updates.mutex", "updates@mutex") + "\nEOF\nexit 0\n"

	gz := func(data []byte) []byte {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, err := w.Write(data)
		if err := errors.Join(err, w.Close()); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	var zipped bytes.Buffer
	z := zip.NewWriter(&zipped)
	w, err := z.Create("a/b.go")
	if err == nil {
		_, err = w.Write([]byte(hex.EncodeToString(key)))
	}
	if err := errors.Join(err, z.Close()); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		name, tag string
		server    []byte
		key       []byte // of the release, nil for none
		file      string // one more file of the release, with data
		data      []byte
		want      string
	}{
		{name: "the key of the release", tag: "v0.1.1", server: keyed, key: key},
		{name: "a release without a key", tag: "v0.1.1", server: bare},
		{name: "a key where none is known", tag: "v0.1.1", server: keyed, want: "the server of aiops-contrib: it must have no signing key"},
		{name: "a server without the key", tag: "v0.1.1", server: bare, key: key, want: "it does not sign with the key of this release"},
		{name: "another key", tag: "v0.1.1", server: []byte(small), key: bytes.Repeat([]byte{7}, 32), want: "it does not sign with the key of this release"},
		{name: "another version", tag: "v0.1.2", server: []byte(small), key: key, want: "another version than the tag"},
		{name: "a blind search", tag: "v0.1.1", server: []byte(blind), key: key, want: "files/aiops-image-0.1.1.tar.gz: it proves nothing"},
		{name: "the key in a server", tag: "v0.1.1", server: slices.Concat([]byte(small), key), key: key, want: "the key as bytes is readable in images/aiops-contrib/image/blobs/sha256/layer"},
		{name: "the key in a manifest", tag: "v0.1.1", server: []byte(small), key: key, file: "manifests/aiops.yaml", data: []byte(strings.ToUpper(hex.EncodeToString(key))), want: "in capital hexadecimal is readable in manifests/aiops.yaml"},
		{name: "the key in an archive", tag: "v0.1.1", server: []byte(small), key: key, file: "files/x.tar.gz", data: gz([]byte(base64.StdEncoding.EncodeToString(key))), want: "in base64 is readable in files/x.tar.gz"},
		{name: "the key in a module", tag: "v0.1.1", server: []byte(small), key: key, file: "own/v0.1.1.zip", data: zipped.Bytes(), want: "in hexadecimal is readable in own/v0.1.1.zip"},
	} {
		at := fmt.Sprintf("work%d/", i)
		var layer bytes.Buffer
		tw := tar.NewWriter(&layer)
		err := tw.WriteHeader(&tar.Header{Name: "aiops", Mode: 0o755, Size: int64(len(c.server))})
		if err == nil {
			_, err = tw.Write(c.server)
		}
		if err := errors.Join(err, tw.Close()); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"aiops", "aiops-contrib"} {
			image := at + "images/" + name + "/image/"
			write(image+"index.json", []byte(`{"manifests": [{"digest": "sha256:none"}, {"digest": "sha256:manifest", "annotations": {"org.opencontainers.image.ref.name": "latest"}}]}`))
			write(image+"blobs/sha256/manifest", []byte(`{"layers": [{"digest": "sha256:layer"}]}`))
			write(image+"blobs/sha256/layer", layer.Bytes())
			write(at+"files/"+name+"-image-"+strings.TrimPrefix(c.tag, "v")+".tar.gz", gz(layer.Bytes()))
		}
		if c.file != "" {
			write(at+c.file, c.data)
		}
		var env []string
		if c.key != nil {
			env = []string{"AIOPS_RELEASE_UPDATE_KEY=" + write(fmt.Sprintf("key%d", i), []byte(hex.EncodeToString(c.key)))}
		}
		ok, out := updateCheckKey(t, env, "check", c.tag, filepath.Join(dir, at))
		if ok != (c.want == "") || !strings.Contains(out, c.want) || strings.Contains(out, "::error::") == ok || strings.Contains(out, hex.EncodeToString(key)) {
			t.Errorf("%s: passes %t, want %q\n%s", c.name, ok, c.want, out)
		}
	}
}

// signsAndHides holds program to the key: its update check signs with it as the version, and no part of the program
// shows it. It returns what the program prints.
func signsAndHides(t *testing.T, program, version string, key []byte) string {
	t.Helper()
	cmd := exec.Command(program, "update-check")
	cmd.Env = []string{} // none of this process
	out, err := cmd.CombinedOutput()
	binary, rerr := os.ReadFile(program)
	if err := errors.Join(err, rerr); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := map[string]string{}
	for line := range strings.Lines(string(out)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		got[name] = value
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s:%s:%s", got["X-Client-Session"], got["X-Request-Time"], got["X-Request-Id"])
	if got["version"] != version || got["X-Client-Version"] != version || got["signing key"] != "present" || got["X-Request-Token"] != hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("the server does not sign as %s with the key of the release:\n%s", version, out)
	}
	if !bytes.Contains(binary, []byte("https://updates.mutex.solutions/v1/aiops-platform/check")) {
		t.Error("the search does not find what is there")
	}
	for _, form := range [][]byte{key[8:], []byte(hex.EncodeToString(key)), []byte(base64.RawStdEncoding.EncodeToString(key))} {
		if bytes.Contains(binary, form) {
			t.Errorf("the server holds the key as %q", form)
		}
	}
	return string(out)
}
