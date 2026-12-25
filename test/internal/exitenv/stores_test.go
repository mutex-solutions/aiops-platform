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
	args := KernelArgs(home, refs, "aiops-store-net", "aiops-routed", "registry.example/site/aiops@sha256:"+strings.Repeat("a", 64))
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "--network none") || strings.Contains(joined, "--network=none") {
		t.Fatalf("kernel starts with no network: %q", joined)
	}
	if got := args[slices.Index(args, "--network")+1]; got != "aiops-store-net" {
		t.Errorf("kernel network = %q, want aiops-store-net", got)
	}
	// The internal listener is on the routed network alone (ADR-067 decision 10).
	if !strings.Contains(joined, " --network name=aiops-routed,alias=kernel-admin ") || !strings.Contains(AdminLayer, `internal: "kernel-admin:`+AdminPort+`"`) {
		t.Errorf("the kernel starts with %q, and its layer is %s", joined, AdminLayer)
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
	// What the plugin manager writes, and none of the files that say whom the site trusts (ADR-067
	// decision 2).
	var writable []string
	for _, a := range args {
		if from, to, ok := strings.Cut(a, ":"); ok && from == to && strings.HasPrefix(from, home+"/") {
			writable = append(writable, strings.TrimPrefix(from, home+"/"))
		}
	}
	slices.Sort(writable)
	if want := []string{"bundles", "content", "index", "profiles", "remote", "run", "snapshot", "verified", "write.lock"}; !slices.Equal(writable, want) {
		t.Errorf("the kernel writes %q, want %q", writable, want)
	}
}

func TestExitStoreNetworkIsOwnedInternalAndExclusive(t *testing.T) {
	stores := Stores{Store: container.Store{Container: "store", Network: "test-net", Owner: "this-run"}, ObjectStore: container.Store{Container: "objects"}}
	const members = `{"Name":"test-net","Driver":"bridge","Internal":true,"Labels":{"org.aiops.store.owner":"this-run"},"Containers":{"kernel-id":{"Name":"kernel"},"db-id":{"Name":"store"},"s3-id":{"Name":"objects"}}}`
	if err := stores.checkNetwork([]byte(members), "kernel-id"); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{"true", "false"}, {"test-net", "other-net"}, {"this-run", "other-run"}, {"kernel-id", "unit-id"}, {`"store"`, `"unrelated"`}, {`"objects"`, `"unrelated"`}, {`,"s3-id":{"Name":"objects"}`, ""}, {`"db-id":`, `"extra":{"Name":"extra"},"db-id":`}} {
		if err := stores.checkNetwork([]byte(strings.Replace(members, change[0], change[1], 1)), "kernel-id"); err == nil {
			t.Errorf("accepted network after replacing %q", change[0])
		}
	}
}

// storeRuntimeFake answers the commands of internal/container's StartStore/StopStore
// and the bootstrap exec, recording what it was asked.
type storeRuntimeFake struct {
	calls    []string
	env      []string // of docker run
	psqlArgs []string
	psqlIn   []byte
}

func (f *storeRuntimeFake) exec(_ context.Context, c container.Cmd) ([]byte, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	f.calls = append(f.calls, line)
	f.env = append(f.env, c.Env...)
	switch {
	case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "version":
		return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Docker Engine"},{"Name":"rootlesskit"}]}`), nil
	case c.Name == "docker" && len(c.Args) > 1 && c.Args[0] == "image" && c.Args[1] == "inspect":
		return []byte(`["` + container.PostgresImage + `","` + container.ObjectStoreImage + `"] linux/amd64`), nil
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

// TestStartStoresCreatesRefsAndBootstraps holds the start of both stores of aiops-base
// through container support, on one network with no route out, the bootstrap and key files
// and the files that name the stores, with a fake runtime (ADR-064 decisions 34 and 36).
func TestStartStoresCreatesRefsAndBootstraps(t *testing.T) {
	const bootstrap = "the bootstrap file of the release"
	refs := RefsDirForHome(filepath.Join(t.TempDir(), "site", "home"))
	f := &storeRuntimeFake{}
	stores := StartStores(t, bootstrap, refs, StoreRuntime{Exec: f.exec, RunInput: f.runInput}, StoreSet{Objects: true})
	if stores.Store.Host != "" || stores.Store.Port != "" || stores.Store.DSN != "" || stores.ObjectStore.DSN != "" {
		t.Error("an exit must use only the internal store network, not a host port")
	}
	var ran []string
	for _, call := range f.calls {
		if strings.Contains(call, " -p ") || strings.Contains(call, ".NetworkSettings.Ports") {
			t.Errorf("exit tried to publish or read a host port: %s", call)
		}
		if strings.HasPrefix(call, "docker run ") && strings.Contains(call, " --network "+stores.Store.Network+" ") {
			ran = append(ran, call)
		}
	}
	if len(ran) != 2 || !strings.Contains(ran[0], container.PostgresImage) || !strings.Contains(ran[1], container.ObjectStoreImage) ||
		!strings.Contains(ran[1], " --name "+stores.ObjectStore.Container+" ") || stores.ObjectStore.Owner != stores.Store.Owner {
		t.Fatalf("on the network %s ran %q; want the database and the object store of one owner", stores.Store.Network, ran)
	}
	if !slices.ContainsFunc(f.calls, func(call string) bool {
		return strings.Contains(call, " pg_isready -h "+stores.Store.Container+" ")
	}) {
		t.Error("readiness must wait for TCP, not the image's temporary socket-only server")
	}
	if !strings.HasPrefix(stores.Store.Network, "aiops-store-") || !slices.ContainsFunc(f.calls, func(c string) bool {
		return strings.Contains(c, "network create --internal") && strings.HasSuffix(c, " "+stores.Store.Network)
	}) {
		t.Errorf("the store network %q is not internal: %q", stores.Store.Network, f.calls)
	}
	got := map[string]string{}
	for _, file := range []string{BootstrapFile, "kek-key", "sql-runtime-dsn", "sql-platform-dsn", "sql-migration-dsn", "sql-role-admin-dsn", "s3-endpoint", "s3-bucket", "s3-access-key", "s3-secret-key"} {
		b, err := os.ReadFile(filepath.Join(refs, file))
		if err != nil {
			t.Error(err)
		}
		got[file] = string(b)
	}
	if got[BootstrapFile] != bootstrap || len(got["kek-key"]) != 32 {
		t.Errorf("the bootstrap file holds %q and the key file %d bytes; want the file of the release and a 256-bit key", got[BootstrapFile], len(got["kek-key"]))
	}
	for file, role := range map[string]string{"sql-runtime-dsn": "aiops_s_runtime_login", "sql-platform-dsn": "aiops_s_platform_login", "sql-migration-dsn": "aiops_s_migration_login", "sql-role-admin-dsn": "aiops_s_role_admin"} {
		if u, err := url.Parse(got[file]); err != nil || u.Host != stores.Store.Container+":5432" || u.User.Username() != role {
			t.Errorf("%s = %q, %v; want role %s at %s", file, got[file], err, role, stores.Store.Container)
		}
	}
	if got["s3-endpoint"] != "http://"+stores.ObjectStore.Container+":8333" || got["s3-bucket"] != container.ObjectStoreBucket ||
		!slices.Contains(f.env, "AWS_ACCESS_KEY_ID="+got["s3-access-key"]) || !slices.Contains(f.env, "AWS_SECRET_ACCESS_KEY="+got["s3-secret-key"]) {
		t.Errorf("the files of blob-s3 do not name the store %s", stores.ObjectStore.Container) // without their text, which holds its key
	}
	if want := []string{"exec", "-i", "-e", "PGOPTIONS=-c aiops.bootstrap_role_prefix=" + RolePrefix, stores.Store.Container, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-f", "-"}; !slices.Equal(f.psqlArgs, want) {
		t.Errorf("bootstrap psql args = %q, want %q", f.psqlArgs, want)
	}
	if string(f.psqlIn) != bootstrap {
		t.Errorf("bootstrap stdin is not the bootstrap file")
	}
}
