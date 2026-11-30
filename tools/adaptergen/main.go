// Command adaptergen is the adapter generator of ADR-063 decision 13, which maintainers and
// the parity check run as `go run ./tools/adaptergen [-write] <repository root>`. It
// fetches the one compiler of ADR-063 decision 45, the release v36.2 of the proto
// compiler, by version and by the SHA-256 of its archive and of its binary, into a
// temporary directory that it removes, and writes the Go wire types through
// protoc-gen-go and the service glue of every service. With no flag it is the parity
// check; with -write it writes.
//
// This commit states it in its tests: each function below is a stub.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"slices"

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

var errStub = errors.New("the adapter generator is a stub")

func main() {
	write := flag.Bool("write", false, "write the generated files and remove the strays, in place of the parity check")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: adaptergen [-write] <repository root>")
		os.Exit(2)
	}
	if err := run(context.Background(), flag.Arg(0), *write); err != nil {
		fmt.Fprintln(os.Stderr, "adaptergen:", err)
		os.Exit(1)
	}
}

// run generates every file and checks the files of root against them, or writes them.
func run(ctx context.Context, root string, write bool) error { return errStub }

// fetchCompiler fetches the compiler release r into dir and returns the path of its binary.
func fetchCompiler(ctx context.Context, c *http.Client, r release, goos, goarch, dir string) (string, error) {
	return "", errStub
}

// parity checks the files of root against gen, or writes them with write.
func parity(root string, gen map[string][]byte, write bool) error { return nil }

// glue writes the service glue of every service of set.
func glue(set *descriptorpb.FileDescriptorSet) (map[string][]byte, error) { return nil, nil }

// protocArgs are the arguments of the compiler.
func protocArgs(roots, files []string, plugin, out, set string) ([]string, error) { return nil, nil }

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
