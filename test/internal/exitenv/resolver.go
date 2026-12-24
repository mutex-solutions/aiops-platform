// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The seven Ubuntu 24.04 amd64 packages of licence record 11.4. Nothing
// from them enters a built image or the host installation (G5-D11).
var resolverPins = []struct{ file, sum string }{
	{"i/iptables/iptables_1.8.10-3ubuntu2_amd64.deb", "d341e8ffc42ca035f5aa0fd9a798c8d2b2edb019225dc11f4dac16edf9c57840"},
	{"i/iptables/libxtables12_1.8.10-3ubuntu2_amd64.deb", "c94063499d1b0b336f39607107efb7de95d52a5d4e7e6a9368a5f7308f05b714"},
	{"libm/libmnl/libmnl0_1.0.5-2build1_amd64.deb", "5170658bf0eaf54a8c7d53061ca6b47a6cf33a83543a75fa521de7046cb7197a"},
	{"libn/libnftnl/libnftnl11_1.2.6-2build1_amd64.deb", "e5bde5c9cbb95082700011f0b7ef2c0a41900b0a9fd7434f6e90448e2a7b4e50"},
	{"libn/libnetfilter-conntrack/libnetfilter-conntrack3_1.0.9-6build1_amd64.deb", "6d32a4c4618eb7d6c0d989591d28637a9acdfa86dfe22e42e9ac9cc25d882a97"},
	{"libn/libnfnetlink/libnfnetlink0_1.0.2-2build1_amd64.deb", "f557a287af2ca00df5dbf632c6b77d77479139ffb51c83e3de9766eb609b5d63"},
	{"g/glibc/libc6_2.39-0ubuntu8_amd64.deb", "af36c7ac770770fe3d3c10e85d6bc538e76e57570ba7db7d397fb9f654783ef3"},
}

// ResolverFiles returns read-only mounts for the two disposable engines.
// Use the verified package bytes as dpkg-deb's input, not a second read
// of a shared path. The caller may reuse the cache, not the unpacked tree.
func ResolverFiles(t *testing.T, cache string) []string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{cache, filepath.Join(dir, "lib"), filepath.Join(dir, "xtables")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const lib = "usr/lib/x86_64-linux-gnu/"
	files := map[string]string{
		"usr/sbin/xtables-nft-multi":            "iptables",
		lib + "libxtables.so.12.7.0":            "lib/libxtables.so.12",
		lib + "libmnl.so.0.2.0":                 "lib/libmnl.so.0",
		lib + "libnftnl.so.11.6.0":              "lib/libnftnl.so.11",
		lib + "libnetfilter_conntrack.so.3.8.0": "lib/libnetfilter_conntrack.so.3",
		lib + "libnfnetlink.so.0.2.0":           "lib/libnfnetlink.so.0",
		lib + "libc.so.6":                       "lib/libc.so.6",
		lib + "libm.so.6":                       "lib/libm.so.6",
		lib + "ld-linux-x86-64.so.2":            "ld-linux-x86-64.so.2",
	}
	aliases := map[string]string{}
	count := 0
	// dpkg-deb checks the size of its input, so a pipe is not enough.
	deb := filepath.Join(t.TempDir(), "input.deb")
	for _, p := range resolverPins {
		if err := os.WriteFile(deb, resolverPackage(t, cache, p.file, p.sum), 0o600); err != nil {
			t.Fatal(err)
		}
		data, err := exec.CommandContext(t.Context(), "dpkg-deb", "--fsys-tarfile", deb).Output()
		if err != nil {
			t.Fatalf("read %s: %v", p.file, err)
		}
		for tr := tar.NewReader(bytes.NewReader(data)); ; {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			key := strings.TrimPrefix(h.Name, "./")
			dst := files[key]
			if leaf, ok := strings.CutPrefix(key, lib+"xtables/"); ok && strings.HasSuffix(leaf, ".so") && filepath.Base(leaf) == leaf {
				dst = "xtables/" + leaf
				if h.Typeflag == tar.TypeSymlink {
					aliases[dst] = h.Linkname
					continue
				}
			}
			if dst == "" {
				continue
			}
			b, err := io.ReadAll(tr)
			if err != nil || !h.FileInfo().Mode().IsRegular() || !bytes.HasPrefix(b, []byte("\x7fELF")) {
				t.Fatalf("%s: expected an ELF file: %v", key, err)
			}
			mode := os.FileMode(0o444)
			if !strings.Contains(dst, "/") {
				mode = 0o555
			}
			if err := os.WriteFile(filepath.Join(dir, dst), b, mode); err != nil {
				t.Fatal(err)
			}
			count++
			delete(files, key)
		}
	}
	if count != 125 || len(aliases) != 6 || len(files) != 0 {
		t.Fatalf("resolver: %d files, %d links, missing %v", count, len(aliases), files)
	}
	for dst, target := range aliases {
		info, err := os.Lstat(filepath.Join(dir, "xtables", target))
		if err != nil || !info.Mode().IsRegular() || filepath.Base(target) != target {
			t.Fatalf("resolver alias %s to %s: %v", dst, target, err)
		}
		if err := os.Symlink(target, filepath.Join(dir, dst)); err != nil {
			t.Fatal(err)
		}
	}
	var mounts []string
	for _, m := range [][2]string{{"iptables", "/bin/iptables"}, {"ld-linux-x86-64.so.2", "/lib64/ld-linux-x86-64.so.2"},
		{"lib", "/lib/x86_64-linux-gnu"}, {"xtables", "/usr/lib/x86_64-linux-gnu/xtables"}} {
		mounts = append(mounts, "--mount", "type=bind,readonly,src="+filepath.Join(dir, m[0])+",dst="+m[1])
	}
	return mounts
}

func resolverPackage(t *testing.T, cache, file, sum string) []byte {
	t.Helper()
	path := filepath.Join(cache, filepath.Base(file))
	if b, err := os.ReadFile(path); err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == sum {
		return b
	}
	f, err := os.CreateTemp(cache, ".deb-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	// Into the file, where curl begins again after a transfer that was cut off.
	err = errors.Join(f.Close(), exec.CommandContext(t.Context(), "curl", "-fsSL", "--max-time", "120", "--retry", "5", "--retry-all-errors",
		"-o", f.Name(), "https://archive.ubuntu.com/ubuntu/pool/main/"+file).Run())
	b, read := os.ReadFile(f.Name())
	if err := errors.Join(err, read); err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != sum {
		t.Fatalf("resolver: could not fetch %s at SHA-256 %s: %v", file, sum, err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		t.Fatal(err)
	}
	return b
}
