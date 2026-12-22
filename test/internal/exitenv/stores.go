// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// The store network and the files of the clean machine of the S2a and S2b exits
// (ADR-064 decision 36; ADR-047 decision 15 addition of 2026-12-19): the database
// container is started through internal/container on an internal network of the run,
// the kernel container joins that network, and the bootstrap file, the key file and
// the four credential files sit in a directory named by --refs-dir.

// RolePrefix is the site database role prefix of the exit's dev bundle.
const RolePrefix = "aiops_"

// The files in the references directory of the clean machine.
const (
	BootstrapFile    = "bootstrap.sql"
	KeyFile          = "kek-key"
	RuntimeDSNFile   = "sql-runtime-dsn"
	PlatformDSNFile  = "sql-platform-dsn"
	MigrationDSNFile = "sql-migration-dsn"
	RoleAdminDSNFile = "sql-role-admin-dsn"
)

// credentialFiles maps each credential file to the role that its DSN names.
var credentialFiles = map[string]string{
	RuntimeDSNFile:   RolePrefix + "s_runtime_login",
	PlatformDSNFile:  RolePrefix + "s_platform_login",
	MigrationDSNFile: RolePrefix + "s_migration_login",
	RoleAdminDSNFile: RolePrefix + "s_role_admin",
}

// StoreRuntime is the container runtime where the exit starts its stores. Exec runs
// the commands of internal/container; RunInput additionally carries standard input for
// the bootstrap file. The host's runtime and the clean machine's private runtime are
// two instances of it.
type StoreRuntime struct {
	Exec          container.Exec
	RunInput      func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)
	privateSocket string
	jobImageID    string
}

func (r StoreRuntime) runtime() container.Runtime { return container.Runtime{Exec: r.Exec} }

func runCommand(ctx context.Context, binary string, args []string, stdin []byte, extra ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	env := append(os.Environ(), "COMPOSE_PROJECT_NAME=", "COMPOSE_FILE=", "COMPOSE_PROFILES=")
	cmd.Env = append(env, extra...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && len(bytes.TrimSpace(stderr.Bytes())) > 0 {
		err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out, err
}

// HostStoreRuntime is the runtime of the job that the S2a exit's kernel runs on.
func HostStoreRuntime() StoreRuntime {
	return StoreRuntime{
		Exec: func(ctx context.Context, c container.Cmd) ([]byte, error) {
			return runCommand(ctx, c.Name, c.Args, nil, c.Env...)
		},
		RunInput: func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
			return runCommand(ctx, name, args, stdin)
		},
	}
}

// StoreRuntimeAt is the private runtime of a machine, reached by its socket.
func StoreRuntimeAt(socket string) StoreRuntime {
	at := func(args []string) []string {
		return append([]string{"--host", "unix://" + socket}, args...)
	}
	return StoreRuntime{
		privateSocket: socket,
		Exec: func(ctx context.Context, c container.Cmd) ([]byte, error) {
			name, args := c.Name, c.Args
			if name == "docker" {
				args = at(args)
			}
			return runCommand(ctx, name, args, nil, c.Env...)
		},
		RunInput: func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
			if name == "docker" {
				args = at(args)
			}
			return runCommand(ctx, name, args, stdin)
		},
	}
}

// Load the exact image selected by digest on the job runtime. The private
// daemon has no route to the upstream registry. No tag, registry mirror or
// archive on the clean machine is needed; the private store dies with its volume.
func loadPostgres(ctx context.Context, socket string) (string, error) {
	if !filepath.IsAbs(socket) {
		return "", fmt.Errorf("private runtime socket must be absolute")
	}
	digest, config := container.StoreIDs("") // the database
	id, err := imageID("postgres@" + digest)
	if err != nil {
		return "", err
	}
	if id != digest && id != config {
		return "", fmt.Errorf("job runtime does not hold the pinned PostgreSQL image")
	}
	save := exec.CommandContext(ctx, "docker", "image", "save", id)
	load := exec.CommandContext(ctx, "docker", "--host", "unix://"+socket, "image", "load", "--quiet")
	reader, err := save.StdoutPipe()
	if err != nil {
		return "", err
	}
	load.Stdin = reader
	if err := save.Start(); err != nil {
		_ = reader.Close()
		return "", fmt.Errorf("save pinned PostgreSQL: %w", err)
	}
	loadErr := load.Run()
	_ = reader.Close()
	saveErr := save.Wait()
	if loadErr != nil {
		return "", fmt.Errorf("load PostgreSQL on the private runtime: %w", loadErr)
	}
	if saveErr != nil {
		return "", fmt.Errorf("save pinned PostgreSQL: %w", saveErr)
	}
	return id, nil
}

// StartStores tracks any new digest reference on the job runtime for cleanup.
func (x *Exit) StartStores(t *testing.T, refsDir string, rt StoreRuntime) Stores {
	t.Helper()
	ref := x.objects().pull(container.PostgresImage)
	if rt.privateSocket == "" {
		id, err := imageID(ref)
		if err != nil || id == "" {
			t.Fatalf("cannot confirm PostgreSQL after acquisition: %v", err)
		}
		rt.jobImageID = id
	}
	return StartStores(t, x.Repo, refsDir, rt)
}

// Stores is the started store and the reference files of an exit's clean machine.
type Stores struct {
	Store              container.Store
	RefsDir            string
	Bootstrap, KeyFile string
}

// RefsDirForHome is the references directory beside the site home of the clean machine.
func RefsDirForHome(home string) string {
	return filepath.Join(filepath.Dir(home), "refs")
}

// StartStores starts a PostgreSQL store on rt through internal/container, writes the
// bootstrap, key and credential files into refsDir, applies the bootstrap file, and
// removes the store and its network when the test ends.
func StartStores(t testing.TB, repo, refsDir string, rt StoreRuntime) Stores {
	t.Helper()
	bootstrapSrc := filepath.Join(repo, "plugins", "sql-platform", "bootstrap.sql")
	bootstrap, err := os.ReadFile(bootstrapSrc)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	request := container.StoreRequest{NetworkOnly: true, Loaded: rt.jobImageID}
	if rt.privateSocket != "" {
		request.Loaded, err = loadPostgres(ctx, rt.privateSocket)
		if err != nil {
			t.Fatalf("prepare private store: %v", err)
		}
	}
	st, err := rt.runtime().StartStore(ctx, request)
	if err != nil {
		t.Fatalf("start the exit's store: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := rt.runtime().StopStore(cctx, st); err != nil && !strings.Contains(err.Error(), "No such") {
			t.Errorf("stop the exit's store: %v", err)
		}
	})
	if err := os.MkdirAll(refsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refsDir, BootstrapFile), bootstrap, 0o600); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(refsDir, KeyFile)
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := url.Parse(st.NetworkDSN)
	if err != nil {
		t.Fatalf("parse the store's network DSN: %v", err)
	}
	for name, role := range credentialFiles {
		dsn := *base
		dsn.User = url.User(role)
		if err := os.WriteFile(filepath.Join(refsDir, name), []byte(dsn.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rt.RunInput(ctx, "docker", []string{"exec", "-i", st.Container, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1",
		"-v", "role_prefix=" + RolePrefix, "-d", "postgres", "-f", "-"}, bootstrap); err != nil {
		t.Fatalf("apply the bootstrap file on %s: %v", st.Container, err)
	}
	return Stores{Store: st, RefsDir: refsDir, Bootstrap: filepath.Join(refsDir, BootstrapFile), KeyFile: keyPath}
}

// CheckStoreNetwork checks the isolated kernel/store pair on the same daemon
// that created them. A unit network or a publishing bridge is not a substitute.
func (s Stores) CheckStoreNetwork(t testing.TB, rt StoreRuntime, kernelID string) {
	t.Helper()
	out, err := rt.Exec(t.Context(), container.Cmd{Name: "docker", Args: []string{"network", "inspect", "--format", "{{json .}}", s.Store.Network}})
	if err != nil {
		t.Fatalf("inspect exit store network: %v", err)
	}
	if err := s.checkNetwork(out, kernelID); err != nil {
		t.Fatal(err)
	}
}

func (s Stores) checkNetwork(data []byte, kernelID string) error {
	var network struct {
		Name, Driver string
		Internal     bool
		Labels       map[string]string
		Containers   map[string]struct{ Name string }
	}
	if err := json.Unmarshal(data, &network); err != nil {
		return err
	}
	if !network.Internal || network.Driver != "bridge" || network.Name != s.Store.Network || s.Store.Owner == "" || network.Labels[container.StoreLabel+".owner"] != s.Store.Owner {
		return fmt.Errorf("expected the internal store bridge of this run")
	}
	if len(network.Containers) != 2 || kernelID == "" || network.Containers[kernelID].Name == "" {
		return fmt.Errorf("store network must contain the kernel and PostgreSQL only")
	}
	for id, member := range network.Containers {
		if id != kernelID && member.Name == s.Store.Container {
			return nil
		}
	}
	return fmt.Errorf("PostgreSQL is not beside the kernel on the store network")
}

// KernelArgs is the options and arguments of the kernel container's docker run on the
// store network: the home read-only at its path, run/ read-write, the references
// directory read-only at its path, the user of the test, AIOPS_HOME, the dev profile
// and --refs-dir naming the references directory (ADR-064 decision 36).
func KernelArgs(home, refsDir, network, image string) []string {
	run := filepath.Join(home, "run")
	return []string{"--pull=never", "--network", network,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", home + ":" + home + ":ro", "-v", run + ":" + run,
		"-v", refsDir + ":" + refsDir + ":ro",
		"-e", "AIOPS_HOME=" + home, image, "--profile", "dev", "--refs-dir", refsDir}
}

// CredentialRole returns the role of a credential file, for structural tests.
func CredentialRole(name string) string { return credentialFiles[name] }
