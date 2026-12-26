// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"flag"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

var update = flag.Bool("update", false, "write the golden file of the glue")

// archive returns a zip that holds files.
func archive(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range sortedKeys(files) {
		f, err := w.Create(name)
		if err == nil {
			_, err = f.Write([]byte(files[name]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// serve serves body at every path and counts the requests.
func serve(t testing.TB, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// The fetch of the compiler (ADR-063 decision 45; ADR-063 decision 37, note of 2026-11-30): the
// archive of the pinned release is fetched by its version and checked against the
// SHA-256 of the archive and of bin/protoc in it, and bin/protoc alone is written, never
// include/. Another archive, another binary and another platform than linux/amd64, the
// one archive that was read, are refused with nothing written, the last before any
// request. No case reaches the network: the server is the test's own.
func TestFetch(t *testing.T) {
	zipped := archive(t, map[string]string{"bin/protoc": "the compiler", "include/google/protobuf/empty.proto": "syntax = \"proto3\";\n", "readme.txt": "a release\n"})
	bare := archive(t, map[string]string{"readme.txt": "a release\n"})
	for _, tc := range []struct {
		name         string
		body         []byte
		r            func(url string) release
		goos, goarch string
		want         string // a part of the error, or "" for none
	}{
		{"the pinned archive", zipped, func(u string) release { return release{u, sha(zipped), sha([]byte("the compiler"))} }, "linux", "amd64", ""},
		{"an archive of another SHA-256", zipped, func(u string) release { return release{u, sha([]byte("another")), sha([]byte("the compiler"))} }, "linux", "amd64",
			"the archive has SHA-256 " + sha(zipped) + ", and the release that was read has " + sha([]byte("another"))},
		{"a binary of another SHA-256", zipped, func(u string) release { return release{u, sha(zipped), sha([]byte("another"))} }, "linux", "amd64",
			"bin/protoc has SHA-256 " + sha([]byte("the compiler")) + ", and the release that was read has " + sha([]byte("another"))},
		{"an archive that holds no compiler", bare, func(u string) release { return release{u, sha(bare), sha([]byte("the compiler"))} }, "linux", "amd64",
			"the archive holds no bin/protoc"},
		{"another platform", zipped, func(u string) release { return release{u, sha(zipped), sha([]byte("the compiler"))} }, "darwin", "arm64",
			"the compiler release was read for linux/amd64 only, and this is darwin/arm64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, n := serve(t, tc.body)
			dir := t.TempDir()
			p, err := fetchCompiler(context.Background(), srv.Client(), tc.r(srv.URL+"/protoc-36.2-linux-x86_64.zip"), tc.goos, tc.goarch, dir)
			entries, _ := os.ReadDir(dir)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || len(entries) > 0 {
					t.Errorf("err %v, %d files written, want %q and none", err, len(entries), tc.want)
				}
				if tc.goos != "linux" && n.Load() > 0 {
					t.Errorf("another platform made %d requests", n.Load())
				}
				return
			}
			b, rerr := os.ReadFile(p)
			st, serr := os.Stat(p)
			if err != nil || rerr != nil || serr != nil || string(b) != "the compiler" || st.Mode().Perm()&0o100 == 0 || len(entries) != 1 {
				t.Errorf("fetch: %q, %v; it wrote %q (%v, %v) and %d files", p, err, b, rerr, serr, len(entries))
			}
		})
	}
}

// fakeCompiler points the compiler at a server of the test that serves an archive whose
// bin/protoc is script, a shell script, for the rest of the test.
func fakeCompiler(t testing.TB, script string) {
	t.Helper()
	zipped := archive(t, map[string]string{"bin/protoc": script})
	srv, _ := serve(t, zipped)
	old := compiler
	compiler = release{srv.URL + "/protoc-36.2-linux-x86_64.zip", sha(zipped), sha([]byte(script))}
	t.Cleanup(func() { compiler = old })
}

// pluginRoot writes a root whose module requires the message library at the pin of the
// repository, so that the generator builds protoc-gen-go in it from the module cache, with
// the go.sum of the repository, the roots file, the Majors declaration of sdk/remote that
// the glue of the protocol reads (G4-D9), and files.
func pluginRoot(t testing.TB, files map[string]string) string {
	t.Helper()
	sum, err := os.ReadFile(filepath.Join("..", "..", "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	files["go.mod"] = "module example.test/r\n\ngo 1.26.0\n\nrequire google.golang.org/protobuf v1.36.11\n"
	files["go.sum"], files["tools/proto-roots.txt"] = string(sum), ".\n"
	files["sdk/remote/remote.go"] = "package remote\n\n// Majors returns the majors of the protocol.\nfunc Majors() []uint32 { return []uint32{0} }\n"
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The generated files depend on the pins of the repository alone (ADR-063 decision 45;
// ADR-054 decision 39). protoc-gen-go is built at the pin of the root module, under no
// go.work and no GOFLAGS of the machine, which could select another version of the
// message library. The compiler reads google/protobuf/descriptor.proto, and so any
// import, from three default roots beside those it is given: the directory of its binary,
// the include directory there and the include directory of its parent; so the binary sits
// two directories down in the generator's own temporary directory, where nothing writes
// an include, and not directly in it, whose parent is $TMPDIR. The compiler of each case
// is a script that runs the protoc-gen-go it is given with --version, writes its own path
// and fails.
func TestGenerateReadsNothingOfTheMachine(t *testing.T) {
	const workspace = "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"protoc-gen-go of the machine\") }\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		env   string // GOFLAGS, where the case sets it
	}{
		{"protoc-gen-go under a go.work", map[string]string{"go.work": "go 1.26.0\n\nuse .\n\nreplace google.golang.org/protobuf => ./fake\n",
			"fake/go.mod": "module google.golang.org/protobuf\n\ngo 1.26.0\n", "fake/cmd/protoc-gen-go/main.go": workspace}, ""},
		{"protoc-gen-go under GOFLAGS that name another go.mod", map[string]string{
			"alt.mod":     "module example.test/r\n\ngo 1.26.0\n\nrequire google.golang.org/protobuf v1.36.11\n\nreplace google.golang.org/protobuf => ./fake\n",
			"fake/go.mod": "module google.golang.org/protobuf\n\ngo 1.26.0\n", "fake/cmd/protoc-gen-go/main.go": workspace}, "-modfile=alt.mod"},
		{"the default roots of the compiler", map[string]string{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := pluginRoot(t, tc.files)
			if tc.env != "" {
				t.Setenv("GOFLAGS", tc.env)
			}
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			t.Setenv("GOPROXY", "off")
			fakeCompiler(t, "#!/bin/sh\nfor a; do case $a in --plugin=protoc-gen-go=*) \"${a#--plugin=protoc-gen-go=}\" --version;; esac; done\necho \"protoc at $0\"\nexit 1\n")
			err := run(context.Background(), root, false)
			if err == nil || !strings.Contains(err.Error(), "protoc-gen-go v1.36.11\n") {
				t.Fatalf("the run: %v; want the protoc-gen-go of the pin, v1.36.11", err)
			}
			_, at, _ := strings.Cut(err.Error(), "protoc at ")
			rel, rerr := filepath.Rel(tmp, strings.TrimSpace(at))
			if parts := strings.Split(filepath.ToSlash(rel), "/"); rerr != nil || len(parts) < 3 || !strings.HasPrefix(parts[0], "adaptergen-") {
				t.Errorf("the compiler ran at %s, whose default roots are not all in the generator's own directory under %s", at, tmp)
			}
		})
	}
}

// Go declares a name once in a package, and protoc-gen-go, the glue and the adapter of a
// definition each derive the names that they declare from the proto, so the generator
// refuses a name that two of its files of one Go package declare, or one declares twice,
// with the files and the name. A message StoreClient is the name of the client interface
// of a service Store, and the full method name of an rpc Get_X of Store is that of an rpc
// X of a service Store_Get. The compiler of each case is a script that writes the
// descriptor set of the case, from testdata/x.textproto, and wire types of the test with
// a type per message, as protoc-gen-go names them.
func TestNamesDeclaredOnce(t *testing.T) {
	const wire = "// Code generated by protoc-gen-go. DO NOT EDIT.\n// source: sdk/remote/x/x.proto\n\npackage x\n\ntype Req struct{}\n\ntype Res struct{}\n\ntype Res_Part struct{}\n"
	for _, tc := range []struct {
		name, types string // the case and the types that its wire types add
		edit        func(*descriptorpb.FileDescriptorSet)
		want        string
	}{
		{"a message named as the client interface of a service", "\ntype StoreClient struct{}\n", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].MessageType = append(s.File[0].MessageType, &descriptorpb.DescriptorProto{Name: proto.String("StoreClient")})
		}, "sdk/remote/x/x.pb.go and sdk/remote/x/zz_x_glue.go both declare StoreClient in one Go package"},
		{"two services whose full method names meet", "", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Method[0].Name = proto.String("Get_X")
			s.File[0].Service = append(s.File[0].Service, &descriptorpb.ServiceDescriptorProto{Name: proto.String("Store_Get"),
				Method: []*descriptorpb.MethodDescriptorProto{{Name: proto.String("X"), InputType: proto.String(".aiops.x.Req"), OutputType: proto.String(".aiops.x.Res")}}})
		}, "sdk/remote/x/zz_x_glue.go declares Store_Get_X_FullMethodName twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := glueSet(t)
			tc.edit(set)
			b, err := proto.Marshal(set)
			if err != nil {
				t.Fatal(err)
			}
			fixtures := t.TempDir()
			for name, content := range map[string][]byte{"set.pb": b, "x.pb.go": []byte(wire + tc.types)} {
				if err := os.WriteFile(filepath.Join(fixtures, name), content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			root := pluginRoot(t, map[string]string{})
			t.Setenv("TMPDIR", t.TempDir())
			t.Setenv("GOPROXY", "off")
			fakeCompiler(t, "#!/bin/sh\nfor a; do case $a in --go_out=*) out=${a#--go_out=};; --descriptor_set_out=*) set=${a#--descriptor_set_out=};; esac; done\n"+
				"mkdir -p \"$out/sdk/remote/x\" && cp '"+filepath.Join(fixtures, "x.pb.go")+"' \"$out/sdk/remote/x/x.pb.go\" && cp '"+filepath.Join(fixtures, "set.pb")+"' \"$set\"\n")
			if err := run(context.Background(), root, true); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the run: %v; want %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(root, "sdk", "remote", "x")); !os.IsNotExist(err) {
				t.Errorf("the run wrote the package into the root: %v", err)
			}
		})
	}
}

// The wire Go of a test definition (ADR-054 decision 56; ADR-063 decision 51; their notes
// of 2026-12-05): the generator gives the compiler the import path of the wire directory
// for test/dist/def/probe/v0/probe.proto, writes the wire types and the glue there, in
// test/remotewire/probe/v0, and no adapter, since the definition is marked callback,
// whose client and kernel side are test code (ADR-041 decision 13); and the parity check
// holds that directory, so a stray there fails it. The compiler is a script that checks
// the M option of the file, then writes the descriptor set of the case and wire types of
// the test where protoc-gen-go places them.
func TestTestDefinitionWire(t *testing.T) {
	const file, pdir, dir = "test/dist/def/probe/v0/probe.proto", "test/dist/def/probe/v0", "test/remotewire/probe/v0"
	msg := func(name string) *descriptorpb.DescriptorProto {
		return &descriptorpb.DescriptorProto{Name: proto.String(name), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("msg"), Number: proto.Int32(1),
			Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), JsonName: proto.String("msg")}}}
	}
	set, err := proto.Marshal(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{{Name: proto.String(file),
		Package: proto.String("aiops.test.probe.v0"), MessageType: []*descriptorpb.DescriptorProto{msg("EchoRequest"), msg("EchoReply")},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Probe"), Method: []*descriptorpb.MethodDescriptorProto{{Name: proto.String("Echo"),
			InputType: proto.String(".aiops.test.probe.v0.EchoRequest"), OutputType: proto.String(".aiops.test.probe.v0.EchoReply")}}}},
		Syntax: proto.String("proto3")}}})
	if err != nil {
		t.Fatal(err)
	}
	const wire = "// Code generated by protoc-gen-go. DO NOT EDIT.\n// source: " + file + "\n\npackage probe\n\ntype EchoRequest struct{}\n\ntype EchoReply struct{}\n"
	const compiled = "# Generated by the protocol buffer compiler.  DO NOT EDIT!\n# source: " + file + "\n"
	fixtures := t.TempDir()
	for name, content := range map[string][]byte{"set.pb": set, "probe.pb.go": []byte(wire), "probe_pb2.py": []byte(compiled)} {
		if err := os.WriteFile(filepath.Join(fixtures, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := pluginRoot(t, map[string]string{file: "syntax = \"proto3\";\n",
		"test/dist/def/probe/v0/definition.yaml": "key: probe\nversion: \"0.1\"\nstability: experimental\nclass: {provider: open, consumer: open}\nremote: callback\nsuite: 0\n"})
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GOPROXY", "off")
	fakeCompiler(t, "#!/bin/sh\nfor a; do case $a in --go_out=*) out=${a#--go_out=};; --descriptor_set_out=*) set=${a#--descriptor_set_out=};;\n"+
		"'--go_opt=M"+file+"="+mp+"/"+dir+";probe') m=1;; --python_out=*) py=${a#--python_out=};; esac; done\n"+
		"[ -n \"$m\" ] || { echo 'no M option of the import path of the wire directory'; exit 1; }\n"+
		"mkdir -p \"$out/"+dir+"\" \"$py/"+pdir+"\" && cp '"+filepath.Join(fixtures, "probe.pb.go")+"' \"$out/"+dir+"/probe.pb.go\" && cp '"+filepath.Join(fixtures, "probe_pb2.py")+"' \"$py/"+pdir+"/probe_pb2.py\" && cp '"+filepath.Join(fixtures, "set.pb")+"' \"$set\"\n")
	if err := run(context.Background(), root, true); err != nil {
		t.Fatalf("the run with -write: %v", err)
	}
	var written []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".go") &&
			(strings.HasPrefix(d.Name(), "zz_") || strings.HasSuffix(d.Name(), ".pb.go")) {
			rel, _ := filepath.Rel(root, p)
			written = append(written, filepath.ToSlash(rel))
		}
		return err
	})
	if want := []string{dir + "/probe.pb.go", dir + "/zz_probe_glue.go"}; !slices.Equal(written, want) {
		t.Errorf("the run wrote %q, want %q and no adapter", written, want)
	}
	if err := run(context.Background(), root, false); err != nil {
		t.Errorf("the parity check after -write: %v", err)
	}
	const stray = dir + "/zz_old_glue.go"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(stray)), []byte("// Code generated by adaptergen from "+file+". DO NOT EDIT.\n\npackage probe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), root, false); err == nil || !strings.Contains(err.Error(), stray+": a stray") {
		t.Errorf("the parity check with a stray in the wire directory: %v", err)
	}
}

// The generator works in a temporary directory that it removes whatever happens: a run
// whose fetch fails leaves nothing behind.
func TestRunLeavesNoTemporaryDirectory(t *testing.T) {
	srv, _ := serve(t, []byte("not the release"))
	root, tmp := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	defer func(r release) { compiler = r }(compiler)
	compiler.url = srv.URL + "/protoc-36.2-linux-x86_64.zip"
	err := run(context.Background(), root, false)
	left, _ := os.ReadDir(tmp)
	if err == nil || !strings.Contains(err.Error(), "the archive has SHA-256 "+sha([]byte("not the release"))) || len(left) > 0 {
		t.Errorf("err %v, and %d entries left in the temporary directory", err, len(left))
	}
}

// The parity check (ADR-063 decision 13): a committed file that differs from what the
// generator writes, a missing one and a stray, a file below the header of protoc-gen-go
// or of this generator that it does not write, each fail; -write writes the files and
// removes the strays. A file of another generator, as dist/modules.go, and a file under
// testdata are not this check's. A directory named node_modules, which the go command
// builds, is read as any other, and so is a directory named .claude, which an import path
// can name, but at the root of the repository, which may hold other working copies of
// the repository.
func TestParity(t *testing.T) {
	const glued = "// Code generated by adaptergen from sdk/remote/a/a.proto. DO NOT EDIT.\n\npackage a\n"
	const wire = "// The message.\n\n// Code generated by protoc-gen-go. DO NOT EDIT.\n// source: sdk/remote/a/a.proto\n\npackage a\n"
	gen := map[string][]byte{"sdk/remote/a/zz_a.go": []byte(glued), "sdk/remote/a/a.pb.go": []byte(wire)}
	for _, tc := range []struct {
		name  string
		files map[string]string
		write bool
		want  string // a part of the error, or "" for none
	}{
		{"equal files", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire}, false, ""},
		{"a file of another generator and a file under testdata", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire,
			"dist/modules.go": "// Code generated by plugingen. DO NOT EDIT.\n\npackage dist\n", "tools/x/testdata/zz_b.go": glued}, false, ""},
		{"a differing file", map[string]string{"sdk/remote/a/zz_a.go": glued + "\n// edited\n", "sdk/remote/a/a.pb.go": wire}, false,
			"sdk/remote/a/zz_a.go: differs from what the generator writes"},
		{"a missing file", map[string]string{"sdk/remote/a/zz_a.go": glued}, false, "sdk/remote/a/a.pb.go: missing"},
		{"a stray of this generator", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire, "sdk/remote/def/b/v0/zz_adapter.go": glued}, false,
			"sdk/remote/def/b/v0/zz_adapter.go: a stray"},
		{"a stray of protoc-gen-go below its comment", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire, "sdk/remote/c/c.pb.go": wire}, false,
			"sdk/remote/c/c.pb.go: a stray"},
		{"a stray under node_modules", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire, "sdk/remote/node_modules/c/c.pb.go": wire}, false,
			"sdk/remote/node_modules/c/c.pb.go: a stray"},
		{"a stray under a nested .claude", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire, "sdk/remote/.claude/c/c.pb.go": wire}, false,
			"sdk/remote/.claude/c/c.pb.go: a stray"},
		{"a file under the .claude of the root", map[string]string{"sdk/remote/a/zz_a.go": glued, "sdk/remote/a/a.pb.go": wire, ".claude/worktrees/w/sdk/remote/c/c.pb.go": wire}, false, ""},
		{"write", map[string]string{"sdk/remote/a/a.pb.go": "package a\n", "sdk/remote/c/c.pb.go": wire}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tc.files {
				p := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := parity(root, gen, tc.write)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err %v, want %q", err, tc.want)
			}
			if tc.write {
				_, gone := os.Stat(filepath.Join(root, "sdk", "remote", "c", "c.pb.go"))
				if err := parity(root, gen, false); err != nil || !os.IsNotExist(gone) {
					t.Errorf("after -write: %v; the stray: %v", err, gone)
				}
			}
		})
	}
}

// The generator runs the compiler over every .proto file of the repository that U2 reads
// (ADR-054 decision 44), so a file under a directory named node_modules, which the go
// command builds, is compiled as any other, and so is one under a directory named
// .claude, which an import path can name, but at the root of the repository. A file
// under testdata, and one under .git, is not.
func TestProtoFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"sdk/remote/a/a.proto", "sdk/remote/node_modules/nm/nm.proto", "sdk/remote/.claude/c/c.proto", "sdk/remote/a/testdata/t.proto", ".git/x.proto", ".claude/x.proto"} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("syntax = \"proto3\";\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"sdk/remote/.claude/c/c.proto", "sdk/remote/a/a.proto", "sdk/remote/node_modules/nm/nm.proto"}
	if got, err := protoFiles(root); err != nil || !slices.Equal(got, want) {
		t.Errorf("protoFiles: %q, %v; want %q", got, err, want)
	}
}

// glueSet reads the descriptor set of testdata/x.textproto.
func glueSet(t testing.TB) *descriptorpb.FileDescriptorSet {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "x.textproto"))
	if err != nil {
		t.Fatal(err)
	}
	var set descriptorpb.FileDescriptorSet
	if err := prototext.Unmarshal(b, &set); err != nil {
		t.Fatal(err)
	}
	return &set
}

// The glue of a service (ADR-063 decision 13; ADR-041 decision 4): for a unary call, a
// bidirectional stream and a server stream, the file beside the wire types of the .proto
// file equals its golden, which says it is generated, is formatted, names each call by
// its full method name and uses the public API of grpc-go. A client stream, a message of
// another Go package, a message whose Go name in the glue is not the one that
// protoc-gen-go gives it, a service with a lower-case first letter, a service with no rpc,
// a file that carries go_package, an rpc with a lower-case first letter, a file with no
// package, a request or a reply that is a map entry, and the files of one directory with
// two proto packages are refused.
func TestGlue(t *testing.T) {
	golden := filepath.Join("testdata", "zz_x.go.golden")
	// request names the message Req of every call name.
	request := func(name string) func(*descriptorpb.FileDescriptorSet) {
		return func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].MessageType[0].Name = proto.String(name)
			for _, m := range s.File[0].Service[0].Method {
				m.InputType = proto.String(".aiops.x." + name)
			}
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*descriptorpb.FileDescriptorSet)
		want string // a part of the error, or "" for the golden
	}{
		{"the golden", func(*descriptorpb.FileDescriptorSet) {}, ""},
		// protoc-gen-go camel-cases the name of a message: a letter after a digit starts a
		// word in upper case, and an underscore before a lower-case letter is dropped, so
		// the glue, which names a message as the proto does, would name a type that it does
		// not write.
		{"a message whose Go name has a letter after a digit", request("Req2x"), "Store.Get: the glue names a message Req2x, and protoc-gen-go names it Req2X"},
		{"a message whose Go name has an underscore", request("Get_req"), "Store.Get: the glue names a message Get_req, and protoc-gen-go names it GetReq"},
		{"a nested message with a lower-case first letter", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].MessageType[1].NestedType[0].Name = proto.String("part")
			s.File[0].Service[0].Method[2].OutputType = proto.String(".aiops.x.Res.part")
		}, "Store.Watch: the glue names a message Res_part, and protoc-gen-go names it ResPart"},
		{"a nested message whose name starts with an underscore", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].MessageType[1].NestedType[0].Name = proto.String("_Part")
			s.File[0].Service[0].Method[2].OutputType = proto.String(".aiops.x.Res._Part")
		}, "Store.Watch: the glue names a message Res__Part, and protoc-gen-go names it Res_XPart"},
		// The glue declares the client interface under the name of the service and the
		// client type under that name with a lower-case first letter.
		{"a service with a lower-case first letter", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Name = proto.String("store")
		}, "sdk/remote/x/x.proto: the service store does not start with an upper-case letter"},
		{"a client stream", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Method[2].ClientStreaming = proto.Bool(true)
			s.File[0].Service[0].Method[2].ServerStreaming = nil
		},
			"Store.Watch: a client stream"},
		{"a message of another package", func(s *descriptorpb.FileDescriptorSet) {
			s.File = append(s.File, &descriptorpb.FileDescriptorProto{Name: proto.String("sdk/remote/y/y.proto"), Package: proto.String("aiops.y"),
				MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("Other")}}})
			s.File[0].Service[0].Method[0].OutputType = proto.String(".aiops.y.Other")
		}, "Store.Get: a message of another Go package"},
		{"a file that carries go_package", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Options = &descriptorpb.FileOptions{GoPackage: proto.String("example.test/x")}
		}, "sdk/remote/x/x.proto carries go_package"},
		// The glue of a service with no rpc imports context and uses it nowhere, which
		// does not compile, both in the protocol module and for the proto of a definition.
		{"a service with no rpc", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Method = nil
		}, "sdk/remote/x/x.proto: the service Store declares no rpc"},
		{"the service of a definition with no rpc", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Name, s.File[0].Package = proto.String("sdk/def/x/v0/x.proto"), proto.String("aiops.def.x.v0")
			s.File[0].Service[0].Method = nil
		}, "sdk/def/x/v0/x.proto: the service Store declares no rpc"},
		// The glue writes each rpc as a method of the client and the server interfaces, which
		// a type of another package implements, and of the client type, whose field is cc,
		// so an rpc that does not start with an upper-case letter is refused, as cc, _ and a
		// keyword of Go would not compile or not parse.
		{"an rpc named as the field of the client type", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Method[0].Name = proto.String("cc")
		}, "sdk/remote/x/x.proto: the rpc Store.cc does not start with an upper-case letter"},
		{"an rpc named _", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Method[0].Name = proto.String("_")
		}, "sdk/remote/x/x.proto: the rpc Store._ does not start with an upper-case letter"},
		{"an rpc named as a keyword of Go", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Service[0].Method[0].Name = proto.String("type")
		}, "sdk/remote/x/x.proto: the rpc Store.type does not start with an upper-case letter"},
		// The glue names each call by the package of its file, so a file with no package
		// is refused for what it is.
		{"a file with no package", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].Package = nil
			for _, m := range s.File[0].Service[0].Method {
				m.InputType, m.OutputType = proto.String(strings.TrimPrefix(m.GetInputType(), ".aiops.x")), proto.String(strings.TrimPrefix(m.GetOutputType(), ".aiops.x"))
			}
		}, "sdk/remote/x/x.proto declares no package"},
		// The compiler declares the entry of a map field as a nested message, for which
		// protoc-gen-go writes no Go type.
		{"a request that is a map entry", func(s *descriptorpb.FileDescriptorSet) {
			s.File[0].MessageType[1].NestedType = append(s.File[0].MessageType[1].NestedType, &descriptorpb.DescriptorProto{Name: proto.String("MEntry"),
				Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)}})
			s.File[0].Service[0].Method[0].InputType = proto.String(".aiops.x.Res.MEntry")
		}, "Store.Get: the request Res.MEntry is a map entry, which protoc-gen-go writes no type for"},
		// The Go package of a .proto file is chosen by its directory, and the proto package
		// of a file of the protocol module is the major, so the files of one directory
		// declare one proto package (ADR-041 decision 3; addition of 2026-11-30, answer 1).
		// protoc-gen-go refuses the files of one Go package under two Go names itself.
		{"two proto packages in one directory", func(s *descriptorpb.FileDescriptorSet) {
			s.File = append(s.File, &descriptorpb.FileDescriptorProto{Name: proto.String("sdk/remote/x/y.proto"), Package: proto.String("aiops.y"),
				MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("Req")}}, Syntax: proto.String("proto3")})
		}, "sdk/remote/x/x.proto and sdk/remote/x/y.proto are one Go package, " + mp + "/sdk/remote/x, which holds one proto package (ADR-041 decision 3; addition of 2026-11-30, answer 1): the first declares aiops.x and the second aiops.y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := glueSet(t)
			tc.edit(set)
			gen, err := glue(set)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("err %v, want %q", err, tc.want)
				}
				return
			}
			got := gen["sdk/remote/x/zz_x_glue.go"]
			if *update && got != nil {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, rerr := os.ReadFile(golden)
			if err != nil || rerr != nil || len(gen) != 1 || !bytes.Equal(got, want) {
				t.Fatalf("glue: %v, %v, %d files; sdk/remote/x/zz_x_glue.go reads\n%s\nwant\n%s", err, rerr, len(gen), got, want)
			}
		})
	}
	// The golden itself: generated, formatted, each call by its full method name.
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), golden, want, parser.ParseComments)
	if formatted, ferr := format.Source(want); err != nil || ferr != nil || !bytes.Equal(formatted, want) || !ast.IsGenerated(f) {
		t.Errorf("the golden does not parse, is not formatted or does not say it is generated: %v, %v", err, ferr)
	}
	for _, name := range []string{`"/aiops.x.Store/Get"`, `"/aiops.x.Store/Session"`, `"/aiops.x.Store/Watch"`, `"aiops.x.Store"`} {
		if !bytes.Contains(want, []byte(name)) {
			t.Errorf("the golden names no %s", name)
		}
	}
}

// The golden glue builds on the public API of grpc-go at the pin of the root module, with
// stand-ins for the wire types, so that the server stream, which no generated file of
// the repository holds yet, is built as the unary call and the bidirectional stream are.
func TestGlueBuildsOnGRPC(t *testing.T) {
	d := t.TempDir()
	sum, err := os.ReadFile(filepath.Join("..", "..", "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	glued, err := os.ReadFile(filepath.Join("testdata", "zz_x.go.golden"))
	if err != nil {
		t.Fatal(err)
	}
	mod := "module example.test/x\n\ngo 1.26.0\n\nrequire (\n\tgoogle.golang.org/grpc v1.82.1\n\tgoogle.golang.org/protobuf v1.36.11\n" +
		"\tgolang.org/x/net v0.59.0\n\tgolang.org/x/sys v0.48.0\n\tgolang.org/x/text v0.43.0\n" +
		"\tgoogle.golang.org/genproto/googleapis/rpc v0.0.0-20260526163538-3dc84a4a5aaa\n)\n"
	for name, content := range map[string]string{"go.mod": mod, "go.sum": string(sum), "zz_x.go": string(glued),
		"x.go": "package x\n\ntype Req struct{}\n\ntype Res struct{}\n\ntype Res_Part struct{}\n"} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "vet", ".")
	cmd.Dir = d
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod -tags=grpcnotrace", "GOPROXY=off", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the golden glue does not build on grpc-go v1.82.1: %v\n%s", err, out)
	}
}

// The arguments of the compiler: the roots of tools/proto-roots.txt and the files as
// relative paths, the descriptor set, and protoc-gen-go with the import path and the
// package name of each file as an M option and the module prefix left out, since no
// file carries go_package (ADR-063 decision 6; ADR-041 decision 35, addition of
// 2026-11-30: sdk/remote/v0 is the package remotev0), with the compiler's own Python
// under py (ADR-048 decision 31; G4-D7). A .proto file outside sdk/remote has no Go
// package yet.
func TestProtocArgs(t *testing.T) {
	t.Run("the handshake and the protocol", func(t *testing.T) {
		files := []string{"sdk/remote/handshake/call.proto", "sdk/remote/handshake/handshake.proto", "sdk/remote/v0/remote.proto"}
		got, err := protocArgs([]string{"."}, files, "/t/protoc-gen-go", "/t/out", "/t/py", "/t/set.pb")
		want := []string{"-I.", "--plugin=protoc-gen-go=/t/protoc-gen-go", "--go_out=/t/out", "--go_opt=module=" + mp, "--python_out=/t/py", "--descriptor_set_out=/t/set.pb",
			"--go_opt=Msdk/remote/handshake/call.proto=" + mp + "/sdk/remote/handshake;handshake",
			"--go_opt=Msdk/remote/handshake/handshake.proto=" + mp + "/sdk/remote/handshake;handshake",
			"--go_opt=Msdk/remote/v0/remote.proto=" + mp + "/sdk/remote/v0;remotev0"}
		if err != nil || !slices.Equal(got, append(want, files...)) {
			t.Errorf("protocArgs: %v\n%q\nwant\n%q", err, got, append(want, files...))
		}
	})
	t.Run("a file outside sdk/remote", func(t *testing.T) {
		if _, err := protocArgs([]string{"."}, []string{"plugins/x/x.proto"}, "p", "o", "y", "s"); err == nil ||
			!strings.Contains(err.Error(), "plugins/x/x.proto: no Go package for a .proto file outside sdk/remote") {
			t.Errorf("a file outside sdk/remote: %v", err)
		}
	})
	// The proto of a test definition, test/dist/def/<name>/v<N>/<name>.proto, has its Go in
	// the wire directory of the tests, test/remotewire/<name>/v<N>, in the package <name>
	// (ADR-054 decision 56 and ADR-063 decision 51, their notes of 2026-12-05).
	t.Run("the proto of a test definition", func(t *testing.T) {
		f := "test/dist/def/probe/v0/probe.proto"
		got, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s")
		if want := "--go_opt=M" + f + "=" + mp + "/test/remotewire/probe/v0;probe"; err != nil || !slices.Contains(got, want) {
			t.Errorf("protocArgs for %s: %q, %v; want %q", f, got, err, want)
		}
	})
	// Any other .proto file under test/ has no Go package: one beside a test definition
	// that is not named after it, one outside a major, one in the wire directory itself
	// and one elsewhere under test/.
	t.Run("another file under test/", func(t *testing.T) {
		for _, f := range []string{"test/dist/def/probe/v0/other.proto", "test/dist/def/probe/probe.proto", "test/dist/def/probe/vx/probe.proto",
			"test/remotewire/probe/v0/probe.proto", "test/x/x.proto"} {
			if _, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s"); err == nil ||
				!strings.Contains(err.Error(), f+": no Go package for a .proto file outside sdk/remote") {
				t.Errorf("protocArgs for %s: %v", f, err)
			}
		}
	})
	// The Go of a .proto file lives in a directory under sdk/remote, named after it; the
	// root package of sdk/remote is written by hand and holds no generated Go, so a .proto
	// file in it is refused for what it is.
	t.Run("a file in the root package of sdk/remote", func(t *testing.T) {
		f := "sdk/remote/x.proto"
		want := f + ": no Go package for a .proto file in the root package of sdk/remote, which is written by hand and holds no generated Go"
		_, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s")
		set := glueSet(t)
		set.File[0].Name = proto.String(f)
		_, gerr := glue(set)
		for what, err := range map[string]error{"protocArgs": err, "the glue": gerr} {
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "outside sdk/remote") {
				t.Errorf("%s for %s: %v; want %q", what, f, err, want)
			}
		}
	})
	// A package named main is a program: it does not build without a func main, and no
	// package imports it, the main of a remote plugin among them. The definition name
	// grammar admits main, and a directory of sdk/remote may be named so.
	t.Run("a Go package named main", func(t *testing.T) {
		for _, f := range []string{"sdk/def/main/v0/main.proto", "sdk/remote/main/x.proto"} {
			if _, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s"); err == nil || !strings.Contains(err.Error(), f+": its Go package would be named main") {
				t.Errorf("protocArgs for %s: %v", f, err)
			}
			set := glueSet(t)
			set.File[0].Name = proto.String(f)
			if _, err := glue(set); err == nil || !strings.Contains(err.Error(), f+": its Go package would be named main") {
				t.Errorf("the glue of %s: %v", f, err)
			}
		}
	})
	// Go imports no package of these names under its name, and the definition name
	// grammar admits both, as a directory of sdk/remote may be named so. go/build and the
	// go command ignore every file of a package named documentation, so go build ./...
	// passes and every import of it fails; and an import of a package named init fails
	// unless it gives the package another name, since init must be a func.
	t.Run("a Go package that Go does not import", func(t *testing.T) {
		for f, name := range map[string]string{
			"sdk/def/documentation/v0/documentation.proto": "documentation", "sdk/remote/documentation/x.proto": "documentation",
			"sdk/def/init/v0/init.proto": "init", "sdk/remote/init/x.proto": "init",
		} {
			want := f + ": its Go package would be named " + name + ","
			if _, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("protocArgs for %s: %v", f, err)
			}
			set := glueSet(t)
			set.File[0].Name = proto.String(f)
			if _, err := glue(set); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the glue of %s: %v", f, err)
			}
		}
	})
	// A package clause takes an identifier of Go that is not the blank one, and the
	// definition name grammar admits a keyword, as go, type and func, as a directory of
	// sdk/remote may be named so, or with a character that no identifier holds.
	t.Run("a Go package named as a keyword of Go or no identifier", func(t *testing.T) {
		for f, want := range map[string]string{
			"sdk/def/go/v0/go.proto": "go, a keyword of Go or no identifier", "sdk/remote/type/x.proto": "type, a keyword of Go or no identifier",
			"sdk/remote/my-x/x.proto": "my-x, a keyword of Go or no identifier", "sdk/remote/_/x.proto": "_, the blank identifier",
		} {
			want = f + ": its Go package would be named " + want + ", which no package clause takes"
			if _, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("protocArgs for %s: %v", f, err)
			}
			set := glueSet(t)
			set.File[0].Name = proto.String(f)
			if _, err := glue(set); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the glue of %s: %v", f, err)
			}
		}
	})
	// The generator writes <file>.pb.go and zz_<file>_glue.go for a .proto file <file>.proto.
	// go/build ignores a file whose name starts with . or _, and reads a GOOS or a GOARCH
	// after the last _ of the part of the name before its first dot as a constraint, so
	// the wire types of x_linux.proto are built for linux alone, and the glue of
	// windows.v1.proto, zz_windows.v1_glue.go, for windows alone. A name whose part before
	// its first dot reads no constraint, as x.v1.proto, is built everywhere.
	t.Run("a file whose Go files Go does not build on every platform", func(t *testing.T) {
		for f, name := range map[string]string{
			"sdk/remote/x/windows.v1.proto": "zz_windows.v1_glue.go", "sdk/remote/x/x_linux.proto": "x_linux.pb.go",
			"sdk/remote/x/x_arm64.proto": "x_arm64.pb.go", "sdk/remote/x/.x.proto": ".x.pb.go", "sdk/remote/x/_x.proto": "_x.pb.go",
		} {
			want := f + ": Go would not build " + name + ", a file that the generator writes for it, on every platform"
			if _, err := protocArgs([]string{"."}, []string{f}, "p", "o", "y", "s"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("protocArgs for %s: %v", f, err)
			}
			set := glueSet(t)
			set.File[0].Name = proto.String(f)
			if _, err := glue(set); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the glue of %s: %v", f, err)
			}
		}
		if _, err := protocArgs([]string{"."}, []string{"sdk/remote/x/x.v1.proto"}, "p", "o", "y", "s"); err != nil {
			t.Errorf("protocArgs for sdk/remote/x/x.v1.proto: %v", err)
		}
	})
}
