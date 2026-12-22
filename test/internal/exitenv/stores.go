// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The store network and the files of the clean machine of the S2a and S2b exits
// (ADR-064 decision 36; ADR-047 decision 15 addition of 2026-12-19): the database and
// object-store containers are started through internal/container on an internal network of
// the run, the kernel container joins that network, and the bootstrap file, the key file
// and the credential files sit in a directory named by --refs-dir.

// RolePrefix is the site database role prefix of the exit's dev bundle.
const RolePrefix = "aiops_"

// BootstrapFile is the bootstrap file in the references directory of the clean machine,
// beside those that the rows of aiops-base name (smokeboot.Refs).
const BootstrapFile = "bootstrap.sql"

// storeEngines are the engines of the stores, in the order in which they start, each with
// its pinned image.
var storeEngines = [][2]string{{launch.StoreDatabase, container.PostgresImage}, {launch.StoreObject, container.ObjectStoreImage}}

// StoreRuntime is the container runtime where the exit starts its stores. Exec runs
// the commands of internal/container; RunInput additionally carries standard input for
// the bootstrap file. The host's runtime and the clean machine's private runtime are
// two instances of it.
type StoreRuntime struct {
	Exec          container.Exec
	RunInput      func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)
	privateSocket string
	jobImages     map[string]string // the ID of the pinned image of each engine on the job runtime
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

// loadStore loads the exact image of an engine, selected by digest on the job runtime, into
// a private runtime. The private daemon has no route to the upstream registry. No tag,
// registry mirror or archive on the clean machine is needed; the private store dies with its
// volume.
func loadStore(ctx context.Context, socket, engine, image string) (string, error) {
	if !filepath.IsAbs(socket) {
		return "", fmt.Errorf("private runtime socket must be absolute")
	}
	digest, config := container.StoreIDs(engine)
	name, _, _ := strings.Cut(image, ":")
	id, err := imageID(name + "@" + digest)
	if err != nil {
		return "", err
	}
	if id != digest && id != config {
		return "", fmt.Errorf("job runtime does not hold the pinned image of the %s", engine)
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
		return "", fmt.Errorf("save the pinned %s: %w", engine, err)
	}
	loadErr := load.Run()
	_ = reader.Close()
	saveErr := save.Wait()
	if loadErr != nil {
		return "", fmt.Errorf("load the %s on the private runtime: %w", engine, loadErr)
	}
	if saveErr != nil {
		return "", fmt.Errorf("save the pinned %s: %w", engine, saveErr)
	}
	return id, nil
}

// jobImages acquires the image of each engine on the job runtime, tracks any new digest
// reference for cleanup, and returns their IDs.
func (x *Exit) jobImages(t *testing.T) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for _, e := range storeEngines {
		id, err := imageID(x.objects().pull(e[1]))
		if err != nil || id == "" {
			t.Fatalf("cannot confirm the image of the %s after acquisition: %v", e[0], err)
		}
		ids[e[0]] = id
	}
	return ids
}

// StartStores is the package's StartStores with the bootstrap file that the release of the
// exit ships beside its aiopsctl.
func (x *Exit) StartStores(t *testing.T, refsDir string, rt StoreRuntime) Stores {
	t.Helper()
	rt.jobImages = x.jobImages(t)
	return StartStores(t, Read(t, filepath.Join(filepath.Dir(x.AIOPSctl), BootstrapFile)), refsDir, rt)
}

// SmokeStores starts both stores on the job runtime, on the network of the author's machine
// m, for the test, and returns the flags by which plugin smoke of in-process code names them
// on the build path of the exit (ADR-064 decision 37). On the image path the container
// runtime of m runs the builder image on its host network, which is that of m.
func (x *Exit) SmokeStores(t *testing.T, m *Machine) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	rt := HostStoreRuntime()
	rt.jobImages = x.jobImages(t)
	db, objects := startBoth(ctx, t, rt, x.objects().name(m.Name))
	flags := []string{"--dsn", db.NetworkDSN, "--s3", objects.NetworkDSN}
	if x.Builder == "image" {
		flags = append(flags, "--network", "host")
	}
	return flags
}

// LoadStores loads the pinned images of both stores into the container runtime of m, on
// which plugin smoke of remote code starts stores of its own: no registry that m reaches has
// them.
func (x *Exit) LoadStores(t *testing.T, m *Machine) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	x.jobImages(t)
	for _, e := range storeEngines {
		if _, err := loadStore(ctx, m.RuntimeSocket(), e[0], e[1]); err != nil {
			t.Fatalf("prepare the stores of plugin smoke: %v", err)
		}
	}
}

// Stores are the started stores, the database and the object store, and the references
// directory of an exit's clean machine.
type Stores struct {
	Store, Objects container.Store
	RefsDir        string
}

// RefsDirForHome is the references directory beside the site home of the clean machine.
func RefsDirForHome(home string) string {
	return filepath.Join(filepath.Dir(home), "refs")
}

// startBoth starts both stores of one owner on network, or on a network of their own where
// it is empty, and removes them when the test ends.
func startBoth(ctx context.Context, t testing.TB, rt StoreRuntime, network string) (db, objects container.Store) {
	t.Helper()
	owner := container.NewStoreOwner()
	var started []container.Store
	for _, e := range storeEngines {
		request := container.StoreRequest{Engine: e[0], Owner: owner, Network: network, NetworkOnly: true, Loaded: rt.jobImages[e[0]]}
		if rt.privateSocket != "" {
			var err error
			if request.Loaded, err = loadStore(ctx, rt.privateSocket, e[0], e[1]); err != nil {
				t.Fatalf("prepare private store: %v", err)
			}
		}
		st, err := rt.runtime().StartStore(ctx, request) // one that fails removes those of its owner
		if err != nil {
			t.Fatalf("start the exit's %s: %v", e[0], err)
		}
		if len(started) == 0 {
			t.Cleanup(func() {
				cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if err := rt.runtime().CleanStores(cctx, owner); err != nil && !strings.Contains(err.Error(), "No such") {
					t.Errorf("stop the exit's stores: %v", err)
				}
			})
		}
		started, network = append(started, st), st.Network
	}
	return started[0], started[1]
}

// StartStores starts the database and the object store on rt through internal/container on
// one network, writes the bootstrap file and those that the rows of aiops-base name into
// refsDir, runs the bootstrap file, and removes the stores and their network when the test
// ends.
func StartStores(t testing.TB, bootstrap, refsDir string, rt StoreRuntime) Stores {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	db, objects := startBoth(ctx, t, rt, "")
	refs, err := smokeboot.Refs(db.NetworkDSN, RolePrefix, objects.NetworkDSN)
	if err != nil {
		t.Fatal(err)
	}
	refs[BootstrapFile] = []byte(bootstrap)
	if err := os.MkdirAll(refsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range refs {
		if err := os.WriteFile(filepath.Join(refsDir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rt.RunInput(ctx, "docker", []string{"exec", "-i", "-e", "PGOPTIONS=-c aiops.bootstrap_role_prefix=" + RolePrefix, db.Container,
		"psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-f", "-"}, refs[BootstrapFile]); err != nil {
		t.Fatalf("apply the bootstrap file on %s: %v", db.Container, err)
	}
	return Stores{Store: db, Objects: objects, RefsDir: refsDir}
}

// CheckStoreNetwork checks the isolated kernel and its two stores on the same daemon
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
	got := map[string]bool{}
	for id, member := range network.Containers {
		got[member.Name] = id != kernelID
	}
	if len(network.Containers) != 3 || kernelID == "" || network.Containers[kernelID].Name == "" || !got[s.Store.Container] || !got[s.Objects.Container] {
		return fmt.Errorf("the store network must contain the kernel, the database and the object store only")
	}
	return nil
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
