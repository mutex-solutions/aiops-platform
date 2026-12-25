// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// The store network of a site holds the kernel and the stores of its set, one or two, and no
// other member: a container more or less is refused for either set.
func TestStoreNetworkMembers(t *testing.T) {
	db, objects := container.Store{Container: "store", Network: "net", Owner: "run"}, container.Store{Container: "objects"}
	for name, tc := range map[string]struct {
		stores  Stores
		members []string // beside the kernel
		want    bool
	}{
		"the database alone":             {Stores{Store: db}, []string{"store"}, true},
		"both stores":                    {Stores{Store: db, ObjectStore: objects}, []string{"store", "objects"}, true},
		"an object store of no set":      {Stores{Store: db}, []string{"store", "objects"}, false},
		"another container for a store":  {Stores{Store: db}, []string{"unit"}, false},
		"a set without its object store": {Stores{Store: db, ObjectStore: objects}, []string{"store"}, false},
		"a set without its database":     {Stores{Store: db, ObjectStore: objects}, []string{"objects"}, false},
		"a unit beside both stores":      {Stores{Store: db, ObjectStore: objects}, []string{"store", "objects", "unit"}, false},
		"the kernel alone":               {Stores{Store: db}, nil, false},
	} {
		network := map[string]any{"Name": "net", "Driver": "bridge", "Internal": true, "Labels": map[string]string{container.StoreLabel + ".owner": "run"}}
		containers := map[string]any{"kernel-id": map[string]string{"Name": "kernel"}}
		for _, m := range tc.members {
			containers[m+"-id"] = map[string]string{"Name": m}
		}
		network["Containers"] = containers
		data, err := json.Marshal(network)
		if err != nil {
			t.Fatal(err)
		}
		if err := tc.stores.checkNetwork(data, "kernel-id"); (err == nil) != tc.want {
			t.Errorf("%s: %v; want it accepted: %v", name, err, tc.want)
		}
		if err := tc.stores.checkNetwork(data, "another-kernel"); err == nil {
			t.Errorf("%s: accepted without the kernel of the site", name)
		}
	}
}

// The author of the S3 exit has one database, on the network of the machine, and no object
// store (ADR-064 decision 42).
func TestAStoreSetJoinsTheNetworkOfAMachine(t *testing.T) {
	_, trace := usePrivateDocker(t)
	x := &Exit{t: t, owned: &objects{t: t, token: "run", refs: map[string][]string{}, pulls: map[string]string{}}}
	s := x.StartStoreSet(t, "", HostStoreRuntime(), StoreSet{Network: x.MachineNetwork("author")})
	if got := Read(t, trace); strings.Count(got, "\nrun -d ") != 1 || !strings.Contains(got, " --network aiops-exit-run-author ") ||
		!strings.Contains(got, container.PostgresConfigID) || strings.Contains(got, "network create") || strings.Contains(got, " -p ") || strings.Contains(got, "psql") {
		t.Errorf("want one database on the network of the machine, no port and no bootstrap: %s", got)
	}
	if s.ObjectStore != (container.Store{}) || !strings.HasPrefix(s.Store.NetworkDSN, "postgres://postgres@"+s.Store.Container+":5432/") {
		t.Errorf("the set is %+v", s.Store)
	}
}

// The exit reads the order of the commits on a site from the database (ADR-064 decision 42, X3
// and X4), which keeps the time of a commit only where its server starts so.
func TestTheDatabaseKeepsTheTimesOfCommits(t *testing.T) {
	f := &storeRuntimeFake{}
	startSet(t.Context(), t, StoreRuntime{Exec: f.exec, RunInput: f.runInput}, StoreSet{Objects: true}, nil)
	kept := 0
	for _, call := range f.calls {
		if !strings.HasPrefix(call, "docker run ") {
			continue
		}
		if on := strings.HasSuffix(call, " -c track_commit_timestamp=on -c track_wal_io_timing=on"); on != strings.Contains(call, container.PostgresImage) {
			t.Errorf("a store starts as %s", call)
		} else if on {
			kept++
		}
	}
	if kept != 1 {
		t.Errorf("%d databases keep the time of a commit, want 1", kept)
	}
}

// A site may keep the data of its database in memory, and no other store: X5 does so on a hosted
// runner (ADR-064 decision 40).
func TestADatabaseInMemoryIsAskedFor(t *testing.T) {
	const mount = "docker run --mount type=tmpfs,destination=/var/lib/postgresql/data,tmpfs-size=4294967296 -d "
	for _, memory := range []bool{false, true} {
		f := &storeRuntimeFake{}
		startSet(t.Context(), t, StoreRuntime{Exec: f.exec, RunInput: f.runInput}, StoreSet{Objects: true, Memory: memory}, nil)
		for _, call := range f.calls {
			if want := memory && strings.Contains(call, container.PostgresImage) && strings.HasPrefix(call, "docker run "); strings.HasPrefix(call, mount) != want ||
				strings.Contains(call, "tmpfs") != want {
				t.Errorf("with a database in memory %t: %s", memory, call)
			}
		}
	}
}

// The suites of the release build run on the host, so the stores of the pipeline have a port
// there, on the loopback interface.
func TestTheStoresOfThePipelineReachTheHost(t *testing.T) {
	f := &storeRuntimeFake{}
	exec := func(ctx context.Context, c container.Cmd) ([]byte, error) {
		if len(c.Args) > 1 && c.Args[1] == "inspect" && c.Args[0] == "container" {
			return []byte(`{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}],"8333/tcp":[{"HostIp":"127.0.0.1","HostPort":"49154"}]}`), nil
		}
		return f.exec(ctx, c)
	}
	s := startSet(t.Context(), t, StoreRuntime{Exec: exec, RunInput: f.runInput}, StoreSet{Objects: true}, func() (string, error) { return "/relay", nil })
	db, err := url.Parse(s.Store.DSN)
	if err != nil || db.Host != "127.0.0.1:49153" {
		t.Errorf("the database is at %q, %v", s.Store.DSN, err)
	}
	if o, err := url.Parse(s.ObjectStore.DSN); err != nil || o.Host != "127.0.0.1:49154" {
		t.Error("the object store has no address on the host") // without its text, which holds a key
	}
	if s.Store.Network != s.ObjectStore.Network || s.Store.Owner != s.ObjectStore.Owner {
		t.Error("the two stores have no network and owner in common")
	}
}

// Stores that the job gives are used as given, and nothing is started.
func TestThePipelineTakesTheStoresOfTheJob(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("AIOPS_TEST_DSN", "postgres://given")
	t.Setenv("AIOPS_TEST_S3", "http://given")
	if dsn, s3 := (&Exit{t: t}).suiteStores(); dsn != "postgres://given" || s3 != "http://given" {
		t.Errorf("the pipeline has %q and %q", dsn, s3)
	}
}

func TestKernelArgsForNameTheProfileAndEveryRole(t *testing.T) {
	args := KernelArgsFor("self-host-full-shape", "/site/home", "/site/refs", "net", "routed", "image")
	i := slices.Index(args, "image")
	if want := []string{"--profile", "self-host-full-shape", "--role", "all", "--refs-dir", "/site/refs"}; i < 0 || !slices.Equal(args[i+1:], want) {
		t.Errorf("the kernel gets %q; want %q after the image", args, want)
	}
	if !slices.Equal(KernelArgs("/h", "/r", "n", "o", "i"), KernelArgsFor("dev", "/h", "/r", "n", "o", "i")) {
		t.Error("KernelArgs is not the profile dev")
	}
}

// The answers are what psql 16 prints for the options that Query gives it: a row ends with
// the record separator but the last, which ends with a newline, also when it is one empty
// value, and no row prints nothing.
func TestQueryReadsTheRowsOfPsql(t *testing.T) {
	for out, want := range map[string][][]string{
		"":                            nil,
		"\n":                          {{""}},
		"a\x1fb, \"c\"\x1ed\ne\x1f\n": {{"a", `b, "c"`}, {"d\ne", ""}},
	} {
		var args []string
		s := Stores{Store: container.Store{Container: "db"}, rt: StoreRuntime{RunInput: func(_ context.Context, name string, a []string, in []byte) ([]byte, error) {
			args = append([]string{name}, a...)
			if string(in) != "select 1" {
				t.Errorf("psql reads %q", in)
			}
			return []byte(out), nil
		}}}
		got, err := s.Query(t.Context(), "select 1")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q is %q, %v; want %q", out, got, err, want)
		}
		if line := strings.Join(args, " "); !strings.HasPrefix(line, "docker exec -i db psql ") || !strings.Contains(line, " -U postgres ") || !strings.Contains(line, " ON_ERROR_STOP=1 ") {
			t.Errorf("ran %q", line)
		}
	}
}

// Objects reads every page of the list and every object with the curl of the store's image,
// here the one of the host against a server that checks each signature.
func TestObjectsHashesEveryObjectOfTheBucket(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl on PATH; the image of the object store has one")
	}
	const id, secret = "stub-id", "stub-secret"
	bucket := map[string][]byte{"aiops/t/s/plain": []byte("1"), "aiops/t/s/empty": {}, "aiops/t/s/a b+c&d=é%2F$(x)'\"~*": []byte("odd"), "aiops/t/s/z": make([]byte, 1<<20)}
	broken := ""
	var mu sync.Mutex // over bucket and broken: the server reads them on goroutines of its own
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(r.Header.Get("Authorization"), "Signature="+signature(r, secret)) {
			http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
			return
		}
		key, object := strings.CutPrefix(r.URL.Path, "/bucket/")
		switch b, ok := bucket[key]; {
		case object && ok && key != broken:
			_, _ = w.Write(b)
		case r.URL.Path == "/bucket" && r.URL.Query().Get("list-type") == "2":
			type content struct{ Key string }
			var page struct {
				XMLName               xml.Name `xml:"ListBucketResult"`
				Contents              []content
				IsTruncated           bool
				NextContinuationToken string `xml:",omitempty"`
			}
			for _, k := range slices.Sorted(maps.Keys(bucket)) {
				if k <= r.URL.Query().Get("continuation-token") {
					continue
				}
				if page.IsTruncated = len(page.Contents) == 2; page.IsTruncated {
					page.NextContinuationToken = page.Contents[1].Key
					break
				}
				page.Contents = append(page.Contents, content{k})
			}
			_ = xml.NewEncoder(w).Encode(page)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := Stores{ObjectStore: container.Store{Container: "objects", NetworkDSN: strings.Replace(srv.URL, "http://", "http://"+id+":"+secret+"@", 1) + "/bucket"},
		rt: StoreRuntime{RunInput: func(ctx context.Context, name string, args []string, in []byte) ([]byte, error) {
			if want := []string{"exec", "-i", "objects"}; name != "docker" || !slices.Equal(args[:3], want) {
				return nil, fmt.Errorf("ran %s %q", name, args)
			}
			if strings.Contains(strings.Join(args, " "), secret) {
				t.Error("the key of the store is in an argument")
			}
			return runCommand(ctx, args[3], args[4:], in, "AWS_ACCESS_KEY_ID="+id, "AWS_SECRET_ACCESS_KEY="+secret)
		}}}
	want := map[string]string{}
	for k, b := range bucket {
		want[k] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	if got, err := s.Objects(t.Context()); err != nil || !maps.Equal(got, want) {
		t.Errorf("the bucket is %v, %v; want %v", got, err, want)
	}
	mu.Lock()
	broken = "aiops/t/s/plain"
	mu.Unlock()
	if got, err := s.Objects(t.Context()); err == nil {
		t.Errorf("an object that cannot be read gave %v and no error", got)
	}
	mu.Lock()
	clear(bucket)
	mu.Unlock()
	if got, err := s.Objects(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("an empty bucket gave %v, %v", got, err)
	}
	if _, err := (Stores{}).Objects(t.Context()); err == nil {
		t.Error("a set without an object store has objects")
	}
}

// An answer that ends in no newline is cut off, and is not the answer of no row.
func TestQueryRefusesAnAnswerCutShort(t *testing.T) {
	s := Stores{rt: StoreRuntime{RunInput: func(context.Context, string, []string, []byte) ([]byte, error) { return []byte("a\x1fb\x1ec"), nil }}}
	if got, err := s.Query(t.Context(), "select 1"); err == nil {
		t.Errorf("a cut answer is %q and no error", got)
	}
}

// The load of a site puts and deletes objects while X6 of the S3 exit reads the bucket: one
// that is listed and has left when its turn comes is none. A bucket that gives no list is an
// error and never an empty one. The store is a real one, read in its container where
// make test-stores started it, and else by the curl of the host.
func TestObjectsOfABusyBucketOnS3(t *testing.T) {
	given := os.Getenv("AIOPS_TEST_S3")
	if given == "" {
		t.Skip("AIOPS_TEST_S3 is unset; make test-stores sets it")
	}
	store, err := residue.OpenBucket(given)
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.Make(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.Remove(context.Background()); err != nil {
			t.Errorf("remove the bucket of the case: %v", err)
		}
	})
	const leaves = "aiops/default/aiops-test/load/1"
	want := map[string]string{}
	for _, k := range []string{leaves, "aiops/default/t/s/a b+c&d=é%2F$(x)'\"~*", "aiops/default/t/s/empty", "aiops/default/t/s/plain"} {
		v := []byte(k)
		if strings.HasSuffix(k, "empty") {
			v = nil
		}
		if err := b.Put(t.Context(), k, v); err != nil {
			t.Fatal(err)
		}
		if k != leaves {
			want[k] = fmt.Sprintf("%x", sha256.Sum256(v))
		}
	}

	at, err := url.Parse(b.URL())
	if err != nil {
		t.Fatal("the bucket has no URL") // without its text, which holds a key
	}
	secret, _ := at.User.Password()
	name, run := "", func(ctx context.Context, _ string, args []string, in []byte) ([]byte, error) {
		return runCommand(ctx, args[3], args[4:], in, "AWS_ACCESS_KEY_ID="+at.User.Username(), "AWS_SECRET_ACCESS_KEY="+secret)
	}
	if inside, err := url.Parse(os.Getenv("AIOPS_TEST_NETWORK_S3")); err == nil && inside.Host != "" && os.Getenv("AIOPS_TEST_STORE_OWNER") != "" {
		at.Host, name, run = inside.Host, inside.Hostname(), HostStoreRuntime().RunInput
	}
	calls := 0
	s := Stores{ObjectStore: container.Store{Container: name, NetworkDSN: at.String()}, rt: StoreRuntime{
		RunInput: func(ctx context.Context, name string, args []string, in []byte) ([]byte, error) {
			if calls++; calls == 2 { // the list is read, and no object
				if err := b.Delete(ctx, leaves); err != nil {
					return nil, err
				}
			}
			return run(ctx, name, args, in)
		}}}
	if got, err := s.Objects(t.Context()); err != nil || !maps.Equal(got, want) {
		t.Errorf("the bucket is %v, %v; want %v", got, err, want)
	}
	s.ObjectStore.NetworkDSN += "-none"
	if got, err := s.Objects(t.Context()); err == nil {
		t.Errorf("a bucket that does not exist gave %v and no error", got)
	}
}

// signature is that of r by Signature Version 4, computed from what arrived:
// the path and the query are decoded and encoded again, as a server does.
func signature(r *http.Request, secret string) string {
	encode := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	var query, heads []string
	for k, v := range r.URL.Query() {
		query = append(query, encode(k)+"="+encode(v[0]))
	}
	slices.Sort(query)
	_, list, _ := strings.Cut(r.Header.Get("Authorization"), "SignedHeaders=")
	list, _, _ = strings.Cut(list, ",")
	for _, h := range strings.Split(list, ";") {
		v := r.Header.Get(h)
		if h == "host" {
			v = r.Host
		}
		heads = append(heads, h+":"+v+"\n")
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	at := r.Header.Get("X-Amz-Date")
	canon := strings.Join([]string{r.Method, strings.ReplaceAll(encode(r.URL.Path), "%2F", "/"), strings.Join(query, "&"), strings.Join(heads, ""), list, sum("")}, "\n")
	scope := at[:min(8, len(at))] + "/us-east-1/s3/aws4_request"
	key := "AWS4" + secret
	for _, part := range append(strings.Split(scope, "/"), "AWS4-HMAC-SHA256\n"+at+"\n"+scope+"\n"+sum(canon)) {
		h := hmac.New(sha256.New, []byte(key))
		_, _ = io.WriteString(h, part)
		key = string(h.Sum(nil))
	}
	return hex.EncodeToString([]byte(key))
}
