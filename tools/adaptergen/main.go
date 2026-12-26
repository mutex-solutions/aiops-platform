// SPDX-License-Identifier: Apache-2.0

// Command adaptergen is the adapter generator of ADR-063 decision 13, which maintainers and
// the parity check run as `go run ./tools/adaptergen [-write] <repository root>`. It
// fetches the one compiler of ADR-063 decision 45, the release v36.2 of the proto
// compiler, by version and by the SHA-256 of its archive and of its binary, into a
// temporary directory that it removes; it builds protoc-gen-go there from the module
// cache at the pin of the root module, under no go.work and no GOFLAGS of the machine; and
// it runs the compiler over every .proto file of the repository outside testdata, from
// the roots of tools/proto-roots.txt with relative paths, so the files it writes name no
// local path. protoc-gen-go writes the Go wire types (*.pb.go), each import path given as
// an M option, and the generator writes the service glue of every service from the
// descriptor set (zz_*.go) on the public API of grpc-go, which it names in what it writes
// and does not import.
//
// With no flag it is the parity check: it fails on a committed file that differs from
// what it writes now, on one that is missing and on a stray, a file that carries the
// header of protoc-gen-go or of this generator and that it does not write. With -write it
// writes the files and removes the strays.
//
// For the proto of a definition marked contrib, sdk/def/<name>/v<N>/<name>.proto, it
// also writes the adapter of the definition, zz_adapter.go, from the proto, the
// definition.yaml beside it and the Go interfaces of the definition package, into the
// package of its Go, sdk/remote/def/<name>/v<N> (ADR-063 decisions 13 and 44). Where that
// package holds a file adapter.go, written by hand, zz_adapter.go has what every adapter has, and
// that file maps the messages, by the functions of zz_messages.go where it calls them. For one
// marked callback it writes zz_callback.go there, the wire form of its callbacks, over which
// a file written by hand maps the Go interface (ADR-064 decision 39). One marked both has both, and
// two services: that of its contribution, and then that of its callbacks (ADR-048 decision 16). For one that owns a hook
// marked remote, yes or raw, it writes zz_listener.go, both halves of a remote listener (ADR-066
// decision 7). The proto of a test definition, test/dist/def/<name>/v<N>/<name>.proto, marked callback, has its wire
// types and glue in the wire directory of the tests, test/remotewire/<name>/v<N>, and
// neither: probe listens too, and its client and its kernel side are written by hand
// (ADR-041 decision 13; ADR-054 decision 56; ADR-063 decision 51). Only the release archive for linux/amd64 was
// read, so it refuses every other platform (ADR-063 decision 37, note of 2026-11-30).
//
// It writes the Python output too (ADR-048 decision 31; ADR-063 decision 30, its note of
// 2026-11-30; G4-D7 to G4-D10): the compiler's Python message modules, kept unchanged at
// their mapped paths under python/, the glue of the protocol, and one module per definition
// and major, whose names follow tools/internal/pynames.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/token"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// mp is the path of the root module.
const mp = "github.com/mutex-solutions/aiops-platform"

// release is a compiler release: where it is fetched from and the SHA-256 of its archive
// and of the binary bin/protoc in it.
type release struct{ url, archive, binary string }

// compiler is the release of ADR-063 decision 45 as section 10.2 of the licence record
// read it. A test points it at a server of its own.
var compiler = release{
	url:     "https://github.com/protocolbuffers/protobuf/releases/download/v36.2/protoc-36.2-linux-x86_64.zip",
	archive: "121f6c7afe1d4d0e3ea6aab9432038599250134cbf4474cb1167d2c7decd4278",
	binary:  "f6ee22d65361338459208da8bff801c9ca689741cba9187b34990dd45198f864",
}

func main() {
	write := flag.Bool("write", false, "write the generated files and remove the strays, in place of the parity check")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, "usage: adaptergen [-write] <repository root>") }
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	// An interrupt or a SIGTERM cancels the run, which ends the fetch, the build and the
	// compiler, so that run removes its temporary directory, which holds the work
	// directory of the build, before the process exits.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, flag.Arg(0), *write)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "adaptergen:", err)
		os.Exit(1)
	}
}

// run generates every file into a temporary directory that it removes whatever happens,
// and checks the files of root against them, or writes them with write.
func run(ctx context.Context, root string, write bool) error {
	tmp, err := os.MkdirTemp("", "adaptergen-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	gen, err := generate(ctx, root, tmp)
	if err != nil {
		return err
	}
	return parity(root, gen, write)
}

// generate returns each file that the compiler, protoc-gen-go and the glue writer write
// for the .proto files of root, by its slash path in root, working in tmp.
func generate(ctx context.Context, root, tmp string) (map[string][]byte, error) {
	// The compiler reads google/protobuf/descriptor.proto, and so any import, from the
	// directory of its binary, the include directory there and the include directory of
	// its parent too, so the binary is in tmp/bin, where all three are in tmp, which holds
	// no include (ADR-054 decision 39).
	bin := filepath.Join(tmp, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		return nil, err
	}
	protoc, err := fetchCompiler(ctx, nil, compiler, runtime.GOOS, runtime.GOARCH, bin)
	if err != nil {
		return nil, err
	}
	// protoc-gen-go is built at the pin of the root module, under no go.work and no GOFLAGS
	// of the machine, and the go command keeps its work directory in tmp, which run removes
	// when a signal kills the command too.
	plugin := filepath.Join(tmp, "protoc-gen-go")
	build := exec.CommandContext(ctx, "go", "build", "-o", plugin, "google.golang.org/protobuf/cmd/protoc-gen-go")
	build.Dir, build.Env = root, append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly", "GOTMPDIR="+tmp)
	if out, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build protoc-gen-go at the pin of the root module: %v\n%s", err, out)
	}
	files, err := protoFiles(root)
	if err != nil {
		return nil, err
	}
	roots, err := protoRoots(root)
	if err != nil {
		return nil, err
	}
	out, set := filepath.Join(tmp, "out"), filepath.Join(tmp, "set.pb")
	py := filepath.Join(tmp, "py")
	if err := os.Mkdir(out, 0o700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(py, 0o700); err != nil {
		return nil, err
	}
	args, err := protocArgs(roots, files, plugin, out, py, set)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, protoc, args...)
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("protoc: %v\n%s", err, b)
	}
	gen := map[string][]byte{}
	err = filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(out, p)
		gen[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(set)
	if err != nil {
		return nil, err
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(b, &fds); err != nil {
		return nil, err
	}
	// The Python of the same run: the compiler's message modules, which it wrote under py
	// and the generator keeps at their mapped paths, and what the generator writes from the
	// descriptor set (G4-D7).
	compiled := map[string][]byte{}
	err = filepath.WalkDir(py, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(py, p)
		compiled[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		return nil, err
	}
	python, err := pythonFiles(root, &fds, compiled)
	if err != nil {
		return nil, err
	}
	for p, b := range python {
		gen[p] = b
	}
	glued, err := glue(&fds)
	for p, b := range glued {
		gen[p] = b
	}
	if err != nil {
		return nil, err
	}
	for _, f := range fds.File {
		if !strings.HasPrefix(f.GetName(), "sdk/def/") {
			continue
		}
		d, files, err := definitionOf(root, f)
		if err != nil {
			return nil, err
		}
		// A definition marked no whose hook is marked remote has its listeners alone.
		imp, _, _ := goPackage(f.GetName())
		home := strings.TrimPrefix(imp, mp+"/")
		keep := func(name string, b []byte, wrong error) {
			gen[home+name], err = b, errors.Join(err, wrong)
		}
		by := filepath.Join(root, filepath.FromSlash(home), "adapter.go")
		_, none := os.Stat(by)
		switch {
		case !d.Contrib():
		case none == nil:
			b, err := named(f, d)
			keep("/zz_adapter.go", b, err)
		default:
			b, err := adapter(f, d, files)
			keep("/zz_adapter.go", b, err)
		}
		if d.Callback() {
			b, err := callback(f, d)
			keep("/zz_callback.go", b, err)
		}
		if none == nil {
			load := func(at string) ([]*ast.File, error) {
				return packageOf(filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(at, mp+"/"))))
			}
			if b, err := messages(f, d, files, by, load); b != nil || err != nil {
				keep("/zz_messages.go", b, err)
			}
		}
		if len(remoteHooks(d)) > 0 {
			b, err := listener(f, d, files)
			keep("/zz_listener.go", b, err)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := once(gen); err != nil {
		return nil, err
	}
	return gen, nil
}

// protoFiles lists the .proto files of root outside a testdata directory, by slash path.
func protoFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && skipped(root, p) {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".proto") {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(files)
	return files, err
}

// skip are the directories that the generator reads nothing under, at any depth, those
// that no walk of make check reads: .git, and testdata, whose packages U2 refuses to
// import. A directory named node_modules, which the go command builds, is read as any
// other, and so is one named .claude, which an import path can name, but at the root of
// the repository, where it may hold other working copies of the repository (skipped).
var skip = map[string]bool{".git": true, "testdata": true}

// skipped says whether a walk of the repository at root skips the directory p: the
// directories of skip, and at the root the .claude of a working copy and the .python of the
// per-checkout venv and wheel directory of the Makefile, which holds a second copy of every
// generated file and which no walk of make check reads (G4-D45).
func skipped(root, p string) bool {
	return p != root && (skip[filepath.Base(p)] || p == filepath.Join(root, ".claude") || p == filepath.Join(root, ".python"))
}

// protoRoots reads the roots of tools/proto-roots.txt, which the import boundary U2 reads
// too (ADR-054 decision 39).
func protoRoots(root string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(root, "tools", "proto-roots.txt"))
	var roots []string
	for _, l := range strings.Split(string(b), "\n") {
		l, _, _ = strings.Cut(l, "#")
		if l = strings.TrimSpace(l); l != "" {
			roots = append(roots, l)
		}
	}
	if err == nil && len(roots) == 0 {
		err = fmt.Errorf("tools/proto-roots.txt names no root")
	}
	return roots, err
}

// protocArgs are the arguments of the compiler, run in the repository root: the roots
// and the files as relative paths, so that a source comment of a generated file names a
// repository path only; the descriptor set at set; protoc-gen-go at plugin, writing under
// out by import path with the module prefix left out, the import path and package name of
// each file given by an M option, since no file carries go_package (ADR-063 decision 6);
// and the compiler's own Python under py (ADR-048 decision 31; G4-D7).
func protocArgs(roots, files []string, plugin, out, py, set string) ([]string, error) {
	var args []string
	for _, r := range roots {
		args = append(args, "-I"+r)
	}
	args = append(args, "--plugin=protoc-gen-go="+plugin, "--go_out="+out, "--go_opt=module="+mp, "--python_out="+py, "--descriptor_set_out="+set)
	for _, f := range files {
		imp, name, err := goPackage(f)
		if err != nil {
			return nil, err
		}
		args = append(args, "--go_opt=M"+f+"="+imp+";"+name)
	}
	return append(args, files...), nil
}

// goPackage is the Go import path and package name of the generated Go of the .proto
// file f: the package of its directory under sdk/remote, named after the directory, or,
// for a directory that names a major (v0), after its parent and the major, as remotev0;
// and for the proto of a definition, sdk/def/<name>/v<N>/<name>.proto, the package
// sdk/remote/def/<name>/v<N>, named <name> (ADR-063 decision 44; ADR-041 decision 35,
// addition of 2026-11-30); and for the proto of a test definition,
// test/dist/def/<name>/v<N>/<name>.proto, the package test/remotewire/<name>/v<N> of the
// wire directory of the tests, named <name> (ADR-054 decision 56 and ADR-063 decision 51,
// their notes of 2026-12-05). A file in the root package of sdk/remote, which is written by
// hand, is refused. A name under which Go does not import the package is refused:
// main, a program, which does not build without a func main; documentation, whose files
// go/build and the go command ignore; init, which an import must rename; and a keyword of
// Go, the blank identifier or any other name that is no identifier, which no package
// clause takes. So is a file for which the generator would write a Go file that Go does
// not build on every platform, <file>.pb.go or zz_<file>_glue.go (everywhere).
func goPackage(f string) (string, string, error) {
	dir := filepath.ToSlash(filepath.Dir(f))
	imp, name := mp+"/"+dir, filepath.Base(dir)
	seg := strings.Split(dir, "/")
	n := len(seg)
	def, home := n > 2 && major(seg[n-1]) && filepath.Base(f) == seg[n-2]+".proto", strings.Join(seg[:max(n-2, 0)], "/")
	if def && home == "sdk/def" {
		imp, name = mp+"/sdk/remote/def/"+seg[n-2]+"/"+seg[n-1], seg[n-2]
	} else if def && home == "test/dist/def" {
		imp, name = mp+"/test/remotewire/"+seg[n-2]+"/"+seg[n-1], seg[n-2]
	} else if dir == "sdk/remote" {
		return "", "", fmt.Errorf("%s: no Go package for a .proto file in the root package of sdk/remote, which is written by hand and holds no generated Go: the Go of a .proto file lives in a directory under sdk/remote", f)
	} else if !strings.HasPrefix(dir, "sdk/remote/") {
		return "", "", fmt.Errorf("%s: no Go package for a .proto file outside sdk/remote, the proto of a definition, sdk/def/<name>/v<N>/<name>.proto, and that of a test definition, test/dist/def/<name>/v<N>/<name>.proto (ADR-063 decisions 44 and 51; ADR-054 decision 56)", f)
	} else if major(name) {
		name = filepath.Base(filepath.Dir(dir)) + name
	}
	if why, ok := map[string]string{
		"main":          "a program, which does not build without a func main and which no package imports",
		"documentation": "whose files go/build and the go command ignore, so that every import of it fails",
		"init":          "which an import must give another name, since init must be a func",
		"_":             "the blank identifier, which no package clause takes",
	}[name]; ok || !token.IsIdentifier(name) {
		return "", "", fmt.Errorf("%s: its Go package would be named %s, %s", f, name, cmp.Or(why, "a keyword of Go or no identifier, which no package clause takes"))
	}
	base := strings.TrimSuffix(filepath.Base(f), ".proto")
	for _, n := range []string{base + ".pb.go", "zz_" + base + "_glue.go"} {
		if !everywhere(n) {
			return "", "", fmt.Errorf("%s: Go would not build %s, a file that the generator writes for it, on every platform: go/build ignores a name that starts with . or _, and reads a GOOS or a GOARCH after the last _ of the part before the first dot as a constraint", f, n)
		}
	}
	return imp, name, nil
}

// everywhere reports whether go/build builds a Go file of the name on every platform: on
// two that differ in their GOOS and their GOARCH, so that a name that reads either as a
// constraint fails on one of them. Neither name that the generator writes for a .proto
// file ends in _test.go, nor does zz_adapter.go, zz_callback.go or zz_listener.go.
func everywhere(name string) bool {
	for _, p := range [][2]string{{"linux", "amd64"}, {"windows", "arm64"}} {
		ctx := build.Context{GOOS: p[0], GOARCH: p[1], Compiler: "gc",
			OpenFile: func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("package p\n")), nil }}
		if ok, err := ctx.MatchFile(".", name); !ok || err != nil {
			return false
		}
	}
	return true
}

// major reports whether s names a major, v and digits.
func major(s string) bool {
	return len(s) > 1 && s[0] == 'v' && strings.Trim(s[1:], "0123456789") == ""
}
