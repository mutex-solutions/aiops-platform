// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// TestKernelStartUsesStoreNetwork holds the kernel container's start on the store
// network, with the references directory mounted and named by --refs-dir
// (ADR-064 decision 36), without a container runtime.
func TestKernelStartUsesStoreNetwork(t *testing.T) {
	home := filepath.Join(t.TempDir(), "site", "home")
	refs := RefsDirForHome(home)
	args := KernelArgs(home, refs, "aiops-store-net", "registry.example/site/aiops@sha256:"+strings.Repeat("a", 64))
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "--network none") || strings.Contains(joined, "--network=none") {
		t.Fatalf("kernel starts with no network: %q", joined)
	}
	if got := args[slices.Index(args, "--network")+1]; got != "aiops-store-net" {
		t.Errorf("kernel network = %q, want aiops-store-net", got)
	}
	wantMount := refs + ":" + refs + ":ro"
	if !slices.Contains(args, wantMount) {
		t.Errorf("kernel args %q do not mount the references directory %q", args, wantMount)
	}
	if got := args[slices.Index(args, "--refs-dir")+1]; got != refs {
		t.Errorf("--refs-dir = %q, want %q", got, refs)
	}
	if !slices.Contains(args, "dev") {
		t.Errorf("kernel args name no dev profile: %q", args)
	}
	if !slices.Contains(args, home+":"+home+":ro") || !slices.Contains(args, filepath.Join(home, "run")+":"+filepath.Join(home, "run")) {
		t.Errorf("kernel args do not bind the home read-only and run/ read-write: %q", args)
	}
}

func TestExitStoreNetworkIsOwnedInternalAndExclusive(t *testing.T) {
	stores := Stores{Store: container.Store{Container: "store", Network: "test-net", Owner: "this-run"}}
	const pair = `{"Name":"test-net","Driver":"bridge","Internal":true,"Labels":{"org.aiops.store.owner":"this-run"},"Containers":{"kernel-id":{"Name":"kernel"},"db-id":{"Name":"store"}}}`
	if err := stores.checkNetwork([]byte(pair), "kernel-id"); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{"true", "false"}, {"test-net", "other-net"}, {"this-run", "other-run"}, {"kernel-id", "unit-id"}, {`"store"`, `"unrelated"`}, {`"db-id":`, `"extra":{"Name":"extra"},"db-id":`}} {
		if err := stores.checkNetwork([]byte(strings.Replace(pair, change[0], change[1], 1)), "kernel-id"); err == nil {
			t.Errorf("accepted network after replacing %q", change[0])
		}
	}
}

// storeRuntimeFake answers the commands of internal/container's StartStore/StopStore
// and the bootstrap exec, recording what it was asked.
type storeRuntimeFake struct {
	calls    []string
	psqlArgs []string
	psqlIn   []byte
}

func (f *storeRuntimeFake) exec(_ context.Context, c container.Cmd) ([]byte, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	f.calls = append(f.calls, line)
	switch {
	case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "version":
		return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Docker Engine"},{"Name":"rootlesskit"}]}`), nil
	case c.Name == "docker" && len(c.Args) > 1 && c.Args[0] == "image" && c.Args[1] == "inspect":
		return []byte(`["docker.io/library/postgres@sha256:43f9275df91e012c3da3d86bea5d7bb5e67a473296cc906c5f9e80b8176b1a37"] linux/amd64`), nil
	case len(c.Args) > 0 && c.Args[0] == "network" && len(c.Args) > 1 && c.Args[1] == "create":
		return []byte("netid\n"), nil
	case len(c.Args) > 0 && c.Args[0] == "run":
		return []byte("cid\n"), nil
	case len(c.Args) > 1 && c.Args[0] == "exec" && c.Args[1] != "-i":
		return []byte("accepting connections\n"), nil
	case len(c.Args) > 1 && c.Args[0] == "container" && c.Args[1] == "inspect":
		return []byte(`{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}]}`), nil
	case c.Args[0] == "ps" || c.Args[0] == "network" && c.Args[1] == "ls":
		return []byte(strings.Repeat("a", 64)), nil
	case len(c.Args) > 0 && (c.Args[0] == "rm" || (c.Args[0] == "network" && len(c.Args) > 1 && c.Args[1] == "rm")):
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected command %s", line)
}

func (f *storeRuntimeFake) runInput(_ context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.psqlArgs, f.psqlIn = append([]string(nil), args...), append([]byte(nil), stdin...)
	if name != "docker" || len(args) < 5 || args[0] != "exec" || args[1] != "-i" {
		return nil, errors.New("bootstrap is not run through docker exec -i")
	}
	return []byte("DO\n"), nil
}

// TestStartStoresCreatesRefsAndBootstraps holds the store start through container
// support, the bootstrap and key files, the four credential files and their roles,
// with a fake runtime (ADR-064 decision 36).
func TestStartStoresCreatesRefsAndBootstraps(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "site", "home")
	refs := RefsDirForHome(home)
	f := &storeRuntimeFake{}
	rt := StoreRuntime{
		Exec:     f.exec,
		RunInput: f.runInput,
	}
	stores := StartStores(t, repo, refs, rt)
	if stores.Store.Host != "" || stores.Store.Port != "" || stores.Store.DSN != "" {
		t.Error("an exit must use only the internal store network, not a host port")
	}
	for _, call := range f.calls {
		if strings.Contains(call, " -p ") || strings.Contains(call, ".NetworkSettings.Ports") {
			t.Errorf("exit tried to publish or read a host port: %s", call)
		}
	}
	if i := slices.Index(f.psqlArgs, "-U"); i < 0 || i+1 >= len(f.psqlArgs) || f.psqlArgs[i+1] != "postgres" {
		t.Errorf("bootstrap must explicitly select the postgres role: %v", f.psqlArgs)
	}
	if !slices.ContainsFunc(f.calls, func(call string) bool {
		return strings.Contains(call, " pg_isready -h "+stores.Store.Container+" ")
	}) {
		t.Error("readiness must wait for TCP, not the image's temporary socket-only server")
	}
	if stores.Store.Network == "" || !strings.HasPrefix(stores.Store.Network, "aiops-store-") {
		t.Fatalf("store network = %q", stores.Store.Network)
	}
	if !slices.ContainsFunc(f.calls, func(c string) bool {
		return strings.Contains(c, "network create --internal") && strings.Contains(c, stores.Store.Network)
	}) {
		t.Errorf("the store network is not internal: %q", f.calls)
	}
	wantBootstrap, err := os.ReadFile(filepath.Join(repo, "plugins", "sql-platform", "bootstrap.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(refs, BootstrapFile)); err != nil || string(got) != string(wantBootstrap) {
		t.Errorf("bootstrap file differs from plugins/sql-platform/bootstrap.sql: %v", err)
	}
	key, err := os.ReadFile(filepath.Join(refs, KeyFile))
	if err != nil || len(key) != 32 {
		t.Errorf("key file: %d bytes, %v; want a 256-bit key", len(key), err)
	}
	for _, where := range []string{stores.Bootstrap, stores.KeyFile} {
		if filepath.Dir(where) != refs {
			t.Errorf("%s is not in the references directory %s", where, refs)
		}
	}
	base, err := url.Parse(stores.Store.NetworkDSN)
	if err != nil {
		t.Fatal(err)
	}
	for file := range credentialFiles {
		b, err := os.ReadFile(filepath.Join(refs, file))
		if err != nil {
			t.Errorf("credential file %s: %v", file, err)
			continue
		}
		u, err := url.Parse(strings.TrimSpace(string(b)))
		if err != nil || u.Host != base.Host || u.User.Username() != CredentialRole(file) {
			t.Errorf("%s DSN = %q, %v; want role %s at %s", file, b, err, CredentialRole(file), base.Host)
		}
	}
	if len(f.psqlArgs) == 0 || !slices.Contains(f.psqlArgs, "role_prefix="+RolePrefix) || !slices.Contains(f.psqlArgs, "ON_ERROR_STOP=1") {
		t.Errorf("bootstrap psql args = %q", f.psqlArgs)
	}
	if string(f.psqlIn) != string(wantBootstrap) {
		t.Errorf("bootstrap stdin is not the bootstrap file")
	}
}
