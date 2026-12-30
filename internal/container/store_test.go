// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// storeFake is a runtime that answers the programs of StartStore, StopStore and
// CleanStores. It holds the pinned image, reports rootless Docker or Podman, and can
// refuse readiness or a run.
type storeFake struct {
	podman, rootful bool
	pulled          bool
	readyAfter      int
	readyCalls      int
	failRun         bool
	failConnect     bool
	failSecond      bool // only the second network connect fails
	calls           []string
	runEnv          []string // the variables of the last run
}

func (f *storeFake) exec(_ context.Context, c Cmd) ([]byte, error) {
	f.calls = append(f.calls, c.Name+" "+strings.Join(c.Args, " "))
	switch {
	case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "version":
		comp := `[{"Name":"Docker Engine"}]`
		if f.podman {
			comp = `[{"Name":"Podman Engine"}]`
		}
		return []byte(`{"Os":"linux","Arch":"amd64","Components":` + comp + `}`), nil
	case c.Name == "podman" && len(c.Args) > 0 && c.Args[0] == "info":
		if f.rootful {
			return []byte("false\n"), nil
		}
		return []byte("true\n"), nil
	case c.Name == "docker" && len(c.Args) > 1 && c.Args[0] == "info":
		return []byte(`["name=rootless"]`), nil
	case (c.Name == "docker" || c.Name == "podman") && len(c.Args) > 0 && c.Args[0] == "image" && c.Args[1] == "inspect":
		return []byte(`["docker.io/library/postgres@sha256:43f9275df91e012c3da3d86bea5d7bb5e67a473296cc906c5f9e80b8176b1a37",` +
			`"docker.io/chrislusf/seaweedfs@sha256:565d076faa982b4bf170651ca9431c9d5a55340b557a195c36bb8f0540027580"] linux/amd64`), nil
	case len(c.Args) > 0 && c.Args[0] == "pull":
		f.pulled = true
		return nil, nil
	case len(c.Args) > 0 && c.Args[0] == "run":
		f.runEnv = c.Env
		if f.failRun {
			return nil, errors.New("run failed")
		}
		return []byte("cid\n"), nil
	case len(c.Args) > 1 && c.Args[0] == "exec":
		f.readyCalls++
		if f.readyCalls <= f.readyAfter {
			return nil, errors.New("not ready")
		}
		return []byte("accepting connections\n"), nil
	case len(c.Args) > 1 && c.Args[0] == "container" && c.Args[1] == "inspect":
		if strings.Contains(c.Args[len(c.Args)-1], "object-store") {
			return []byte(`{"8333/tcp":[{"HostIp":"127.0.0.1","HostPort":"49154"}]}`), nil
		}
		return []byte(`{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}]}`), nil
	case len(c.Args) > 2 && c.Args[0] == "network" && c.Args[1] == "ls":
		return []byte(strings.Repeat("b", 64) + "\n"), nil
	case len(c.Args) > 2 && c.Args[0] == "network" && c.Args[1] == "create":
		return []byte(strings.Repeat("c", 64) + "\n"), nil
	case len(c.Args) > 1 && c.Args[0] == "network" && c.Args[1] == "connect":
		joined := 0
		for _, call := range f.calls {
			if strings.Contains(call, " network connect ") {
				joined++
			}
		}
		if f.failConnect || f.failSecond && joined == 2 {
			return nil, errors.New("connect failed")
		}
		return nil, nil
	case len(c.Args) > 1 && c.Args[0] == "ps":
		return []byte(strings.Repeat("a", 64) + "\n"), nil
	case len(c.Args) > 0 && (c.Args[0] == "rm" || c.Args[0] == "network"):
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected command %s %v", c.Name, c.Args)
}

func hasCall(calls []string, want string) bool {
	for _, c := range calls {
		if c == want {
			return true
		}
	}
	return false
}

func TestStartStoreDocker(t *testing.T) {
	f := &storeFake{}
	st, err := Runtime{Exec: f.exec}.StartStore(t.Context(), StoreRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Container == "" || !strings.HasPrefix(st.Container, "aiops-store-postgres-") {
		t.Errorf("container = %q", st.Container)
	}
	if st.Network == "" || !strings.HasPrefix(st.Network, "aiops-store-") || !st.NetworkCreated {
		t.Errorf("network = %q, created %v", st.Network, st.NetworkCreated)
	}
	if st.Host != "127.0.0.1" || st.Port != "49153" {
		t.Errorf("host %s port %s", st.Host, st.Port)
	}
	if want := "postgres://postgres@127.0.0.1:49153/postgres?sslmode=disable"; st.DSN != want {
		t.Errorf("DSN = %q, want %q", st.DSN, want)
	}
	if want := "postgres://postgres@" + st.Container + ":5432/postgres?sslmode=disable"; st.NetworkDSN != want {
		t.Errorf("NetworkDSN = %q, want %q", st.NetworkDSN, want)
	}
	if !storeOwner.MatchString(st.Owner) || !hasCall(f.calls, "docker network create --internal --label org.aiops.store=postgres --label org.aiops.store.owner="+st.Owner+" "+st.Network) {
		t.Errorf("no internal network create: %q", f.calls)
	}
	run := "docker run -d --name " + st.Container + " --pull=never --network " + st.Network +
		" --label org.aiops.store=postgres --label org.aiops.store.owner=" + st.Owner + " -p 127.0.0.1::5432 --env POSTGRES_HOST_AUTH_METHOD=trust --env POSTGRES_DB=postgres " + PostgresImage + " -c max_connections=400"
	if !hasCall(f.calls, run) {
		t.Errorf("run call differs:\n%q\nwant %q", f.calls, run)
	}
}

// A test store may keep its data in memory, the database alone.
func TestStartStoreInMemory(t *testing.T) {
	for engine, want := range map[string]bool{launch.StoreDatabase: true, launch.StoreObject: false} {
		f := &storeFake{}
		if _, err := (Runtime{Exec: f.exec}).StartStore(t.Context(), StoreRequest{Engine: engine, Memory: true}); err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(f.calls, func(c string) bool {
			return strings.HasPrefix(c, "docker run --mount type=tmpfs,destination=/var/lib/postgresql/data,tmpfs-size=4294967296 -d ")
		}); got != want {
			t.Errorf("%s in memory: %t, want %t: %q", engine, got, want, f.calls)
		}
	}
}

// The race line of the job race runs four packages at once on the one server, whose cases
// open over 70 connections in cmd/aiopsctl/smokeboot alone. PostgreSQL takes 100 by default,
// and refuses what comes on top in whichever case is the last to ask.
func TestStartStoreTakesTheConnectionsOfEveryPackage(t *testing.T) {
	f := &storeFake{}
	if _, err := (Runtime{Exec: f.exec}).StartStore(t.Context(), StoreRequest{}); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasSuffix(c, " "+PostgresImage+" -c max_connections=400") }) {
		t.Errorf("no server with 400 connections: %q", f.calls)
	}
}

// The object store starts from its own pinned image, on the network and with the owner of
// the database where they are given. Its key reaches the container through the
// environment alone, no argument of a command holds it, and the store is ready once a
// signed list of its bucket succeeds (ADR-064 decision 36).
func TestStartStoreObjectStore(t *testing.T) {
	for _, podman := range []bool{false, true} {
		f := &storeFake{podman: podman}
		r := Runtime{Exec: f.exec}
		db, err := r.StartStore(t.Context(), StoreRequest{})
		if err != nil {
			t.Fatal(err)
		}
		f.calls = nil
		st, err := r.StartStore(t.Context(), StoreRequest{Engine: launch.StoreObject, Owner: db.Owner, Network: db.Network})
		if err != nil {
			t.Fatal(err)
		}
		if st.Container != "aiops-store-object-store-"+db.Owner[:16] || st.Owner != db.Owner || st.Network != db.Network || st.NetworkCreated || st.Port != "49154" {
			t.Errorf("store = %+v, beside %+v", st, db)
		}
		u, err := url.Parse(st.DSN)
		if err != nil {
			t.Fatal(err)
		}
		secret, _ := u.User.Password()
		if u.Scheme != "http" || u.Host != "127.0.0.1:49154" || u.Path != "/aiops-test" || len(u.User.Username()) < 16 || len(secret) != 32 {
			t.Errorf("DSN = %q", st.DSN)
		}
		if want := "http://" + u.User.String() + "@" + st.Container + ":8333/aiops-test"; st.NetworkDSN != want {
			t.Errorf("NetworkDSN = %q, want %q", st.NetworkDSN, want)
		}
		if want := []string{"AWS_ACCESS_KEY_ID=" + u.User.Username(), "AWS_SECRET_ACCESS_KEY=" + secret}; !slices.Equal(f.runEnv, want) {
			t.Errorf("the environment of the run = %q, want %q", f.runEnv, want)
		}
		if strings.Contains(strings.Join(f.calls, "\n"), secret) {
			t.Errorf("an argument holds the secret: %q", f.calls)
		}
		prog, proxy := "docker", ""
		if podman {
			prog, proxy = "podman", "--http-proxy=false "
		}
		if want := prog + " run -d --name " + st.Container + " --pull=never --network " + db.Network +
			" --label org.aiops.store=object-store --label org.aiops.store.owner=" + db.Owner + " -p 127.0.0.1::8333 --env AWS_ACCESS_KEY_ID --env AWS_SECRET_ACCESS_KEY " + proxy + ObjectStoreImage +
			" mini -dir=/data -ip=127.0.0.1 -ip.bind=0.0.0.0 -s3.port=8333 -bucket=aiops-test -master.telemetry=false -webdav=false -mq.broker=false -vector=false -s3.port.iceberg=0 -s3.port.lance=0"; !hasCall(f.calls, want) {
			t.Errorf("run call differs:\n%q\nwant %q", f.calls, want)
		}
		if want := prog + " exec " + st.Container + ` sh -c curl -sf -m 5 -o /dev/null --aws-sigv4 aws:amz:us-east-1:s3 --user "$AWS_ACCESS_KEY_ID:$AWS_SECRET_ACCESS_KEY" "$0" http://` + st.Container + ":8333/aiops-test"; !hasCall(f.calls, want) {
			t.Errorf("probe differs:\n%q\nwant %q", f.calls, want)
		}
		again, err := r.StartStore(t.Context(), StoreRequest{Engine: launch.StoreObject})
		if err != nil || again.DSN == st.DSN || again.Network == st.Network || !again.NetworkCreated {
			t.Errorf("a second start = %+v, %v; want a key and a network of its own", again, err)
		}
	}
}

// The probe of the object store signs its request with the key of its environment, and
// fails where the store answers with an error.
func TestObjectStoreProbeSigns(t *testing.T) {
	for _, prog := range []string{"curl", "sh"} {
		if _, err := exec.LookPath(prog); err != nil {
			t.Skipf("the probe runs %s, which the image holds and this host does not", prog)
		}
	}
	e, err := engineOf(launch.StoreObject, "")
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.Contains(auth, "Credential=keyid/") {
			w.WriteHeader(http.StatusForbidden)
		}
		asked <- r.Method + " " + r.URL.Path + " " + auth
	}))
	defer srv.Close()
	probe := func(key string, argv []string) error {
		argv[len(argv)-1] = strings.Replace(argv[len(argv)-1], "http://store:8333", srv.URL, 1)
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), e.env([2]string{key, "secret"})...)
		return cmd.Run()
	}
	if err := probe("keyid", e.ready("store")); err != nil {
		t.Error(err)
	}
	if auth := <-asked; !strings.HasPrefix(auth, "GET /aiops-test AWS4-HMAC-SHA256 Credential=keyid/") || !strings.Contains(auth, "/us-east-1/s3/aws4_request") {
		t.Errorf("the probe asked %q", auth)
	}
	if err := probe("another", e.ready("store")); err == nil {
		t.Error("the probe passed on a refused list")
	}
	<-asked
	if err := probe("", e.relayed("store")); err != nil {
		t.Errorf("the probe of the relay, which holds no key: %v", err)
	}
	if auth := <-asked; auth != "GET / " {
		t.Errorf("the relay asked %q", auth)
	}
	srv.Close()
	if err := probe("", e.relayed("store")); err == nil {
		t.Error("the probe of the relay passed with no store behind it")
	}
}

func TestStartStoreRefusesAnotherEngine(t *testing.T) {
	f := &storeFake{}
	if _, err := (Runtime{Exec: f.exec}).StartStore(t.Context(), StoreRequest{Engine: "queue"}); err == nil || len(f.calls) != 0 {
		t.Errorf("engine queue: %v, ran %q", err, f.calls)
	}
}

func TestStartStoreGivenNetworkAndPodman(t *testing.T) {
	f := &storeFake{podman: true}
	st, err := Runtime{Exec: f.exec}.StartStore(t.Context(), StoreRequest{Network: "given-net", Name: "pg"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Network != "given-net" || st.NetworkCreated || st.Container != "pg" {
		t.Errorf("store = %+v", st)
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "podman network create ") {
		t.Error("given network was created")
	}
	if !hasCall(f.calls, "podman run -d --name pg --pull=never --network given-net --label org.aiops.store=postgres --label org.aiops.store.owner="+st.Owner+" -p 127.0.0.1::5432 --env POSTGRES_HOST_AUTH_METHOD=trust --env POSTGRES_DB=postgres --http-proxy=false "+PostgresImage+" -c max_connections=400") {
		t.Errorf("podman run call differs: %q", f.calls)
	}
}

// ExposeStore creates a separate internal run network, attaches the store container to
// it, and returns a DSN a container on that network reaches the store by; it never
// returns the store's own network (ADR-064 decision 37). A failed attach removes the
// network it made.
func TestExposeStoreCreatesRunNetwork(t *testing.T) {
	f := &storeFake{}
	r := Runtime{Exec: f.exec}
	st, err := r.StartStore(t.Context(), StoreRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rn, err := r.ExposeStore(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rn.Name, "aiops-run-") || rn.Name == st.Network || rn.DSN != st.NetworkDSN {
		t.Errorf("run network = %+v; want aiops-run-* apart from the store network %q and DSN %q", rn, st.Network, st.NetworkDSN)
	}
	if !hasCall(f.calls, "docker network create --internal --label org.aiops.store=run --label org.aiops.store.owner="+st.Owner+" "+rn.Name) ||
		!hasCall(f.calls, "docker network connect "+rn.Name+" "+st.Container) {
		t.Errorf("run network not created and joined: %q", f.calls)
	}
	f = &storeFake{failConnect: true}
	r = Runtime{Exec: f.exec}
	st, err = r.StartStore(t.Context(), StoreRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ExposeStore(t.Context(), st); err == nil {
		t.Fatal("ExposeStore passed on a failed network connect")
	}
	removed := false
	for _, c := range f.calls {
		if c == "docker network rm "+strings.Repeat("c", 64) {
			removed = true
		}
	}
	if !removed {
		t.Errorf("a failed connect did not remove the run network: %q", f.calls)
	}
}

// Two stores of one owner join one run network. Where the second does not join, the
// first leaves it, since a network with a member is not removed.
func TestExposeStoreJoinsBothStores(t *testing.T) {
	start := func(f *storeFake) (Runtime, []Store) {
		r := Runtime{Exec: f.exec}
		db, err := r.StartStore(t.Context(), StoreRequest{})
		if err != nil {
			t.Fatal(err)
		}
		obj, err := r.StartStore(t.Context(), StoreRequest{Engine: launch.StoreObject, Owner: db.Owner, Network: db.Network})
		if err != nil {
			t.Fatal(err)
		}
		return r, []Store{db, obj}
	}
	f := &storeFake{}
	r, both := start(f)
	run, err := r.ExposeStore(t.Context(), both...)
	if err != nil || run.DSN != both[0].NetworkDSN || run.S3 != both[1].NetworkDSN || !strings.HasPrefix(run.Name, "aiops-run-") {
		t.Fatalf("run network = %+v, %v", run, err)
	}
	for _, s := range both {
		if !hasCall(f.calls, "docker network connect "+run.Name+" "+s.Container) {
			t.Errorf("%s did not join: %q", s.Container, f.calls)
		}
	}
	f = &storeFake{failSecond: true}
	r, both = start(f)
	if _, err := r.ExposeStore(t.Context(), both...); err == nil {
		t.Fatal("ExposeStore passed with one store on the network")
	}
	id := strings.Repeat("c", 64)
	leave, rm := slices.Index(f.calls, "docker network disconnect "+id+" "+both[0].Container), slices.Index(f.calls, "docker network rm "+id)
	if leave < 0 || rm < leave {
		t.Errorf("the run network stays: %q", f.calls)
	}
	both[1].Owner = NewStoreOwner()
	if _, err := r.ExposeStore(t.Context(), both...); err == nil {
		t.Error("stores of two owners share a run network, which neither owner's cleanup removes")
	}
}

func TestStartStoreRootfulPodmanRefused(t *testing.T) {
	f := &storeFake{podman: true, rootful: true}
	_, err := Runtime{Exec: f.exec}.StartStore(t.Context(), StoreRequest{})
	if !errors.Is(err, launch.ErrNoRuntime) {
		t.Errorf("err = %v, want ErrNoRuntime", err)
	}
}

func TestStartStoreReadyAfterRetry(t *testing.T) {
	f := &storeFake{readyAfter: 1}
	if _, err := (Runtime{Exec: f.exec}).StartStore(t.Context(), StoreRequest{}); err != nil {
		t.Fatal(err)
	}
	if f.readyCalls != 2 {
		t.Errorf("ready calls = %d, want 2", f.readyCalls)
	}
}

func TestStartStoreFailureCleansUp(t *testing.T) {
	f := &storeFake{failRun: true}
	_, err := Runtime{Exec: f.exec}.StartStore(t.Context(), StoreRequest{Name: "pg", Network: "mine"})
	if err == nil {
		t.Fatal("StartStore passed on a failed run")
	}
	if !hasCall(f.calls, "docker rm -f -v "+strings.Repeat("a", 64)) {
		t.Errorf("partial start not cleaned by ID: %q", f.calls)
	}
	if hasCall(f.calls, "docker network rm mine") {
		t.Error("a given network was removed")
	}
	f = &storeFake{readyAfter: 1000}
	_, err = Runtime{Exec: f.exec}.StartStore(t.Context(), StoreRequest{Bound: 20 * time.Millisecond})
	if err == nil {
		t.Fatal("StartStore passed without readiness")
	}
	// The created network is removed with the container.
	var sawRM, sawNet bool
	for _, c := range f.calls {
		if c == "docker rm -f -v "+strings.Repeat("a", 64) {
			sawRM = true
		}
		if c == "docker network rm "+strings.Repeat("b", 64) {
			sawNet = true
		}
	}
	if !sawRM || !sawNet {
		t.Errorf("cleanup of created container/network missing: %q", f.calls)
	}
}

// The end of the caller's context while the store starts leaves nothing behind.
func TestStartStoreCancelledCleansUp(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &storeFake{readyAfter: 1000}
	_, err := Runtime{Exec: func(ctx context.Context, c Cmd) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c.Args[0] == "exec" {
			cancel()
		}
		return f.exec(ctx, c)
	}}.StartStore(ctx, StoreRequest{})
	if err == nil || !hasCall(f.calls, "docker rm -f -v "+strings.Repeat("a", 64)) || !hasCall(f.calls, "docker network rm "+strings.Repeat("b", 64)) {
		t.Errorf("StartStore that was cancelled = %v, ran %q; want its container and network removed", err, f.calls)
	}
}

func TestStopStoreAndCleanStores(t *testing.T) {
	f := &storeFake{}
	r := Runtime{Exec: f.exec}
	if err := r.StopStore(t.Context(), Store{Container: "pg", Network: "n", NetworkCreated: true}); err == nil || len(f.calls) != 0 {
		t.Fatalf("names authorized cleanup: %v, %q", err, f.calls)
	}
	owner := NewStoreOwner()
	if err := r.StopStore(t.Context(), Store{Owner: owner}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"docker ps -aq --no-trunc --filter label=org.aiops.store.owner=" + owner, "docker rm -f -v " + strings.Repeat("a", 64),
		"docker network ls -q --no-trunc --filter label=org.aiops.store.owner=" + owner, "docker network rm " + strings.Repeat("b", 64)} {
		if !hasCall(f.calls, want) {
			t.Errorf("missing %q in %q", want, f.calls)
		}
	}
}

func TestStartStoreRefusesUnpinnedImage(t *testing.T) {
	f := &storeFake{}
	if _, err := (Runtime{Exec: f.exec}).StartStore(t.Context(), StoreRequest{Image: "postgres:16.15-trixie"}); err == nil {
		t.Fatal("a tag was accepted")
	}
}

func TestOfflineStoreRequiresThePinnedLinuxImage(t *testing.T) {
	t.Run("postgres-16", func(t *testing.T) { offlineStore(t, launch.StoreDatabase, "") })
	t.Run("postgres-18", func(t *testing.T) { offlineStore(t, launch.StoreDatabase, "18") })
	t.Run("object-store", func(t *testing.T) { offlineStore(t, launch.StoreObject, "") })
}

func offlineStore(t *testing.T, engine, major string) {
	manifest, config := StoreIDs(engine, major)
	other := "sha256:" + strings.Repeat("c", 64)
	if major == "18" {
		_, digest, _ := strings.Cut(Postgres18Image, "@")
		if manifest != digest || config != Postgres18ConfigID {
			t.Fatalf("PostgreSQL 18 image IDs = %q, %q", manifest, config)
		}
		other = PostgresConfigID
	}
	command := engineCommand(t, engine)
	for _, tc := range []struct {
		name, source, held, platform string
		want                         bool
	}{
		{"classic", config, config, "linux/amd64", true},
		{"containerd", manifest, manifest, "linux/amd64", true},
		{"classic to containerd", config, manifest, "linux/amd64", true},
		{"containerd to classic", manifest, config, "linux/amd64", true},
		{"wrong source", other, config, "linux/amd64", false},
		{"missing", config, "", "", false},
		{"wrong platform", manifest, manifest, "linux/arm64", false},
		{"wrong ID", manifest, manifest, "linux/amd64", false},
		{"inspect failed", config, manifest, "linux/amd64", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &storeFake{}
			var ran bool
			r := Runtime{Exec: func(ctx context.Context, cmd Cmd) ([]byte, error) {
				a := cmd.Args
				switch a[0] {
				case "pull", "push", "tag":
					t.Fatalf("not offline: %v", a)
				case "image":
					if a[1] != "inspect" {
						t.Fatalf("unexpected image action: %v", a)
					}
					if a[len(a)-1] != tc.held {
						if tc.name == "inspect failed" {
							return nil, errors.New("engine unavailable")
						}
						return nil, errors.New("No such image")
					}
					if tc.name == "wrong ID" {
						return []byte("sha256:" + strings.Repeat("a", 64) + " linux/amd64"), nil
					}
					return []byte(tc.held + " " + tc.platform), nil
				case "network":
					if !tc.want {
						t.Fatal("network created before verifying image")
					}
				case "run":
					ran = true
					if a[len(a)-1-command] != tc.held || !slices.Contains(a, "--pull=never") || slices.Contains(a, "-p") {
						t.Fatalf("run: %v", a)
					}
				}
				return f.exec(ctx, cmd)
			}}
			_, err := r.StartStore(t.Context(), StoreRequest{Engine: engine, PostgresMajor: major, NetworkOnly: true, Loaded: tc.source})
			if (err == nil) != tc.want || ran != tc.want {
				t.Fatalf("run=%t err=%v, want success=%t", ran, err, tc.want)
			}
		})
	}
}

// engineCommand is the number of the arguments after the image of engine.
func engineCommand(t *testing.T, engine string) int {
	e, err := engineOf(engine, "")
	if err != nil {
		t.Fatal(err)
	}
	return len(e.command)
}

func TestStoreCleanupNeverTargetsAnotherRun(t *testing.T) {
	f := &storeFake{failRun: true}
	r := Runtime{Exec: f.exec}
	if _, err := r.StartStore(t.Context(), StoreRequest{Name: "occupied", Network: "shared"}); err == nil {
		t.Fatal("expected a name collision")
	}
	if hasCall(f.calls, "docker rm -f occupied") || hasCall(f.calls, "docker network rm shared") {
		t.Errorf("failed start removed a pre-existing name: %q", f.calls)
	}
	f.calls = nil
	if err := r.CleanStores(t.Context(), NewStoreOwner()); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if (strings.HasPrefix(c, "docker ps ") || strings.HasPrefix(c, "docker network ls ")) && !strings.Contains(c, "--filter label=org.aiops.store.owner=") {
			t.Errorf("unscoped cleanup: %s", c)
		}
	}
}

func TestRelayFailureCleansOnlyTheOwnedResources(t *testing.T) {
	for _, tc := range []struct {
		name, ports string
		fallback    bool
	}{
		{"no binding", `{"5432/tcp":null}`, true},
		{"invalid inspect", `{`, false},
		{"no interface", `{"5432/tcp":[{"HostPort":"49155"}]}`, false},
		{"invalid port", `{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"65536"}]}`, false},
		{"extra interface", `{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49155"},{"HostIp":"::","HostPort":"49155"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &storeFake{}
			owner := NewStoreOwner()
			var relay, removedContainer, removedNetwork bool
			r := Runtime{Exec: func(ctx context.Context, c Cmd) ([]byte, error) {
				a := c.Args
				switch {
				case a[0] == "container":
					return []byte(tc.ports), nil
				case a[0] == "run" && slices.Contains(a, "--relay"):
					relay = true
					return nil, errors.New("relay startup failed")
				case a[0] == "ps" || a[0] == "network" && a[1] == "ls":
					if !slices.Contains(a, "label=org.aiops.store.owner="+owner) {
						t.Fatal("wrong cleanup scope")
					}
				case a[0] == "rm":
					removedContainer = true
				case a[0] == "network" && a[1] == "rm":
					removedNetwork = true
				}
				return f.exec(ctx, c)
			}}
			_, err := r.StartStore(t.Context(), StoreRequest{Owner: owner, RelayBinary: os.Executable})
			if err == nil || relay != tc.fallback || !removedContainer || !removedNetwork {
				t.Fatalf("start=%v relay=%v removed=%v/%v", err, relay, removedContainer, removedNetwork)
			}
		})
	}
}

// A runtime that was given the image by a load has it by its ID, the digest of its content,
// and under no reference: a start takes that one and asks no registry, so a machine with no
// route out has test stores of its own (ADR-064 decision 36). An image of another platform is
// not taken.
func TestStartStoreTakesALoadedImage(t *testing.T) {
	for _, podman := range []bool{false, true} {
		for _, engine := range []string{launch.StoreDatabase, launch.StoreObject} {
			for _, platform := range []string{"linux/amd64", "linux/arm64"} {
				f := &storeFake{podman: podman}
				_, config := StoreIDs(engine, "")
				r := Runtime{Exec: func(ctx context.Context, cmd Cmd) ([]byte, error) {
					if a := cmd.Args; a[0] == "image" && a[1] == "inspect" {
						if a[len(a)-1] != config {
							return nil, errors.New("No such image")
						}
						// Podman reports an ID with no algorithm.
						return []byte(strings.TrimPrefix(config, map[bool]string{true: "sha256:"}[podman]) + " " + platform), nil
					}
					return f.exec(ctx, cmd)
				}}
				_, err := r.StartStore(t.Context(), StoreRequest{Engine: engine, NetworkOnly: true})
				taken := slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, " run -d ") && strings.Contains(c, " "+config) })
				if want := platform == "linux/amd64"; err != nil || taken != want || f.pulled == want {
					t.Errorf("Podman %t, %s, %s: %v, the loaded image taken %t, a pull %t", podman, engine, platform, err, taken, f.pulled)
				}
			}
		}
	}
}
