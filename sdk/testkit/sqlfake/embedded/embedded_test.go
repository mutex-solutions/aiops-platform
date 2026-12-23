// SPDX-License-Identifier: Apache-2.0

package embedded

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// pack returns the tar.gz of the entries; the content of a file is in its Linkname.
func pack(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		content := ""
		if h.Typeflag == tar.TypeReg {
			content, h.Linkname = h.Linkname, ""
			h.Size = int64(len(content))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func file(name, content string) tar.Header {
	return tar.Header{Typeflag: tar.TypeReg, Name: name, Linkname: content, Mode: 0o777 | 0o4000}
}

func link(typ byte, name, target string) tar.Header {
	return tar.Header{Typeflag: typ, Name: name, Linkname: target, Mode: 0o777}
}

// serve publishes body, and answer runs before each answer.
func serve(t *testing.T, body []byte, answer func()) archive {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer()
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(body)
	return archive{url: srv.URL, sha256: hex.EncodeToString(sum[:]), size: int64(len(body)), unpacked: 1 << 20, dir: "p"}
}

func names(t *testing.T, dir string) (all []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		all = append(all, e.Name())
	}
	return all
}

// Only the pinned content is unpacked, once, and a refused one leaves nothing.
func TestFetchRefusesAnotherDigest(t *testing.T) {
	cache, asked := filepath.Join(t.TempDir(), "cache"), 0
	a := serve(t, pack(t, file("p/bin/initdb", "x")), func() { asked++ })
	for name, change := range map[string]func(*archive){
		"another digest": func(a *archive) { a.sha256 = strings.Repeat("0", 64) },
		"a longer body":  func(a *archive) { a.size -= 2 },
		"no such file":   func(a *archive) { a.url = "http://127.0.0.1:1/" },
		"over the limit": func(a *archive) { a.unpacked = 512 },
	} {
		wrong := a
		change(&wrong)
		if dir, err := fetch(t.Context(), cache, wrong); err == nil || !strings.Contains(err.Error(), wrong.url) || len(names(t, cache)) != 0 {
			t.Errorf("%s: fetch = %q, %v, and the cache holds %q", name, dir, err, names(t, cache))
		}
	}
	asked = 0
	for range 2 {
		dir, err := fetch(t.Context(), cache, a)
		if err != nil || dir != filepath.Join(cache, a.sha256) {
			t.Fatalf("fetch = %q, %v", dir, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "p", "bin", "initdb")); err != nil || string(b) != "x" {
			t.Errorf("the file holds %q, %v", b, err)
		}
	}
	if got := names(t, cache); asked != 1 || !slices.Equal(got, []string{a.sha256}) {
		t.Errorf("asked %d times, want 1, and the cache holds %q", asked, got)
	}
}

// Two processes of one go test run fetch at the same time: both get the one directory.
func TestTwoFetchesAtOnce(t *testing.T) {
	cache := t.TempDir()
	var here atomic.Int32
	both := make(chan struct{})
	a := serve(t, pack(t, file("p/bin/initdb", "x")), func() {
		if here.Add(1) == 2 {
			close(both)
		}
		<-both
	})
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			dir, err := fetch(t.Context(), cache, a)
			if err == nil {
				_, err = os.Stat(filepath.Join(dir, "p", "bin", "initdb"))
			}
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if got := names(t, cache); !slices.Equal(got, []string{a.sha256}) {
		t.Errorf("the cache holds %q", got)
	}
}

func TestUnpackRefusesEscapes(t *testing.T) {
	for _, c := range []struct {
		name    string
		entries []tar.Header
		want    string
	}{
		{"a name above", []tar.Header{file("p/../../out", "x")}, "p/../../out"},
		{"an absolute name", []tar.Header{file("/out", "x")}, "/out"},
		{"a directory above", []tar.Header{link(tar.TypeDir, "../out/", "")}, "../out"},
		{"a link above", []tar.Header{link(tar.TypeSymlink, "p/l", "../../out")}, "p/l"},
		{"an absolute link", []tar.Header{link(tar.TypeSymlink, "p/l", "/etc")}, "p/l"},
		{"a link to nothing", []tar.Header{link(tar.TypeSymlink, "p/l", "none")}, "p/l"},
		{"a file through a link above", []tar.Header{link(tar.TypeSymlink, "p", ".."), file("p/out", "x")}, "p/out"},
		{"links that lead out together", []tar.Header{link(tar.TypeDir, "p/", ""), link(tar.TypeSymlink, "here", "."),
			link(tar.TypeSymlink, "p/l", "../here/..")}, "p/l"},
		{"a hard link above", []tar.Header{link(tar.TypeLink, "p/l", "../out")}, "p/l"},
		{"a hard link that moves a link", []tar.Header{file("p/a/f", "x"), link(tar.TypeSymlink, "p/a/l", "../.."), link(tar.TypeLink, "l", "p/a/l")}, "link l"},
		{"a device", []tar.Header{{Typeflag: tar.TypeChar, Name: "p/null", Devmajor: 1, Devminor: 3}}, "p/null"},
		{"a pipe", []tar.Header{{Typeflag: tar.TypeFifo, Name: "p/pipe"}}, "p/pipe"},
		{"a name given twice", []tar.Header{file("p/f", "x"), file("p/f", "y")}, "p/f"},
		{"more than the limit", []tar.Header{file("p/f", "x"), file("p/g", strings.Repeat("x", 4096))}, "limit"},
		{"entries over the limit", slices.Repeat([]tar.Header{link(tar.TypeDir, "p/", "")}, 9), "limit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			above := t.TempDir()
			err := unpack(bytes.NewReader(pack(t, c.entries...)), filepath.Join(above, "d"), 4096)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("unpack = %v, want an error that names %q", err, c.want)
			}
			if got := names(t, above); !slices.Equal(got, []string{"d"}) {
				t.Errorf("it wrote beside its directory: %q", got)
			}
		})
	}
	dir := filepath.Join(t.TempDir(), "d")
	if err := unpack(bytes.NewReader(pack(t, file("p/bin/f", "x"), link(tar.TypeSymlink, "p/lib", "bin"), link(tar.TypeLink, "p/g", "p/bin/f"),
		link(tar.TypeDir, "p/empty/", ""))), dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"p/lib/f", "p/g"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		info, serr := os.Stat(filepath.Join(dir, name))
		if err != nil || serr != nil || string(b) != "x" || info.Mode()&^os.FileMode(0o755) != 0 || info.Mode()&0o100 == 0 {
			t.Errorf("%s = %q, %v, %v, %v", name, b, err, info, serr)
		}
	}
	if err := unpack(strings.NewReader("no archive"), filepath.Join(t.TempDir(), "d"), 1<<20); err == nil {
		t.Error("a file that is no tar.gz was unpacked")
	}
}

func TestUnsupportedPlatformNamesTheVariable(t *testing.T) {
	if _, err := pinned("plan9/arm"); err == nil || !strings.Contains(err.Error(), "plan9/arm") || !strings.Contains(err.Error(), "AIOPS_TEST_DSN") {
		t.Errorf("pinned = %v, want the platform and AIOPS_TEST_DSN", err)
	}
	if a, err := pinned("linux/amd64"); err != nil || len(a.sha256) != 64 || !strings.HasPrefix(a.url, "https://") {
		t.Errorf("pinned = %+v, %v", a, err)
	}
}

// A program of the archive that fails is reported with what it wrote, and leaves nothing.
func TestAServerThatFailsIsReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the programs of the case are shell scripts")
	}
	for _, c := range []struct{ name, initdb, postgres, tmp, want string }{
		{"initdb", "echo no locale; exit 1", "", "", "no locale"},
		{"no server", "exit 0", "", "", "postgres"},
		{"the server", "exit 0", "echo no memory >&2; exit 1", "", "no memory"},
		{"a long TMPDIR", "exit 0", "", strings.Repeat("d", 90), "TMPDIR"},
	} {
		t.Run(c.name, func(t *testing.T) {
			bin, tmp := t.TempDir(), filepath.Join(t.TempDir(), c.tmp)
			if err := os.MkdirAll(tmp, 0o700); err != nil {
				t.Fatal(err)
			}
			if c.tmp == "" { // the directory of a subtest has a long name
				var err error
				if tmp, err = os.MkdirTemp("", "e"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(tmp) })
			}
			t.Setenv("TMPDIR", tmp)
			for name, script := range map[string]string{"initdb": c.initdb, "postgres": c.postgres} {
				if script != "" {
					if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, _, err := run(t.Context(), bin); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("run = %v, want an error with %q", err, c.want)
			}
			if got := names(t, tmp); len(got) != 0 {
				t.Errorf("it left %q", got)
			}
		})
	}
}

// tree returns pid and every process under it, and running which of pids still run.
func tree(t *testing.T, pid string) []string {
	t.Helper()
	all := []string{pid}
	b, err := os.ReadFile("/proc/" + pid + "/task/" + pid + "/children")
	if err != nil {
		t.Fatal(err)
	}
	for _, child := range strings.Fields(string(b)) {
		all = append(all, tree(t, child)...)
	}
	return all
}

func running(pids []string) (left []string) {
	for _, pid := range pids {
		if b, err := os.ReadFile("/proc/" + pid + "/stat"); err == nil && !strings.Contains(string(b), ") Z ") {
			left = append(left, pid)
		}
	}
	return left
}

func serverOf(t *testing.T, dsn string) (dir, pid string) {
	t.Helper()
	c, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(c.Host), "data", "postmaster.pid"))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(c.Host), strings.Fields(string(b))[0]
}

func needEmbedded(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") != "" && os.Getenv("AIOPS_TEST_EMBEDDED") != "1" {
		t.Skip("set AIOPS_TEST_EMBEDDED=1 to run the archive, which this fetches")
	}
}

// stop ends the server and its processes with a session open, and removes its directory;
// a server that ended before it is an error with its log. The server takes no TCP.
func TestStopLeavesNoProcess(t *testing.T) {
	needEmbedded(t)
	libs := t.TempDir()
	if err := os.WriteFile(filepath.Join(libs, "libz.so.1"), []byte("no library"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LD_LIBRARY_PATH", libs) // the server takes nothing of the caller's environment
	t.Setenv("PGPORT", "1")
	for _, crash := range []bool{false, true} {
		dsn, stop, err := Start(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version, listen, zone string
		if err := conn.QueryRow(t.Context(), "SELECT current_setting('server_version'), current_setting('listen_addresses'), current_setting('TimeZone')").Scan(&version, &listen, &zone); err != nil ||
			version != "16.15" || listen != "" || zone != "UTC" {
			t.Errorf("version %q, listen_addresses %q, TimeZone %q: %v", version, listen, zone, err)
		}
		dir, pid := serverOf(t, dsn)
		pids := tree(t, pid)
		if len(pids) < 3 {
			t.Fatalf("the server has the processes %q, and the case sees none of its own", pids)
		}
		if info, err := os.Stat(filepath.Join(dir, "s")); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("the directory of the socket: %v, %v", info, err)
		}
		if crash {
			n, err := strconv.Atoi(pid)
			if err != nil {
				t.Fatal(err)
			}
			server, err := os.FindProcess(n)
			if err == nil {
				err = server.Kill()
			}
			if err != nil {
				t.Fatal(err)
			}
			for limit := time.Now().Add(20 * time.Second); len(running(pids)) != 0 && time.Now().Before(limit); {
				time.Sleep(20 * time.Millisecond)
			}
		}
		if err := stop(t.Context()); crash != (err != nil) || crash && !strings.Contains(err.Error(), "ready to accept connections") {
			t.Errorf("stop after a crash %t = %v", crash, err)
		}
		if err := stop(t.Context()); crash != (err != nil) {
			t.Errorf("a second stop = %v", err)
		}
		if left := running(pids); len(left) != 0 {
			t.Errorf("the processes %q still run", left)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", dir, err)
		}
	}
}

// A test process that ends without a stop, as past its deadline, takes its server along.
func TestServerEndsWithItsProcess(t *testing.T) {
	needEmbedded(t)
	const child = "AIOPS_EMBEDDED_CHILD"
	if os.Getenv(child) != "" {
		dsn, _, err := Start(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, pid := serverOf(t, dsn)
		fmt.Printf("server %s\n", strings.Join(tree(t, pid), " "))
		os.Exit(0)
	}
	tmp, err := os.MkdirTemp("", "e")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	cmd := exec.Command(os.Args[0], "-test.run=^TestServerEndsWithItsProcess$")
	cmd.Env = append(os.Environ(), child+"=1", "TMPDIR="+tmp)
	out, err := cmd.CombinedOutput()
	_, line, ok := strings.Cut(string(out), "server ")
	pids := strings.Fields(line)
	if err != nil || !ok || len(pids) < 3 {
		t.Fatalf("the other process = %v:\n%s", err, out)
	}
	for limit := time.Now().Add(20 * time.Second); len(running(pids)) != 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf("the processes %q still run", running(pids))
		}
	}
}
