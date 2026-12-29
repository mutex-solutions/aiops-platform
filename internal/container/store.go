// SPDX-License-Identifier: Apache-2.0

package container

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The store action of the toolbox (ADR-064 decision 36): start the register's image of an
// engine, PostgreSQL or the object store, by digest on a network with no route out,
// publish its port on the host loopback, wait until it is ready, and remove the container
// and any network that this action made when asked to stop. Docker and rootless Podman are supported; rootful Podman is refused
// as for Unit and Boot (ADR-047 decision 69).

const (
	// PostgresImage is the register's PostgreSQL 16.15 image, pinned by digest
	// (tools/upstream-components.yaml, ADR-064 decision 50).
	PostgresImage = "postgres:16.15-trixie@sha256:43f9275df91e012c3da3d86bea5d7bb5e67a473296cc906c5f9e80b8176b1a37"
	// PostgresConfigID is the config descriptor of that linux/amd64 manifest.
	// An offline Docker load may discard RepoDigests but preserves this ID.
	PostgresConfigID = "sha256:ba07bdb15f0f2ac1ba7a88891da731cae65ac36d663fdb7de8f698ea47e0e381"
	// Postgres18Image and Postgres18ConfigID pin the linux/amd64 image of the postgres-18 job.
	Postgres18Image    = "postgres:18.7-trixie@sha256:07315615d76e42127d2030b527f049d8a0af49e64f2b6fe6fcde26f9ce4bf786"
	Postgres18ConfigID = "sha256:d476eb14946f8bdb46d61e914fdba97ba0d471db07f0d96b111235dff4b1489c"
	// ObjectStoreImage is the register's SeaweedFS 4.57 image, the linux/amd64 manifest
	// pinned by digest, and ObjectStoreConfigID its config descriptor.
	ObjectStoreImage    = "chrislusf/seaweedfs:4.57@sha256:565d076faa982b4bf170651ca9431c9d5a55340b557a195c36bb8f0540027580"
	ObjectStoreConfigID = "sha256:b972322f37c67f1b3824d17a9e06057dbf14e047d39f6b2e90b495857b2dd3b4"
	// ObjectStoreBucket is the bucket that the object store makes at its start.
	ObjectStoreBucket = "aiops-test"
	// StoreLabel marks the containers and networks of the store test harness.
	StoreLabel = "org.aiops.store"
	ownerLabel = StoreLabel + ".owner="
	// storeBound is how long StartStore waits for the store to be ready.
	storeBound = 2 * time.Minute
	// databaseConnections are for the packages that go test runs at once.
	databaseConnections = 400
	// storePoll is the readiness polling interval.
	storePoll = 100 * time.Millisecond
)

// engine is one kind of test store: the label that its names hold, its image with the
// config ID, its port, the options, the environment and the command of its container, the
// command in the container that answers 0 once the store named name is ready, the one of
// the relay in front of it, and the URL of a client that reaches it at host and port.
type engine struct {
	name, label, image, config, port, data string
	options, command                       []string
	env                                    func(key [2]string) []string
	ready, relayed                         func(name string) []string
	url                                    func(key [2]string, host, port string) string
}

// PostgreSQL 18 puts its versioned data directory under the parent volume.
var postgresImages = map[string]struct{ image, config, data string }{
	"16": {PostgresImage, PostgresConfigID, DatabaseData},
	"18": {Postgres18Image, Postgres18ConfigID, "/var/lib/postgresql"},
}

// Every service of SeaweedFS that no S3 call needs is off, and so is the report of its
// cluster to the project (weed/command/mini.go at 4.57). It reads its one identity from
// the environment, so the store answers no unsigned call and no key is in an argument.
var engines = []engine{{
	name: launch.StoreDatabase, label: "postgres", port: "5432",
	options: []string{"--env", "POSTGRES_HOST_AUTH_METHOD=trust", "--env", "POSTGRES_DB=postgres"},
	command: []string{"-c", "max_connections=" + strconv.Itoa(databaseConnections)},
	env:     func([2]string) []string { return nil },
	ready:   pgReady, relayed: pgReady,
	url: func(_ [2]string, host, port string) string {
		return "postgres://postgres@" + net.JoinHostPort(host, port) + "/postgres?sslmode=disable"
	},
}, {
	name: launch.StoreObject, label: "object-store", image: ObjectStoreImage, config: ObjectStoreConfigID, port: "8333",
	options: []string{"--env", "AWS_ACCESS_KEY_ID", "--env", "AWS_SECRET_ACCESS_KEY"},
	command: []string{"mini", "-dir=/data", "-ip=127.0.0.1", "-ip.bind=0.0.0.0", "-s3.port=8333", "-bucket=" + ObjectStoreBucket,
		"-master.telemetry=false", "-webdav=false", "-mq.broker=false", "-vector=false", "-s3.port.iceberg=0", "-s3.port.lance=0"},
	env: func(key [2]string) []string {
		return []string{"AWS_ACCESS_KEY_ID=" + key[0], "AWS_SECRET_ACCESS_KEY=" + key[1]}
	},
	// A signed list of the bucket, which exists only once every service runs.
	ready: func(name string) []string {
		return []string{"sh", "-c", `curl -sf -m 5 -o /dev/null --aws-sigv4 aws:amz:us-east-1:s3 --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" "$0"`,
			"http://" + name + ":8333/" + ObjectStoreBucket}
	},
	// The relay holds no key: any answer of the store has passed it.
	relayed: func(name string) []string {
		return []string{"curl", "-s", "-m", "5", "-o", "/dev/null", "http://" + name + ":8333/"}
	},
	url: func(key [2]string, host, port string) string {
		return "http://" + key[0] + ":" + key[1] + "@" + net.JoinHostPort(host, port) + "/" + ObjectStoreBucket
	},
}}

// pgReady probes TCP to avoid the socket-only server that runs during image initialization.
func pgReady(name string) []string {
	return []string{"pg_isready", "-h", name, "-U", "postgres", "-d", "postgres"}
}

// engineOf is the engine of a request, the database where name is empty.
func engineOf(name, postgresMajor string) (engine, error) {
	i := slices.IndexFunc(engines, func(e engine) bool { return e.name == cmp.Or(name, launch.StoreDatabase) })
	if i < 0 {
		return engine{}, fmt.Errorf("no test store %q: %s or %s", name, launch.StoreDatabase, launch.StoreObject)
	}
	e := engines[i]
	if e.name == launch.StoreDatabase {
		pg, ok := postgresImages[cmp.Or(postgresMajor, "16")]
		if !ok {
			return engine{}, errors.New("the PostgreSQL major must be 16 or 18")
		}
		e.image, e.config, e.data = pg.image, pg.config, pg.data
	}
	return e, nil
}

// StoreRequest is the start of one test store of Engine, launch.StoreDatabase where empty,
// or launch.StoreObject. Image is the register's image of that engine where empty; it must
// be a reference of a registry by digest. Network is an existing internal network to
// attach to, or empty to create one for the run; Name is the container name where empty a
// unique name is made. Bound bounds the readiness wait. A failed start removes every
// resource of Owner, so two stores with one owner start and go together.
type StoreRequest struct {
	Engine               string
	Image, Network, Name string
	Owner                string                 // Fresh per start; the harness can persist it before creating anything.
	NetworkOnly          bool                   // Exit kernels have no host client; leave Host, Port and DSN empty.
	Loaded               string                 // ID exported by the job for its private exit daemon, or empty.
	RelayBinary          func() (string, error) // Optional static Linux executable that calls Relay, for Docker's internal-only networks.
	Bound                time.Duration
	PostgresMajor        string // Selects the pinned database image; empty means 16.
	Memory               bool   // The database, and no other engine, keeps its data in memory.
}

// DatabaseData is the volume in which the PostgreSQL 16 image keeps its data, and
// databaseMemory the bound of data in memory: the log has 1 GiB before a checkpoint, and the
// databases of a run less than the rest.
const (
	DatabaseData   = "/var/lib/postgresql/data"
	databaseMemory = 4 << 30
)

// Store is the running test store of Engine: the container and network names, whether the
// network was created by this start, the loopback address and port, the DSN for a caller on
// the host and the DSN for a container attached to the same network, each, for the object
// store, the URL http://<key id>:<secret>@<host>:<port>/<bucket>.
type Store struct {
	Engine, Owner      string
	Container, Network string
	NetworkCreated     bool
	Host, Port         string
	DSN, NetworkDSN    string
}

// RunNetwork is a separate internal network of a test run that the stores are attached
// to and that the builder image or kernel container joins, with the DSN of the database
// and the URL of the object store, S3, that a container on it reaches them by, "" for a
// store that is not on it. Its name is never the kernel store network's name.
type RunNetwork struct {
	Name, DSN, S3 string
}

var storeOwner = regexp.MustCompile(`^[a-f0-9]{32}$`)

// NewStoreOwner identifies just one start, including both networks and any
// resources created by the runtime before a command reported failure.
func NewStoreOwner() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (r Runtime) storeProgram(ctx context.Context) (string, error) {
	s, err := r.server(ctx)
	if err != nil {
		return "", err
	}
	if !s.podman() {
		return "docker", nil
	}
	rootless, err := r.rootless(ctx, s)
	if err != nil {
		return "", err
	}
	if !rootless {
		return "", fmt.Errorf("%w: podman: rootful Podman runs no test store", launch.ErrNoRuntime)
	}
	return "podman", nil
}

// StoreIDs returns the manifest and config IDs of the pinned image on containerd and
// classic Docker respectively. An empty postgresMajor selects PostgreSQL 16.
func StoreIDs(name, postgresMajor string) (string, string) {
	e, _ := engineOf(name, postgresMajor)
	return e.ids()
}

func (e engine) ids() (string, string) {
	_, digest, _ := strings.Cut(e.image, "@")
	return digest, e.config
}

func (r Runtime) loadedStore(ctx context.Context, prog string, e engine, exported string) (string, error) {
	manifest, config := e.ids()
	if exported != manifest && exported != config {
		return "", fmt.Errorf("%w: unrecognized store image ID", launch.ErrNoImage)
	}
	// A save/load between the two stores can change which ID is addressable.
	other := config
	if exported == config {
		other = manifest
	}
	for _, id := range []string{exported, other} {
		out, err := r.run(ctx, Cmd{Name: prog, Args: []string{"image", "inspect", "--format", "{{.Id}} {{.Os}}/{{.Architecture}}", id}})
		if err != nil {
			if e := err.Error(); strings.Contains(e, "No such") || strings.Contains(e, "no such") || strings.Contains(e, "not known") {
				continue
			}
			return "", fmt.Errorf("inspect the loaded %s: %w", e.label, err)
		}
		if "sha256:"+strings.TrimPrefix(strings.TrimSpace(string(out)), "sha256:") != id+" linux/amd64" { // Podman reports an ID with no prefix
			return "", fmt.Errorf("%w: wrong image ID or platform of %s after load", launch.ErrNoImage, e.label)
		}
		return id, nil
	}
	return "", fmt.Errorf("%w: pinned %s absent after load", launch.ErrNoImage, e.label)
}

// StartStore starts a container of the engine from the pinned image by digest, attaches it
// to an internal network that it creates or that q gives, publishes its port on
// loopback unless NetworkOnly, and waits within q.Bound until it is ready. A failure
// removes every container and network of the owner.
func (r Runtime) StartStore(ctx context.Context, q StoreRequest) (_ Store, err error) {
	e, err := engineOf(q.Engine, q.PostgresMajor)
	if err != nil {
		return Store{}, err
	}
	ref := cmp.Or(q.Image, e.image)
	if !reference(ref) {
		return Store{}, fmt.Errorf("%w: %s: no reference of a registry by digest, <name>@sha256:<digest>", launch.ErrNoImage, ref)
	}
	owner := q.Owner
	if owner == "" {
		owner = NewStoreOwner()
	}
	if !storeOwner.MatchString(owner) {
		return Store{}, errors.New("invalid test store owner")
	}
	prog, err := r.storeProgram(ctx)
	if err != nil {
		return Store{}, err
	}
	if q.Loaded != "" {
		if !q.NetworkOnly || ref != e.image || prog != "docker" {
			return Store{}, fmt.Errorf("%w: offline mode requires the pinned Docker exit store", launch.ErrNoImage)
		}
		ref, err = r.loadedStore(ctx, prog, e, q.Loaded)
		if err != nil {
			return Store{}, err
		}
	}
	suffix := owner[:16]
	undo := func(cause error) (Store, error) {
		cctx, cancel := detached(ctx)
		defer cancel()
		if err := r.CleanStores(cctx, owner); err != nil {
			return Store{Owner: owner}, errors.Join(cause, err)
		}
		return Store{}, cause
	}
	name := q.Name
	if name == "" {
		name = "aiops-store-" + e.label + "-" + suffix
	}
	network, madeNet := q.Network, false
	if network == "" {
		network, madeNet = "aiops-store-"+suffix, true
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"network", "create", "--internal", "--label", StoreLabel + "=" + e.label, "--label", ownerLabel + owner, network}}); err != nil {
			return undo(fmt.Errorf("%s network create --internal %s: %w", prog, network, err))
		}
	}
	if q.Loaded == "" {
		held, _, err := r.held(ctx, prog == "podman", ref)
		if err != nil {
			return undo(err)
		}
		if !held && ref == e.image {
			// A runtime with no route to the registry has the image from a load, which keeps
			// the ID, the digest of its content, and drops the reference.
			if id, err := r.loadedStore(ctx, prog, e, e.config); err == nil {
				ref, e.image, held = id, id, true
			}
		}
		if !held {
			if err := r.pullImage(ctx, prog, ref, Transient); err != nil {
				return undo(fmt.Errorf("%s pull %s: %w", prog, ref, err))
			}
		}
	}
	args := []string{"run"}
	if q.Memory && e.name == launch.StoreDatabase {
		args = append(args, "--mount", fmt.Sprintf("type=tmpfs,destination=%s,tmpfs-size=%d", e.data, int64(databaseMemory)))
	}
	args = append(args, "-d", "--name", name, "--pull=never", "--network", network,
		"--label", StoreLabel+"="+e.label, "--label", ownerLabel+owner)
	if !q.NetworkOnly {
		args = append(args, "-p", "127.0.0.1::"+e.port)
	}
	args = append(args, e.options...)
	if prog == "podman" {
		args = append(args, "--http-proxy=false")
	}
	args = append(append(args, ref), e.command...)
	key := [2]string{"aiops" + NewStoreOwner()[:16], NewStoreOwner()} // read by the object store alone
	if _, err := r.run(ctx, Cmd{Name: prog, Args: args, Env: e.env(key)}); err != nil {
		return undo(fmt.Errorf("%s run of %s: %w", prog, ref, err))
	}
	bound := q.Bound
	if bound <= 0 {
		bound = storeBound
	}
	readyCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if err := r.ready(readyCtx, prog, name, e.ready(name), bound); err != nil {
		return undo(err)
	}
	st := Store{
		Engine: e.name, Owner: owner, Container: name, Network: network, NetworkCreated: madeNet, NetworkDSN: e.url(key, name, e.port),
	}
	if q.NetworkOnly {
		return st, nil
	}
	port, err := r.publishedPort(readyCtx, prog, name, e.port)
	if errors.Is(err, errUnpublished) && prog == "docker" && q.RelayBinary != nil && ref == e.image && q.Name == "" {
		port, err = r.publishStore(readyCtx, e, st, q.RelayBinary, bound)
	}
	if err != nil {
		return undo(err)
	}
	st.Host, st.Port = "127.0.0.1", port
	st.DSN = e.url(key, st.Host, port)
	return st, nil
}

// ExposeStore creates a separate internal run network labelled for the store harness,
// attaches each of stores, which one owner started, to it, and returns its name with the
// URLs that a container on it reaches them by. The stores' own network, the kernel's store
// network, is neither returned nor joined by a builder container. A failure removes the
// network it made.
func (r Runtime) ExposeStore(ctx context.Context, stores ...Store) (RunNetwork, error) {
	if len(stores) == 0 || slices.ContainsFunc(stores, func(s Store) bool { return s.Container == "" || s.NetworkDSN == "" }) {
		return RunNetwork{}, errors.New("a store has no container or network DSN to expose")
	}
	if owner := stores[0].Owner; !storeOwner.MatchString(owner) || slices.ContainsFunc(stores, func(s Store) bool { return s.Owner != owner }) {
		return RunNetwork{}, errors.New("invalid test store owner")
	}
	prog, err := r.storeProgram(ctx)
	if err != nil {
		return RunNetwork{}, err
	}
	run := RunNetwork{Name: "aiops-run-" + NewStoreOwner()[:16]}
	created, err := r.run(ctx, Cmd{Name: prog, Args: []string{"network", "create", "--internal", "--label", StoreLabel + "=run", "--label", ownerLabel + stores[0].Owner, run.Name}})
	if err != nil {
		return RunNetwork{}, fmt.Errorf("%s network create --internal %s: %w", prog, run.Name, err)
	}
	for i, s := range stores {
		if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"network", "connect", run.Name, s.Container}}); err != nil {
			if id := strings.TrimSpace(string(created)); storeResourceID.MatchString(id) {
				cctx, cancel := detached(ctx)
				defer cancel()
				for _, joined := range stores[:i] { // a network with a member is not removed
					_, leaveErr := r.run(cctx, Cmd{Name: prog, Args: []string{"network", "disconnect", id, joined.Container}})
					err = errors.Join(err, leaveErr)
				}
				_, removeErr := r.run(cctx, Cmd{Name: prog, Args: []string{"network", "rm", id}})
				err = errors.Join(err, removeErr)
			}
			return RunNetwork{}, fmt.Errorf("%s network connect %s %s: %w", prog, run.Name, s.Container, err)
		}
		if s.Engine == launch.StoreObject {
			run.S3 = s.NetworkDSN
		} else {
			run.DSN = s.NetworkDSN
		}
	}
	return run, nil
}

// Psql runs the statement sql on the database st as its superuser, through the psql of its
// container, since the network of a store has no route to the host. options are the start
// options of the session.
func (r Runtime) Psql(ctx context.Context, st Store, options, sql string) error {
	prog, err := r.storeProgram(ctx)
	if err != nil {
		return err
	}
	_, err = r.run(ctx, Cmd{Name: prog, Args: []string{"exec", "-e", "PGOPTIONS=" + options, st.Container,
		"psql", "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-q", "-c", sql}})
	return err
}

// ready runs the probe in the container name until it answers 0.
func (r Runtime) ready(ctx context.Context, prog, name string, probe []string, bound time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	for {
		if _, err := r.run(ctx, Cmd{Name: prog, Args: append([]string{"exec", name}, probe...)}); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the store container %s was not ready within %s: %w", name, bound, ctx.Err())
		case <-time.After(storePoll):
		}
	}
}

var errUnpublished = errors.New("no loopback port for the store")

// publishedPort reads the loopback host port of port/tcp of the container name.
func (r Runtime) publishedPort(ctx context.Context, prog, name, port string) (string, error) {
	out, err := r.run(ctx, Cmd{Name: prog, Args: []string{"container", "inspect", "--format", "{{json .NetworkSettings.Ports}}", name}})
	if err != nil {
		return "", fmt.Errorf("%s container inspect %s: %w", prog, name, err)
	}
	var ports map[string][]struct{ HostIP, HostPort string }
	if err := json.Unmarshal(out, &ports); err != nil {
		return "", fmt.Errorf("%s container inspect %s: %w", prog, name, err)
	}
	bindings := ports[port+"/tcp"]
	if len(bindings) == 0 {
		return "", fmt.Errorf("%s: %s: %w", prog, name, errUnpublished)
	}
	b := bindings[0]
	host, err := strconv.ParseUint(b.HostPort, 10, 16)
	if len(bindings) != 1 || b.HostIP != "127.0.0.1" || err != nil || host == 0 {
		return "", fmt.Errorf("%s: %s: expected a single IPv4 loopback binding for port %s", prog, name, port)
	}
	return b.HostPort, nil
}

// Docker 29 does not publish ports on internal-only networks. The relay is
// the sole member of a dedicated publishing bridge. It holds no credentials,
// and the store never joins that bridge. Both share the start's cleanup label.
func (r Runtime) publishStore(ctx context.Context, e engine, st Store, binary func() (string, error), bound time.Duration) (string, error) {
	path, err := binary()
	if err != nil {
		return "", err
	}
	// go run may produce a private executable. Give the unprivileged relay a
	// read-only copy, kept alive by the bind mount after this process exits.
	bin, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "aiops-store-relay-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path = filepath.Join(dir, "relay")
	if err := os.WriteFile(path, bin, 0o500); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o555); err != nil {
		return "", err
	}
	bridge, relay := "aiops-publish-"+e.label+"-"+st.Owner[:16], "aiops-relay-"+e.label+"-"+st.Owner[:16]
	labels := []string{"--label", StoreLabel + "=relay", "--label", ownerLabel + st.Owner}
	create := append([]string{"network", "create"}, labels...)
	if _, err := r.run(ctx, Cmd{Name: "docker", Args: append(create, bridge)}); err != nil {
		return "", fmt.Errorf("create publishing bridge: %w", err)
	}
	args := []string{"run", "-d", "--name", relay, "--pull=never", "--network", bridge, "--network", st.Network,
		"--user", "65532:65532", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--mount", "type=bind,readonly," + csvField("src="+path) + ",dst=" + relayPath, "--entrypoint", relayPath,
		"-p", "127.0.0.1::" + e.port}
	args = append(args, labels...)
	args = append(args, e.image, relayFlag, st.Container)
	if _, err := r.run(ctx, Cmd{Name: "docker", Args: args}); err != nil {
		return "", fmt.Errorf("start the relay of %s: %w", e.label, err)
	}
	if err := r.ready(ctx, "docker", relay, e.relayed(relay), bound); err != nil {
		return "", err
	}
	return r.publishedPort(ctx, "docker", relay, e.port)
}

// StopStore selects resources by the start's unique label. Names may have been
// reused and NetworkCreated is not proof that a caller owns a network.
func (r Runtime) StopStore(ctx context.Context, s Store) error {
	return r.CleanStores(ctx, s.Owner)
}

// CleanStores removes only the containers and networks of one start. Never
// fall back to the shared store label, even after an interrupted start.
func (r Runtime) CleanStores(ctx context.Context, owner string) error {
	if !storeOwner.MatchString(owner) {
		return errors.New("invalid test store owner")
	}
	prog, err := r.storeProgram(ctx)
	if err != nil {
		return err
	}
	filter := "label=" + ownerLabel + owner
	networks := []string{"network", "ls", "-q", "--no-trunc"}
	if prog == "podman" {
		// Podman's quiet network listing returns names, not IDs.
		networks = []string{"network", "ls", "--format", "{{.ID}}", "--no-trunc"}
	}
	var errs []error
	for _, action := range []struct{ list, remove []string }{
		{[]string{"ps", "-aq", "--no-trunc"}, []string{"rm", "-f", "-v"}},
		{networks, []string{"network", "rm"}},
	} {
		out, err := r.run(ctx, Cmd{Name: prog, Args: append(action.list, "--filter", filter)})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %v: %w", prog, action.list, err))
			continue
		}
		for _, id := range strings.Fields(string(out)) {
			if !storeResourceID.MatchString(id) {
				return errors.New("invalid test store resource ID")
			}
			_, err := r.run(ctx, Cmd{Name: prog, Args: append(action.remove, id)})
			if err != nil && !strings.Contains(err.Error(), "No such") && !strings.Contains(err.Error(), "not found") {
				errs = append(errs, fmt.Errorf("%s %v %s: %w", prog, action.remove, id, err))
			}
		}
	}
	return errors.Join(errs...)
}

var storeResourceID = regexp.MustCompile(`^[a-f0-9]{64}$`)
