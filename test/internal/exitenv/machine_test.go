// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// TestInterpreterBindsLiteralRoot checks that a bracket in the interpreter root is a
// literal path, not a glob: the pinned modules resolve, a dependency outside the root
// is bound, and the site directory of the pinned wheels is not (G5-D12).
func TestInterpreterBindsLiteralRoot(t *testing.T) {
	do := func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "py[1]")
		site := filepath.Join(root, "lib", "python3.12", "site-packages")
		python := filepath.Join(root, "bin", "python3.12")
		writeDynamicELF(t, python, "libfixture.so")
		for _, p := range []string{
			filepath.Join(site, "grpc", "_cython", "cygrpc.abc.so"),
			filepath.Join(site, "google", "_upb", "_message.xyz.so"),
		} {
			writeDynamicELF(t, p, "libfixture.so")
		}
		bin := filepath.Join(base, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		const stub = "#!/bin/sh\nprintf '\\t/lib/x86_64-linux-gnu/libfixture.so (0x0000000000000000)\\n'\n"
		if err := os.WriteFile(filepath.Join(bin, "ldd"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		const lib = "/lib/x86_64-linux-gnu/libfixture.so"
		wantPaths := []string{root, lib}
		slices.Sort(wantPaths)
		got := InterpreterBinds(t, root, python)
		if want := Bound(wantPaths...); !slices.Equal(got, want) {
			t.Errorf("InterpreterBinds = %q; want %q", got, want)
		}
		for _, arg := range got {
			if strings.Contains(arg, site) {
				t.Errorf("InterpreterBinds bound the development site directory: %s", arg)
			}
		}
	}
	expectfail.Test(t, "InterpreterBinds treats the interpreter site path as a glob", do)
}

// writeDynamicELF writes a minimal 64-bit little-endian ELF with one DT_NEEDED entry,
// so that libraries reads its dependencies through ldd without a compiler, a host
// binary or the network.
func writeDynamicELF(t testing.TB, path, needed string) {
	t.Helper()
	dynstr := append([]byte{0}, append([]byte(needed), 0)...)
	dyn := make([]byte, 32)
	bo := binary.LittleEndian
	bo.PutUint64(dyn[0:8], uint64(elf.DT_NEEDED))
	bo.PutUint64(dyn[8:16], 1)
	dynOff := 64 + len(dynstr)
	shOff := dynOff + len(dyn)
	buf := make([]byte, shOff+3*64)
	copy(buf[0:4], []byte{0x7f, 'E', 'L', 'F'})
	buf[4], buf[5], buf[6] = 2, 1, 1
	bo.PutUint16(buf[16:], uint16(elf.ET_DYN))
	bo.PutUint16(buf[18:], uint16(elf.EM_X86_64))
	bo.PutUint32(buf[20:], 1)
	bo.PutUint64(buf[40:], uint64(shOff))
	bo.PutUint16(buf[52:], 64)
	bo.PutUint16(buf[58:], 64)
	bo.PutUint16(buf[60:], 3)
	copy(buf[64:], dynstr)
	copy(buf[dynOff:], dyn)
	section := func(i int, typ elf.SectionType, off, size uint64, link uint32, align, entsize uint64) {
		b := buf[shOff+i*64:]
		bo.PutUint32(b[4:], uint32(typ))
		bo.PutUint64(b[24:], off)
		bo.PutUint64(b[32:], size)
		bo.PutUint32(b[40:], link)
		bo.PutUint64(b[48:], align)
		bo.PutUint64(b[56:], entsize)
	}
	section(1, elf.SHT_STRTAB, 64, uint64(len(dynstr)), 0, 1, 0)
	section(2, elf.SHT_DYNAMIC, uint64(dynOff), 32, 1, 8, 16)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}
