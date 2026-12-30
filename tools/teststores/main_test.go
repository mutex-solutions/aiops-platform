// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// The stores harness exports the host loopback DSN and a separate internal run network
// with the store attached, never the store's own aiops-store-* network, and -clean
// removes the labelled containers and networks (ADR-064 decisions 36, 37 and 55).
func TestRunExportsRunNetworkAndCleans(t *testing.T) {
	state := filepath.Join(t.TempDir(), "stores.owner")
	var calls []string
	r := engine(&calls, "")
	var out, errOut bytes.Buffer
	if err := run(context.Background(), r, func(string) string { return "" }, state, false, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "AIOPS_TEST_DSN=postgres://postgres@127.0.0.1:49153/postgres?sslmode=disable\n") ||
		!strings.Contains(got, "AIOPS_TEST_NETWORK=aiops-run-") ||
		!strings.Contains(got, "AIOPS_TEST_NETWORK_DSN=postgres://postgres@aiops-store-postgres-") ||
		strings.Contains(got, "AIOPS_TEST_NETWORK=aiops-store-") {
		t.Errorf("stores env = %q", got)
	}
	for _, line := range []string{`AIOPS_TEST_S3=http://aiops[0-9a-f]{16}:[0-9a-f]{32}@127\.0\.0\.1:49154/aiops-test`,
		`AIOPS_TEST_NETWORK_S3=http://aiops[0-9a-f]{16}:[0-9a-f]{32}@aiops-store-object-store-[0-9a-f]{16}:8333/aiops-test`} {
		if !regexp.MustCompile("(?m)^" + line + "$").MatchString(got) {
			t.Errorf("stores env has no line %s: %q", line, got)
		}
	}
	for _, name := range []string{"postgres", "object-store"} {
		if !regexp.MustCompile("(?m)^docker network connect aiops-run-[0-9a-f]{16} aiops-store-" + name + "-[0-9a-f]{16}$").MatchString(strings.Join(calls, "\n")) {
			t.Errorf("the store %s was not attached to the run network: %q", name, calls)
		}
	}
	out.Reset()
	b, err := os.ReadFile(state)
	if err != nil || len(strings.TrimSpace(string(b))) != 32 {
		t.Fatalf("missing owner file: %v", err)
	}
	owner := strings.TrimSpace(string(b))
	if err := run(context.Background(), r, func(string) string { return "" }, state, false, &out, &errOut); err == nil {
		t.Fatal("second start overwrote the recovery handle")
	}
	if err := run(context.Background(), r, func(string) string { return "" }, state, true, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("cleanup left its handle")
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "docker ps -aq --no-trunc --filter label=org.aiops.store.owner="+owner) ||
		!strings.Contains(joined, "docker network ls -q --no-trunc --filter label=org.aiops.store.owner="+owner) ||
		!strings.Contains(joined, "docker network rm "+strings.Repeat("d", 64)) || strings.Count(joined, "--label org.aiops.store.owner="+owner) != 4 {
		t.Errorf("clean did not remove labelled containers and networks: %q", calls)
	}
}

// engine is a runtime that holds the pinned images and starts and removes what it is asked to,
// but for the container whose name holds fail. It appends each command line to calls.
func engine(calls *[]string, fail string) container.Runtime {
	return container.Runtime{Exec: func(_ context.Context, c container.Cmd) ([]byte, error) {
		line := c.Name + " " + strings.Join(c.Args, " ")
		*calls = append(*calls, line)
		switch {
		case c.Args[0] == "version":
			return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Docker Engine"}]}`), nil
		case c.Args[0] == "info":
			return []byte(`["name=rootless"]`), nil
		case c.Args[0] == "image":
			return []byte(`["` + container.PostgresImage + `","` + container.Postgres18Image + `","` + container.ObjectStoreImage + `"] linux/amd64`), nil
		case c.Args[0] == "run":
			if fail != "" && strings.Contains(line, "--name aiops-store-"+fail) {
				return nil, fmt.Errorf("no space left")
			}
			return []byte("cid\n"), nil
		case c.Args[0] == "exec":
			return nil, nil
		case c.Args[0] == "container":
			if strings.Contains(line, "object-store") {
				return []byte(`{"8333/tcp":[{"HostIp":"127.0.0.1","HostPort":"49154"}]}`), nil
			}
			return []byte(`{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}]}`), nil
		case c.Args[0] == "ps" || c.Args[0] == "network" && c.Args[1] == "ls":
			return []byte(strings.Repeat("d", 64) + "\n"), nil
		case c.Args[0] == "rm" || c.Args[0] == "network":
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected command %s", line)
	}}
}

func environ(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

// A store whose variable is set is the operator's: it is reported as given, and only the
// other one starts. The two are on no common network, so none is reported but the one
// that the operator gives (ADR-064 decision 55).
func TestRunStartsOnlyTheMissingStore(t *testing.T) {
	for _, c := range []struct{ given, value, started, other string }{
		{"AIOPS_TEST_DSN", "postgres://example.test/disposable", "object-store", "postgres"},
		{"AIOPS_TEST_S3", "http://id:secret@s3.example.test:9000/disposable", "postgres", "object-store"},
	} {
		state := filepath.Join(t.TempDir(), "stores.owner")
		var calls []string
		var out, errOut bytes.Buffer
		if err := run(t.Context(), engine(&calls, ""), environ(map[string]string{c.given: c.value}), state, false, &out, &errOut); err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(calls, "\n")
		if !strings.Contains(joined, "--name aiops-store-"+c.started+"-") || strings.Contains(joined, "--name aiops-store-"+c.other+"-") {
			t.Errorf("with %s: ran %q", c.given, calls)
		}
		got := map[string]string{}
		for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			k, v, _ := strings.Cut(l, "=")
			got[k] = v
		}
		if got[c.given] != c.value || got["AIOPS_TEST_DSN"] == "" || got["AIOPS_TEST_S3"] == "" || got["AIOPS_TEST_STORE_OWNER"] == "" || len(got) != 3 {
			t.Errorf("with %s: stores env = %q", c.given, &out)
		}
		// The store that this run started goes, also from a shell that has the operator's
		// store alone.
		calls = nil
		if err := run(t.Context(), engine(&calls, ""), environ(map[string]string{c.given: c.value}), state, true, &out, &errOut); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(state); !os.IsNotExist(err) || !slices.ContainsFunc(calls, func(l string) bool { return strings.HasPrefix(l, "docker rm -f -v ") }) {
			t.Errorf("with %s: clean ran %q and left its handle: %v", c.given, calls, err)
		}
	}
}

// The database is in memory where the variable says so, and on the disk where it says nothing.
func TestRunKeepsTheDatabaseWhereItIsAsked(t *testing.T) {
	for value, want := range map[string]int{"": 0, "memory": 1, "disk": 0} {
		var calls []string
		var out, errOut bytes.Buffer
		err := run(t.Context(), engine(&calls, ""), environ(map[string]string{databaseVar: value}), filepath.Join(t.TempDir(), "stores.owner"), false, &out, &errOut)
		if refused := value == "disk"; (err != nil) != refused || refused && len(calls) > 0 {
			t.Errorf("%s=%q: %v, and it ran %q", databaseVar, value, err, calls)
		}
		if got := strings.Count(strings.Join(calls, "\n"), "type=tmpfs"); got != want {
			t.Errorf("%s=%q: %d stores in memory, want %d: %q", databaseVar, value, got, want, calls)
		}
	}
}

func TestRunSelectsThePostgresImageAndVolume(t *testing.T) {
	for _, c := range []struct{ major, image, volume string }{
		{"", container.PostgresImage, "/var/lib/postgresql/data"},
		{"16", container.PostgresImage, "/var/lib/postgresql/data"},
		{"18", container.Postgres18Image, "/var/lib/postgresql"},
	} {
		var calls []string
		var out, errOut bytes.Buffer
		getenv := environ(map[string]string{postgresVar: c.major, databaseVar: "memory"})
		if err := run(t.Context(), engine(&calls, ""), getenv, filepath.Join(t.TempDir(), "stores.owner"), false, &out, &errOut); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(calls, func(l string) bool {
			return strings.HasPrefix(l, "docker run --mount type=tmpfs,destination="+c.volume+",") && strings.Contains(l, " "+c.image+" ")
		}) || !slices.ContainsFunc(calls, func(l string) bool {
			return strings.HasPrefix(l, "docker run -d --name aiops-store-object-store-") && strings.Contains(l, " "+container.ObjectStoreImage+" ")
		}) {
			t.Errorf("PostgreSQL %q did not run with its image and volume beside the unchanged object store", c.major)
		}
	}
}

func TestRunRefusesAnUnknownPostgresMajor(t *testing.T) {
	var calls []string
	var out, errOut bytes.Buffer
	state := filepath.Join(t.TempDir(), "stores.owner")
	err := run(t.Context(), engine(&calls, ""), environ(map[string]string{postgresVar: "17"}), state, false, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), postgresVar+" must be 16 or 18") || len(calls) != 0 {
		t.Fatalf("unknown PostgreSQL major: %v, ran %q", err, calls)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("an invalid major left a recovery file: %v", err)
	}
}

// One clean removes what both stores made: they start with one owner on one network. A
// second store that does not start takes the first with it.
func TestCleanRemovesBothStores(t *testing.T) {
	state := filepath.Join(t.TempDir(), "stores.owner")
	var calls []string
	var out, errOut bytes.Buffer
	if err := run(t.Context(), engine(&calls, ""), environ(nil), state, false, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	owner := strings.TrimSpace(string(b))
	joined := strings.Join(calls, "\n")
	for _, name := range []string{"postgres", "object-store"} {
		if want := "run -d --name aiops-store-" + name + "-" + owner[:16] + " --pull=never --network aiops-store-" + owner[:16] +
			" --label org.aiops.store=" + name + " --label org.aiops.store.owner=" + owner; !strings.Contains(joined, want) {
			t.Errorf("no %q in %q", want, calls)
		}
	}
	calls = nil
	if err := run(t.Context(), engine(&calls, ""), environ(nil), state, true, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	want := []string{"docker version --format {{json .Server}}",
		"docker ps -aq --no-trunc --filter label=org.aiops.store.owner=" + owner, "docker rm -f -v " + strings.Repeat("d", 64),
		"docker network ls -q --no-trunc --filter label=org.aiops.store.owner=" + owner, "docker network rm " + strings.Repeat("d", 64)}
	if !slices.Equal(calls, want) {
		t.Errorf("clean ran %q, want %q", calls, want)
	}
	calls = nil
	if err := run(t.Context(), engine(&calls, "object-store"), environ(nil), state, false, &out, &errOut); err == nil {
		t.Fatal("a run with one store passed")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) || !slices.ContainsFunc(calls, func(l string) bool { return strings.HasPrefix(l, "docker rm -f -v ") }) {
		t.Errorf("the failed start left the database or its handle: %v, %q", err, calls)
	}
}

func TestExternalStoreCleanupNeedsNoRuntime(t *testing.T) {
	state := filepath.Join(t.TempDir(), "stores.owner")
	r := container.Runtime{Exec: func(_ context.Context, c container.Cmd) ([]byte, error) {
		t.Errorf("unexpected runtime command with external stores: %v", c.Args)
		return nil, fmt.Errorf("no runtime")
	}}
	get := environ(map[string]string{"AIOPS_TEST_DSN": "postgres://example.test/disposable", "AIOPS_TEST_S3": "http://id:secret@s3.example.test/disposable"})
	var out, errOut bytes.Buffer
	for _, clean := range []bool{false, true} {
		if err := run(t.Context(), r, get, state, clean, &out, &errOut); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(state, []byte(container.NewStoreOwner()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), r, get, state, true, &out, &errOut); err == nil {
		t.Fatal("external stores took over a different run")
	}
}

func TestInterruptedCleanupKeepsItsOwnerUntilSuccess(t *testing.T) {
	state := filepath.Join(t.TempDir(), "stores.owner")
	owner := container.NewStoreOwner()
	if err := os.WriteFile(state, []byte(owner+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	get := func(key string) string {
		if key == "AIOPS_TEST_STORE_OWNER" {
			return owner
		}
		if key == "AIOPS_TEST_DSN" {
			return "postgres://example.test/owned"
		}
		return ""
	}
	failed := true
	r := container.Runtime{Exec: func(_ context.Context, cmd container.Cmd) ([]byte, error) {
		if cmd.Args[0] == "version" {
			return []byte(`{"Os":"linux","Arch":"amd64"}`), nil
		}
		if cmd.Args[len(cmd.Args)-1] != "label=org.aiops.store.owner="+owner {
			t.Fatalf("unscoped command: %v", cmd.Args)
		}
		if failed {
			return nil, fmt.Errorf("daemon unavailable")
		}
		return nil, nil
	}}
	var out, errOut bytes.Buffer
	if err := run(t.Context(), r, get, state, true, &out, &errOut); err == nil {
		t.Fatal("cleanup failure lost")
	}
	if data, err := os.ReadFile(state); err != nil || strings.TrimSpace(string(data)) != owner {
		t.Fatalf("owner not retained: %v", err)
	}
	failed = false
	for range 2 {
		if err := run(t.Context(), r, get, state, true, &out, &errOut); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMissingStoreFailsWithoutARecoveryFile(t *testing.T) {
	state := filepath.Join(t.TempDir(), "stores.owner")
	r := container.Runtime{Exec: func(context.Context, container.Cmd) ([]byte, error) { return nil, fmt.Errorf("unavailable") }}
	var out, errOut bytes.Buffer
	if err := run(t.Context(), r, func(string) string { return "" }, state, false, &out, &errOut); err == nil || !strings.Contains(errOut.String(), "AIOPS_TEST_DSN") {
		t.Fatalf("missing store: %v, %s", err, &errOut)
	}
	errOut.Reset()
	if err := run(t.Context(), r, environ(map[string]string{"AIOPS_TEST_DSN": "postgres://example.test/disposable"}), state, false, &out, &errOut); err == nil || !strings.Contains(errOut.String(), "AIOPS_TEST_S3") {
		t.Fatalf("missing object store: %v, %s", err, &errOut)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("left a recovery file for a start that created nothing")
	}
}

// Where no container runtime is present PostgreSQL needs no store: the steps run with no
// DSN on the embedded engine of sqlfake (ADR-064 decision 55). The program says so in one
// line, reports what it was given, here the object store alone, and leaves nothing to
// clean. A runtime that is present and does not start the store is a failure, and so is
// the object store, which has no embedded engine.
func TestTestStoresWithNoRuntime(t *testing.T) {
	none := container.Runtime{Exec: func(context.Context, container.Cmd) ([]byte, error) { return nil, fmt.Errorf("docker: not found") }}
	const s3 = "http://id:secret@s3.example.test/disposable"
	state := filepath.Join(t.TempDir(), "stores.owner")
	var out, errOut bytes.Buffer
	for _, clean := range []bool{false, true} {
		if err := run(t.Context(), none, environ(map[string]string{"AIOPS_TEST_S3": s3}), state, clean, &out, &errOut); err != nil {
			t.Fatalf("clean %t: %v", clean, err)
		}
	}
	if out.String() != "AIOPS_TEST_S3="+s3+"\n" {
		t.Errorf("stores env = %q", &out)
	}
	if got := errOut.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "PostgreSQL") || !strings.Contains(got, "embedded engine") {
		t.Errorf("it said %q, want one line on PostgreSQL", got)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("a run that started nothing left a recovery file: %v", err)
	}
	out.Reset()
	errOut.Reset()
	err := run(t.Context(), none, environ(nil), state, false, &out, &errOut)
	if err == nil || !strings.Contains(errOut.String(), "set AIOPS_TEST_S3") || strings.Contains(errOut.String(), "set AIOPS_TEST_DSN") || out.Len() != 0 {
		t.Errorf("with no store at all: %v, %q, %q; want the object store alone named", err, &out, &errOut)
	}
	var calls []string
	if err := run(t.Context(), engine(&calls, "postgres"), environ(map[string]string{"AIOPS_TEST_S3": s3}), state, false, &out, &errOut); err == nil {
		t.Error("a runtime that does not start PostgreSQL passed")
	}
}

// Docker 29 leaves the port unbound on an internal-only network. Only the
// forwarding process may join the publishing bridge, never a store.
func TestDockerInternalPortFallback(t *testing.T) {
	for _, c := range []struct{ label, image, port, given, probe string }{
		{"postgres", container.PostgresImage, "5432", "AIOPS_TEST_S3", "pg_isready -h RELAY -U postgres -d postgres"},
		{"object-store", container.ObjectStoreImage, "8333", "AIOPS_TEST_DSN", "curl -s -m 5 -o /dev/null http://RELAY:8333/"},
	} {
		t.Run(c.label, func(t *testing.T) { internalPortFallback(t, c.label, c.image, c.port, c.given, c.probe) })
	}
}

func internalPortFallback(t *testing.T, label, image, port, given, probe string) {
	state := filepath.Join(t.TempDir(), "stores.owner")
	var store, network, relay, bridge string
	var commands []string
	r := container.Runtime{Exec: func(_ context.Context, c container.Cmd) ([]byte, error) {
		a := c.Args
		commands = append(commands, strings.Join(a, " "))
		last := a[len(a)-1]
		switch a[0] {
		case "version":
			return []byte(`{"Os":"linux","Arch":"amd64"}`), nil
		case "image":
			return []byte(`["` + image + `"] linux/amd64`), nil
		case "network":
			if a[1] == "create" {
				if slices.Contains(a, "--internal") {
					if network == "" {
						network = last
					}
				} else {
					bridge = last
				}
			} else if a[1] == "connect" && last == store && a[2] == bridge {
				t.Fatal("the store joined a routed bridge")
			}
		case "run":
			name := a[slices.Index(a, "--name")+1]
			if store == "" {
				store = name
				if a[slices.Index(a, "--network")+1] != network || strings.Count(strings.Join(a, " "), "--network ") != 1 {
					t.Fatal("store did not start on the internal network alone")
				}
			} else {
				relay = name
				if i := slices.Index(a, "--mount"); i < 0 || !strings.HasPrefix(a[i+1], "type=bind,readonly,src=") || !strings.HasSuffix(a[i+1], ",dst=/aiops-store-relay") {
					t.Fatal("relay needs a read-only binary mount")
				}
				if !strings.Contains(strings.Join(a, " "), "--network "+bridge+" --network "+network+" ") {
					t.Fatal("relay must join the publishing and store networks")
				}
				for _, want := range []string{"--read-only", "--cap-drop", "ALL", "no-new-privileges", "--user", "65532:65532", "--entrypoint", "--mount", bridge, network, image, "127.0.0.1::" + port, "--relay", store} {
					if !slices.Contains(a, want) {
						t.Errorf("relay missing %s", want)
					}
				}
			}
		case "container":
			if last == store {
				return []byte(`{"` + port + `/tcp":null}`), nil
			}
			if last == relay {
				return []byte(`{"` + port + `/tcp":[{"HostIp":"127.0.0.1","HostPort":"49155"}]}`), nil
			}
		case "exec", "ps", "rm":
		default:
			return nil, fmt.Errorf("unexpected command %v", a)
		}
		return nil, nil
	}}
	var out, errOut bytes.Buffer
	if err := run(t.Context(), r, environ(map[string]string{given: "scheme://given.example.test/store"}), state, false, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(store, "aiops-store-"+label+"-") || !strings.HasPrefix(bridge, "aiops-publish-"+label+"-") || !strings.HasPrefix(relay, "aiops-relay-"+label+"-") ||
		network == "" || !strings.Contains(out.String(), "@"+net.JoinHostPort("127.0.0.1", "49155")+"/") {
		t.Fatalf("wrong relay endpoints: %s", &out)
	}
	if !strings.Contains(strings.Join(commands, "\n"), "exec "+relay+" "+strings.ReplaceAll(probe, "RELAY", relay)) {
		t.Fatal("relay did not probe the forwarded connection")
	}
	owner, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.Join(commands, "\n"), "--label org.aiops.store.owner="+strings.TrimSpace(string(owner))) != 4 {
		t.Fatalf("not all four resources belong to this run: %q", commands)
	}
}
