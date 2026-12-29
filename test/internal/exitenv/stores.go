// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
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
	digest, config := container.StoreIDs(engine, "")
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

// StoreSet says which stores an environment has and on which network. The database is in
// every set.
type StoreSet struct {
	Objects bool   // the object store beside the database
	Network string // the network that they join, of MachineNetwork; a network of their own where empty
	Memory  bool   // the database keeps its data in memory, and not on the disk of rt
}

// StartStoreSet starts the stores of q on rt and removes them when t ends. With a
// references directory they are those of a site, as StartStores leaves them, with the
// bootstrap file that the release of the exit ships beside its aiopsctl. With none they are
// throwaway stores of the suites of an environment, which NetworkDSN of each names to it
// (ADR-064 decisions 36 and 42).
func (x *Exit) StartStoreSet(t *testing.T, refsDir string, rt StoreRuntime, q StoreSet) Stores {
	t.Helper()
	rt.jobImages = x.jobImages(t)
	if refsDir != "" {
		return StartStores(t, Read(t, filepath.Join(filepath.Dir(x.AIOPSctl), BootstrapFile)), refsDir, rt, q)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	return startSet(ctx, t, rt, q, nil)
}

// MachineNetwork is the network of the machine that Networks made as name.
func (x *Exit) MachineNetwork(name string) string { return x.objects().name(name) }

// suiteStores returns the URLs, on the host, of the database and of the object store for
// the suites that the pipeline runs: those of AIOPS_TEST_DSN and AIOPS_TEST_S3 and, where
// one is not set, those of throwaway stores that it starts for the exit (ADR-064 decisions
// 42 and 55).
func (x *Exit) suiteStores() (dsn, s3 string) {
	t := x.t
	t.Helper()
	dsn, s3 = os.Getenv("AIOPS_TEST_DSN"), os.Getenv(builder.S3Var)
	if dsn != "" && s3 != "" {
		return dsn, s3
	}
	if x.suite == nil {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		x.jobImages(t)
		st := startSet(ctx, t, HostStoreRuntime(), StoreSet{Objects: true}, x.relay)
		x.suite = &st
	}
	return cmp.Or(dsn, x.suite.Store.DSN), cmp.Or(s3, x.suite.ObjectStore.DSN)
}

// relay builds the static program that forwards a loopback port to a store on an internal
// network, whose ports Docker does not publish.
func (x *Exit) relay() (string, error) {
	out := filepath.Join(x.Root, "relay", "teststores")
	cmd := exec.Command("go", "build", "-o", out, "./tools/teststores")
	cmd.Dir, cmd.Env = x.Repo, append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly")
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build of tools/teststores: %w: %s", err, b)
	}
	return out, nil
}

// SmokeStores starts both stores on the job runtime, on the network of the author's machine
// m, for the test, and returns the flags by which plugin smoke of in-process code names them
// on the build path of the exit (ADR-064 decision 37). On the image path the container
// runtime of m runs the builder image on its host network, which is that of m.
func (x *Exit) SmokeStores(t *testing.T, m *Machine) []string {
	t.Helper()
	s := x.StartStoreSet(t, "", HostStoreRuntime(), StoreSet{Objects: true, Network: x.MachineNetwork(m.Name)})
	flags := []string{"--dsn", s.Store.NetworkDSN, "--s3", s.ObjectStore.NetworkDSN}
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

// Stores are the started stores of one owner, the database and, where the set has one, the
// object store, on the runtime rt, and the references directory of an exit's clean machine.
type Stores struct {
	Store, ObjectStore container.Store
	RefsDir            string
	rt                 StoreRuntime
}

// RefsDirForHome is the references directory beside the site home of the clean machine.
func RefsDirForHome(home string) string {
	return filepath.Join(filepath.Dir(home), "refs")
}

// startSet starts the stores of q with one owner and removes them when the test ends. They
// have no port on the host, except where relay is given, the program that forwards one. With no
// relay the database keeps the time of each commit, from which an exit reads the order of
// the commits (ADR-064 decision 42, X3 and X4), and how long the flushes of its log took.
func startSet(ctx context.Context, t testing.TB, rt StoreRuntime, q StoreSet, relay func() (string, error)) Stores {
	t.Helper()
	owner, network := container.NewStoreOwner(), q.Network
	s := Stores{rt: rt}
	for i, e := range storeEngines {
		if e[0] == launch.StoreObject && !q.Objects {
			continue
		}
		request := container.StoreRequest{Engine: e[0], Owner: owner, Network: network, RelayBinary: relay, Memory: q.Memory}
		if relay == nil {
			request.NetworkOnly, request.Loaded = true, rt.jobImages[e[0]]
		}
		runtime := rt.runtime()
		if e[0] == launch.StoreDatabase && relay == nil { // a relay runs in a container of its own, with other arguments
			runtime.Exec = func(ctx context.Context, c container.Cmd) ([]byte, error) {
				if c.Args[0] == "run" { // whose arguments end with those of the server
					c.Args = append(slices.Clone(c.Args), "-c", "track_commit_timestamp=on", "-c", "track_wal_io_timing=on")
				}
				return rt.Exec(ctx, c)
			}
		}
		if rt.privateSocket != "" {
			var err error
			if request.Loaded, err = loadStore(ctx, rt.privateSocket, e[0], e[1]); err != nil {
				t.Fatalf("prepare private store: %v", err)
			}
		}
		st, err := runtime.StartStore(ctx, request) // one that fails removes those of its owner
		if err != nil {
			t.Fatalf("start the exit's %s: %v", e[0], err)
		}
		if i == 0 {
			t.Cleanup(func() {
				cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if err := rt.runtime().CleanStores(cctx, owner); err != nil && !strings.Contains(err.Error(), "No such") {
					t.Errorf("stop the exit's stores: %v", err)
				}
			})
		}
		if network = st.Network; e[0] == launch.StoreObject {
			s.ObjectStore = st
		} else {
			s.Store = st
		}
	}
	return s
}

// StartStores starts the stores of q on rt through internal/container on one network, writes
// the bootstrap file and those that the rows of aiops-base name into refsDir, runs the
// bootstrap file, and removes the stores and their network when the test ends. The rows of
// aiops-base name both stores, so a set without the object store fails here.
func StartStores(t testing.TB, bootstrap, refsDir string, rt StoreRuntime, q StoreSet) Stores {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	s := startSet(ctx, t, rt, q, nil)
	refs, err := smokeboot.Refs(s.Store.NetworkDSN, RolePrefix, s.ObjectStore.NetworkDSN)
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
	if _, err := rt.RunInput(ctx, "docker", []string{"exec", "-i", "-e", "PGOPTIONS=-c aiops.bootstrap_role_prefix=" + RolePrefix, s.Store.Container,
		"psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-f", "-"}, refs[BootstrapFile]); err != nil {
		t.Fatalf("apply the bootstrap file on %s: %v", s.Store.Container, err)
	}
	s.RefsDir = refsDir
	return s
}

// CheckStoreNetwork checks the isolated kernel and the stores of its set, and nothing else,
// on the same daemon that created them. A unit network or a publishing bridge is not a substitute.
func (s Stores) CheckStoreNetwork(t testing.TB, kernelID string) {
	t.Helper()
	out, err := s.rt.Exec(t.Context(), container.Cmd{Name: "docker", Args: []string{"network", "inspect", "--format", "{{json .}}", s.Store.Network}})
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
	want := map[string]bool{s.Store.Container: true}
	if s.ObjectStore.Container != "" {
		want[s.ObjectStore.Container] = true
	}
	kernel := false
	for id, member := range network.Containers {
		if id == kernelID && member.Name != "" && !want[member.Name] {
			kernel = true
			continue
		}
		if !want[member.Name] {
			return fmt.Errorf("the store network has the member %q, which is neither the kernel nor a store of the set", member.Name)
		}
		delete(want, member.Name)
	}
	if !kernel || len(want) != 0 {
		return fmt.Errorf("the store network lacks the kernel or a store of the set: kernel %v, absent %v", kernel, slices.Sorted(maps.Keys(want)))
	}
	return nil
}

// DatabaseFiles is the type of the file system that holds the data of the database, as its
// container sees it: tmpfs where they are in memory.
func (s Stores) DatabaseFiles(ctx context.Context) (string, error) {
	out, err := s.rt.RunInput(ctx, "docker", []string{"exec", s.Store.Container, "stat", "-f", "-c", "%T", container.DatabaseData}, nil)
	if err != nil {
		return "", fmt.Errorf("the file system of the database of the exit: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Query runs the one statement sql on the database as its superuser, through the psql of its
// container, and returns the rows as text, a NULL as "". The ASCII unit and record
// separators delimit them, so no value may hold one.
func (s Stores) Query(ctx context.Context, sql string) ([][]string, error) {
	out, err := s.rt.RunInput(ctx, "docker", []string{"exec", "-i", s.Store.Container, "psql", "-X", "-q", "-U", "postgres", "-d", "postgres",
		"-v", "ON_ERROR_STOP=1", "-A", "-t", "-F", "\x1f", "-R", "\x1e", "-f", "-"}, []byte(sql))
	if err != nil {
		return nil, fmt.Errorf("query the database of the exit: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	text, ok := strings.CutSuffix(string(out), "\n") // psql ends the last row so, also one empty value
	if !ok {
		return nil, errors.New("query the database of the exit: the answer is cut off")
	}
	var rows [][]string
	for _, row := range strings.Split(text, "\x1e") {
		rows = append(rows, strings.Split(row, "\x1f"))
	}
	return rows, nil
}

// signedCurl is a request with the key of the store, which its container has in its
// environment, as the readiness probe of internal/container sends it.
const signedCurl = `curl -sSf -m 60 --aws-sigv4 aws:amz:us-east-1:s3 --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY"`

// Objects returns every object of the bucket, its key and its SHA-256 in hexadecimal, read
// inside the container of the object store and not through a provider of blob. The load of a
// site deletes objects meanwhile: one that cannot be read has left when the bucket lists it no
// more, and is an error while it does.
func (s Stores) Objects(ctx context.Context) (map[string]string, error) {
	u, err := url.Parse(s.ObjectStore.NetworkDSN)
	if err != nil || u.Host == "" {
		return nil, errors.New("the set has no object store")
	}
	bucket := "http://" + u.Host + u.Path
	inside := func(stdin, script, arg string) ([]byte, error) {
		out, err := s.rt.RunInput(ctx, "docker", []string{"exec", "-i", s.ObjectStore.Container, "sh", "-c", script, arg}, []byte(stdin))
		if err != nil {
			return nil, fmt.Errorf("read the bucket of the exit: %w", err)
		}
		return out, nil
	}
	escape := func(v string) string { return strings.ReplaceAll(url.QueryEscape(v), "+", "%20") } // as Signature Version 4 encodes
	list := func() (keys []string, err error) {
		for token := ""; ; {
			query := "list-type=2&max-keys=1000"
			if token != "" {
				query = "continuation-token=" + escape(token) + "&" + query
			}
			out, err := inside("", signedCurl+` "$0"`, bucket+"?"+query)
			if err != nil {
				return nil, err
			}
			var page struct {
				XMLName               xml.Name `xml:"ListBucketResult"`
				Contents              []struct{ Key string }
				IsTruncated           bool
				NextContinuationToken string
			}
			if err := xml.Unmarshal(out, &page); err != nil {
				return nil, fmt.Errorf("the list of the bucket of the exit: %w", err)
			}
			for _, o := range page.Contents {
				keys = append(keys, o.Key)
			}
			if !page.IsTruncated {
				return keys, nil
			}
			if page.NextContinuationToken == "" || page.NextContinuationToken == token {
				return nil, errors.New("a page of the list of the bucket is cut and says not where to go on")
			}
			token = page.NextContinuationToken
		}
	}
	keys, err := list()
	if err != nil {
		return nil, err
	}
	got, unread := map[string]string{}, map[string]string{}
	if len(keys) == 0 {
		return got, nil
	}
	var paths strings.Builder
	for _, k := range keys {
		paths.WriteString("/" + strings.ReplaceAll(escape(k), "%2F", "/") + "\n")
	}
	out, err := inside(paths.String(), `set -e; f=$(mktemp); while IFS= read -r p; do if e=$(`+signedCurl+` -o "$f" "$0$p" </dev/null 2>&1); then sha256sum <"$f"; else echo "! $e"; fi; done; rm "$f"`, bucket)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != len(keys) {
		return nil, fmt.Errorf("%d answers of %d objects of the exit", len(lines), len(keys))
	}
	for i, k := range keys {
		sum, _, _ := strings.Cut(lines[i], " ")
		if sum == "!" {
			unread[k] = lines[i]
		} else {
			got[k] = sum
		}
	}
	if len(unread) == 0 {
		return got, nil
	}
	if keys, err = list(); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if why, ok := unread[k]; ok {
			return nil, fmt.Errorf("the bucket of the exit lists %s and does not give it: %s", k, why)
		}
	}
	return got, nil
}

// KernelArgs is KernelArgsFor on the dev profile.
func KernelArgs(home, refsDir, network, routed, image string) []string {
	return KernelArgsFor("dev", home, refsDir, network, routed, image)
}

// The internal listener of a kernel container is on its routed network alone, at the name that the
// container has there: an instance, whose network the container joins too, reaches no listener of it
// (ADR-047 decision 32, point 4; ADR-067 decision 10). AdminLayer is the layer of a profile that
// puts it there, and AdminPort its port, which is published on the loopback of the host.
const (
	adminAlias = "kernel-admin"
	AdminPort  = "8081"
	AdminLayer = `- {id: http-server, config: {listen: {public: "127.0.0.1:8080", internal: "` + adminAlias + ":" + AdminPort + `", edge: "127.0.0.1:8082"}}}` + "\n"
)

// KernelArgsFor is the options and arguments of the kernel container's docker run on the
// store network and on the routed one (ADR-047 decision 15; ADR-067 decision 10): the home read-only at its path, run/, write.lock and the directories that the
// plugin manager writes read-write over it (ADR-067 decision 2), the references
// directory read-only at its path, the user of the test, AIOPS_HOME, the profile with every
// role in the one process, and --refs-dir naming the references directory (ADR-064 decisions
// 34, 36 and 42).
func KernelArgsFor(profile, home, refsDir, network, routed, image string) []string {
	args := []string{"--pull=never", "--network", network, "--network", "name=" + routed + ",alias=" + adminAlias,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", home + ":" + home + ":ro", "-v", refsDir + ":" + refsDir + ":ro"}
	for _, rel := range append([]string{"run", "write.lock"}, operations.Mounts...) {
		p := filepath.Join(home, rel)
		args = append(args, "-v", p+":"+p)
	}
	return append(args, "-e", "AIOPS_HOME="+home, image, "--profile", profile, "--role", "all", "--refs-dir", refsDir)
}
