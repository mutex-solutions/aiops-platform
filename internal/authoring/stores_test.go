// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// storeEngine is a runtime that holds the images of both stores, or none that answers
// where down. It refuses to run a container whose name holds fail.
type storeEngine struct {
	down  bool
	fail  string
	calls []string
}

func (e *storeEngine) exec(_ context.Context, c container.Cmd) ([]byte, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	e.calls = append(e.calls, line)
	switch {
	case e.down:
		return nil, errors.New("exec: docker: not found")
	case c.Args[0] == "version":
		return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Docker Engine"}]}`), nil
	case c.Args[0] == "image":
		return []byte(`["` + container.PostgresImage + `","` + container.ObjectStoreImage + `"] linux/amd64`), nil
	case c.Args[0] == "run" && e.fail != "" && strings.Contains(line, "--name aiops-store-"+e.fail):
		return nil, errors.New("no space left")
	case c.Args[0] == "container" && strings.Contains(line, "object-store"):
		return []byte(`{"8333/tcp":[{"HostIp":"127.0.0.1","HostPort":"49154"}]}`), nil
	case c.Args[0] == "container":
		return []byte(`{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}]}`), nil
	case c.Args[0] == "ps" || c.Args[0] == "network" && c.Args[1] == "ls":
		return []byte(strings.Repeat("d", 64) + "\n"), nil
	}
	return nil, nil
}

// ran counts the calls that start with prefix.
func (e *storeEngine) ran(prefix string) int {
	n := 0
	for _, c := range e.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// noStores unsets every variable that gives a test store.
func noStores(t testing.TB) {
	for _, k := range []string{"AIOPS_TEST_DSN", "AIOPS_TEST_S3", "AIOPS_TEST_NETWORK", "AIOPS_TEST_NETWORK_DSN", "AIOPS_TEST_NETWORK_S3"} {
		t.Setenv(k, "")
	}
}

const statefulManifest = "manifestVersion: \"1.0\"\nid: acme/notes\nversion: 0.1.0\ndurable: [{kind: schema, version: 1}]\n"

// notes writes a plugin whose own test asks for the stores that needs names, and fails
// without them.
func notes(t testing.TB, manifest string, vars ...string) string {
	t.Helper()
	dir := t.TempDir()
	src := "package notes\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestStores(t *testing.T) {\n"
	for _, v := range vars {
		src += "\tt.Log(\"" + v + "=\" + os.Getenv(\"" + v + "\"))\n\tif os.Getenv(\"" + v + "\") == \"\" {\n\t\tt.Error(\"no " + v + "\")\n\t}\n"
	}
	src += "\t_ = os.Args\n}\n"
	for name, body := range map[string]string{"go.mod": "module example.test/notes\n\ngo 1.22\n", "notes.go": "package notes\n", "notes_test.go": src, "plugin.yaml": manifest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// plugin check starts the stores that the suites of the plugin need and that the
// environment does not give, hands their URLs to the suites and removes them; for a
// plugin that needs none, and for one whose stores are given, it reaches no container
// runtime (ADR-064 decision 37).
func TestPluginCheckRunsOnThrowawayStores(t *testing.T) {
	const stateless = "manifestVersion: \"1.0\"\nid: acme/notes\nversion: 0.1.0\nprovides: [{key: blob, major: 0}]\n"
	for _, c := range []struct {
		name, manifest string
		vars           []string
		given          map[string]string
		started        []string
	}{
		{"both", statefulManifest, []string{"AIOPS_TEST_DSN", "AIOPS_TEST_S3"}, nil, []string{"postgres", "object-store"}},
		{"database", statefulManifest, []string{"AIOPS_TEST_DSN"}, nil, []string{"postgres"}},
		{"objects", stateless, []string{"AIOPS_TEST_S3"}, nil, []string{"object-store"}},
		{"one given", statefulManifest, []string{"AIOPS_TEST_DSN", "AIOPS_TEST_S3"}, map[string]string{"AIOPS_TEST_DSN": "postgres://given.example.test/x"}, []string{"object-store"}},
		{"both given", statefulManifest, []string{"AIOPS_TEST_DSN", "AIOPS_TEST_S3"}, map[string]string{"AIOPS_TEST_DSN": "postgres://given.example.test/x", "AIOPS_TEST_S3": "http://given.example.test/x"}, nil},
		{"a provider of blob on a directory", stateless, nil, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			noStores(t)
			for k, v := range c.given {
				t.Setenv(k, v)
			}
			e := &storeEngine{}
			var progress bytes.Buffer
			rep, err := Tools{Runtime: container.Runtime{Exec: e.exec}, Progress: &progress}.Suite(t.Context(), launch.SuiteRequest{Dir: notes(t, c.manifest, c.vars...)})
			if err != nil || len(rep.Definitions) != 1 || len(rep.Definitions[0].OwnFailed) != 0 {
				t.Fatalf("step 4 = %+v, %v", rep, err)
			}
			if e.ran("docker run ") != len(c.started) || len(c.started) == 0 && len(e.calls) != 0 {
				t.Errorf("ran %q; want the stores %q", e.calls, c.started)
			}
			for _, s := range c.started {
				if e.ran("docker run -d --name aiops-store-"+s+"-") != 1 {
					t.Errorf("no store %s in %q", s, e.calls)
				}
			}
			if last := len(e.calls) - 1; len(c.started) > 0 && (e.ran("docker rm -f -v ") != 1 || !strings.HasPrefix(e.calls[last], "docker network rm ")) {
				t.Errorf("the stores stay: %q", e.calls)
			}
			if regexp.MustCompile(`aiops[0-9a-f]{16}:`).MatchString(progress.String()) {
				t.Errorf("the progress shows a key: %s", &progress)
			}
		})
	}
}

// With no store given and no container runtime, the run fails and names the variable of
// each store that it lacks: the object store, and on the image path the database too, for
// which a run on the host has the embedded engine. That is no missing runtime, which a step
// may report as not run (ADR-064 decision 55). A second store that does not start takes the first with it.
func TestStoresThatCannotStartFailTheRun(t *testing.T) {
	noStores(t)
	t.Setenv("HOME", t.TempDir())
	dir := notes(t, statefulManifest, "AIOPS_TEST_DSN", "AIOPS_TEST_S3")
	against := "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32)
	for name, run := range map[string]func(Tools) error{
		"plugin check": func(tl Tools) error {
			_, err := tl.Suite(t.Context(), launch.SuiteRequest{Dir: dir})
			return err
		},
		"plugin smoke, local": func(tl Tools) error {
			_, err := tl.Build(t.Context(), launch.BuildRequest{Plugin: dir, Against: against, ModCache: dir, Builder: "local"})
			return err
		},
		"plugin smoke, image": func(tl Tools) error {
			_, err := tl.Build(t.Context(), launch.BuildRequest{Plugin: dir, Against: against, ModCache: dir, Builder: "image"})
			return err
		},
		"dist build --allow-bump": func(tl Tools) error {
			_, err := tl.Build(t.Context(), launch.BuildRequest{DistYAML: filepath.Join(dir, "dist.yaml"), ModCache: dir, Builder: "local", AllowBump: []string{"example.test/x"}})
			return err
		},
	} {
		e := &storeEngine{down: true}
		err := run(Tools{Runtime: container.Runtime{Exec: e.exec}})
		if err == nil || errors.Is(err, launch.ErrNoRuntime) || strings.Contains(err.Error(), "AIOPS_TEST_DSN") != (name == "plugin smoke, image") ||
			!strings.Contains(err.Error(), "AIOPS_TEST_S3") || !strings.Contains(err.Error(), "docker: not found") {
			t.Errorf("%s with no runtime: %v; want the variable of each missing store and the cause", name, err)
		}
		e = &storeEngine{fail: "object-store"}
		if err := run(Tools{Runtime: container.Runtime{Exec: e.exec}}); err == nil || !strings.Contains(err.Error(), "no space left") || e.ran("docker rm -f -v ") == 0 {
			t.Errorf("%s with one store that does not start: %v, ran %q", name, err, e.calls)
		}
	}
}

// With no container runtime a run on the host hands on no DSN, and the suites and the boot
// take the embedded engine of sqlfake (ADR-064 decisions 37 and 55). The object store has
// none, so the error names its variable alone. A runtime that is present and does not start
// the database fails the run.
func TestLocalPathWithNoRuntimeTakesTheEngine(t *testing.T) {
	noStores(t)
	none := Tools{Runtime: container.Runtime{Exec: (&storeEngine{down: true}).exec}}
	needs := builder.Needs{DSN: "a suite", S3: "a suite"}
	in, stop, err := none.testStores(t.Context(), needs, stores{s3: "http://given.example.test/x"}, false)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if in != (stores{s3: "http://given.example.test/x"}) {
		t.Errorf("the stores of the run = %+v, want no DSN", in)
	}
	if _, _, err = none.testStores(t.Context(), needs, stores{}, false); err == nil || !strings.Contains(err.Error(), "AIOPS_TEST_S3") || strings.Contains(err.Error(), "AIOPS_TEST_DSN") {
		t.Errorf("with no store at all: %v; want the object store alone named", err)
	}
	broken := Tools{Runtime: container.Runtime{Exec: (&storeEngine{fail: "postgres"}).exec}}
	if _, _, err = broken.testStores(t.Context(), needs, stores{}, false); err == nil || !strings.Contains(err.Error(), "AIOPS_TEST_DSN") || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("a runtime that does not start the database: %v", err)
	}
}

// The image path has no way to the embedded engine: its container reaches nothing to fetch
// it from, and holds no file that it could run on. So smoke, verify and a build whose suites
// need PostgreSQL are refused with no DSN, naming the input (ADR-064 decision 37).
func TestImagePathStillRefuses(t *testing.T) {
	noStores(t)
	dir := notes(t, statefulManifest, "AIOPS_TEST_DSN")
	against := "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32)
	for name, q := range map[string]launch.BuildRequest{
		"plugin smoke":            {Plugin: dir, Against: against},
		"plugin verify":           {Module: "example.test/echo", Version: "v0.1.0", Sum: "h1:" + strings.Repeat("A", 43) + "=", Against: against},
		"dist build --allow-bump": {DistYAML: filepath.Join(dir, "dist.yaml"), AllowBump: []string{"example.test/x"}},
	} {
		q.ModCache, q.Builder = dir, "image"
		e := &storeEngine{down: true}
		if _, err := (Tools{Runtime: container.Runtime{Exec: e.exec}}).Build(t.Context(), q); err == nil || !strings.Contains(err.Error(), "AIOPS_TEST_DSN") {
			t.Errorf("%s with no DSN and no runtime: %v; want AIOPS_TEST_DSN named", name, err)
		}
		// What reaches the runner of the image is held to the same rule.
		if q.Module == "" {
			_, err := builder.RunImage(t.Context(), builder.ImageRequest{Smoke: q.Plugin, Against: q.Against, DistYAML: q.DistYAML, AllowBump: q.AllowBump, ModCache: dir, S3: "http://given.example.test/x", Network: "given"})
			if err == nil || q.Plugin != "" && !strings.Contains(err.Error(), "--dsn (or AIOPS_TEST_DSN)") {
				t.Errorf("the image of %s with no DSN: %v", name, err)
			}
		}
	}
}

// The image path of plugin smoke runs on both stores: on those of the operator with the
// network that holds them, or on throwaway ones on a network of the run, which holds
// nothing else, is not the network that the stores started on, and goes with the run. A
// store that the operator gives alone is refused, naming what is missing, and starts none
// on the operator's network (ADR-064 decision 37).
func TestImagePathTakesOrStartsBothStores(t *testing.T) {
	noStores(t)
	reg := ocitest.New(t, ocitest.Options{})
	layer := reg.Blob("aiops/release", "application/vnd.aiops.distribution.manifest.v1+yaml", []byte("manifest\n"))
	m, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ocitest.ManifestType, "artifactType": "application/vnd.aiops.distribution.v1",
		"config": reg.Blob("aiops/release", ocitest.EmptyType, []byte("{}")), "layers": []any{layer}, "annotations": map[string]string{builder.BuilderAnnotation: "sha256:" + strings.Repeat("b", 64)}})
	release := reg.Host + "/aiops/release@" + reg.Manifest("aiops/release", "latest", ocitest.ManifestType, m).Digest
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf '%s\\n%s %s' \"$*\" \"$AIOPS_TEST_DSN\" \"$AIOPS_TEST_S3\" >> \"$DOCKER_LOG\"\necho 'row clock: ACTIVE'\nexit $DOCKER_EXIT\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_LOG", log)
	t.Setenv("DOCKER_EXIT", "0")
	smoke := func(e *storeEngine, q launch.BuildRequest) (string, error) {
		_ = os.Remove(log)
		q.Plugin, q.Against, q.ModCache, q.Builder = t.TempDir(), release, t.TempDir(), "image"
		b, err := Tools{Runtime: container.Runtime{Exec: e.exec}}.Build(t.Context(), q)
		if err == nil && (len(b.Rows) != 1 || b.Rows[0].ID != "clock") {
			t.Errorf("rows = %+v", b.Rows)
		}
		raw, _ := os.ReadFile(log)
		return string(raw), err
	}
	e := &storeEngine{}
	ran, err := smoke(e, launch.BuildRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// The arguments name the variables, and the environment of the client holds the stores.
	args := regexp.MustCompile(`^run --rm --network (aiops-run-[0-9a-f]{16}) [^@]* -e AIOPS_TEST_DSN -e AIOPS_TEST_S3 [^\n]* --network (aiops-run-[0-9a-f]{16})\n` +
		`postgres://postgres@aiops-store-postgres-[0-9a-f]{16}:5432/\S+ http://aiops[0-9a-f]{16}:[0-9a-f]{32}@aiops-store-object-store-[0-9a-f]{16}:8333/aiops-test$`).FindStringSubmatch(ran)
	if args == nil || args[1] != args[2] {
		t.Fatalf("the builder ran as %s", ran)
	}
	if e.ran("docker network connect "+args[1]+" aiops-store-") != 2 || slices.ContainsFunc(e.calls, func(c string) bool { return strings.Contains(c, " -p ") }) {
		t.Errorf("the stores are not on the network of the run alone: %q", e.calls)
	}
	if e.ran("docker rm -f -v ") != 1 || !strings.HasPrefix(e.calls[len(e.calls)-1], "docker network rm ") {
		t.Errorf("the stores stay: %q", e.calls)
	}
	t.Setenv("DOCKER_EXIT", "1")
	e = &storeEngine{}
	if _, err := smoke(e, launch.BuildRequest{}); err == nil || e.ran("docker rm -f -v ") != 1 {
		t.Errorf("a build that fails: %v, ran %q; want its stores removed", err, e.calls)
	}
	t.Setenv("DOCKER_EXIT", "0")
	const dsn, s3 = "postgres://db.example.test/x", "http://id:secret@s3.example.test/x"
	e = &storeEngine{}
	if ran, err := smoke(e, launch.BuildRequest{DSN: dsn, S3: s3, Network: "stores"}); err != nil || len(e.calls) != 0 || !strings.Contains(ran, "--network stores ") ||
		!strings.Contains(ran, " -e AIOPS_TEST_DSN -e AIOPS_TEST_S3 ") || !strings.HasSuffix(ran, "\n"+dsn+" "+s3) {
		t.Errorf("with the operator's stores: %v, the builder ran as %s, and the stores as %q", err, ran, e.calls)
	}
	for want, q := range map[string]launch.BuildRequest{"--s3 (or AIOPS_TEST_S3)": {DSN: dsn, Network: "stores"}, "--dsn (or AIOPS_TEST_DSN)": {S3: s3, Network: "stores"},
		"needs --network": {DSN: dsn}} {
		e = &storeEngine{}
		if ran, err := smoke(e, q); err == nil || !strings.Contains(err.Error(), want) || len(e.calls) != 0 || ran != "" {
			t.Errorf("%+v: %v, ran %q and %q; want a refusal naming %s", q, err, ran, e.calls, want)
		}
	}
}

// The build of a site that needs no store starts none, on either path.
func TestDistBuildStartsNoStoreThatNothingNeeds(t *testing.T) {
	noStores(t)
	yaml := filepath.Join(t.TempDir(), "dist.yaml")
	if err := os.WriteFile(yaml, []byte("release: 127.0.0.1:1/aiops/release@sha256:"+strings.Repeat("ab", 32)+"\nplugins: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	build := func(path, modcache, dsn string) error {
		e := &storeEngine{}
		_, err := Tools{Runtime: container.Runtime{Exec: e.exec}}.Build(t.Context(), launch.BuildRequest{DistYAML: yaml, ModCache: modcache, Builder: path, DSN: dsn})
		if err == nil || len(e.calls) != 0 {
			t.Errorf("dist build --builder %s: %v, ran %q; want the refusal of the request and no store", path, err, e.calls)
		}
		return err
	}
	for _, path := range []string{"image", "local", "other"} {
		build(path, "relative", "")
	}
	// Nor does a store that the shell exports ask for a network; one that a flag gives does.
	const dsn = "postgres://127.0.0.1/x"
	for _, exported := range []map[string]string{{"AIOPS_TEST_DSN": dsn, "AIOPS_TEST_S3": "http://127.0.0.1/x"},
		{"AIOPS_TEST_DSN": dsn, "AIOPS_TEST_NETWORK": "aiops-run-abc", "AIOPS_TEST_NETWORK_DSN": dsn}} {
		noStores(t)
		for k, v := range exported {
			t.Setenv(k, v)
		}
		if err := build("image", t.TempDir(), ""); err == nil || strings.Contains(err.Error(), "network") {
			t.Errorf("dist build --builder image with %v exported: %v; want no word of a network", exported, err)
		}
	}
	noStores(t)
	if err := build("image", t.TempDir(), dsn); err == nil || !strings.Contains(err.Error(), "needs --network") {
		t.Errorf("dist build --builder image --dsn with no network: %v; want the refusal", err)
	}
}

// A run that a signal ends removes its stores all the same (ADR-044, addition of
// 2026-12-22).
func TestStoresGoWithACancelledRun(t *testing.T) {
	noStores(t)
	ctx, cancel := context.WithCancel(t.Context())
	e := &storeEngine{}
	tl := Tools{Runtime: container.Runtime{Exec: func(ctx context.Context, c container.Cmd) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return e.exec(ctx, c)
	}}}
	_, stop, err := tl.testStores(ctx, builder.Needs{DSN: "a suite"}, stores{}, false)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	stop()
	if e.ran("docker rm -f -v ") != 1 || e.ran("docker network rm ") != 1 {
		t.Errorf("the stores of a cancelled run stay: %q", e.calls)
	}
}

// Tools.Store starts either engine, and a second store that is given the owner and the
// network of the first joins it.
func TestToolsStoreStartsTheObjectStore(t *testing.T) {
	e := &storeEngine{}
	tl := Tools{Runtime: container.Runtime{Exec: e.exec}}
	db, err := tl.Store(t.Context(), launch.StoreRequest{Action: "start", Engine: launch.StoreDatabase})
	if err != nil {
		t.Fatal(err)
	}
	st, err := tl.Store(t.Context(), launch.StoreRequest{Action: "start", Engine: launch.StoreObject, Owner: db.Owner, Network: db.Network})
	if err != nil {
		t.Fatal(err)
	}
	if st.Owner != db.Owner || st.Network != db.Network || st.NetworkCreated || st.Container != "aiops-store-object-store-"+db.Owner[:16] || st.Port != "49154" ||
		!strings.HasSuffix(st.DSN, "@127.0.0.1:49154/aiops-test") || !strings.HasSuffix(st.NetworkDSN, "@"+st.Container+":8333/aiops-test") {
		t.Errorf("the object store beside %+v = %+v", db, st)
	}
	before := len(e.calls)
	if _, err := tl.Store(t.Context(), launch.StoreRequest{Action: "start", Engine: "queue"}); err == nil || len(e.calls) != before {
		t.Errorf("an engine that is none: %v, ran %q", err, e.calls[before:])
	}
	if _, err := tl.Store(t.Context(), launch.StoreRequest{Action: "clean", Owner: db.Owner}); err != nil || e.ran(fmt.Sprintf("docker ps -aq --no-trunc --filter label=org.aiops.store.owner=%s", db.Owner)) != 1 {
		t.Errorf("clean: %v, ran %q", err, e.calls)
	}
}
