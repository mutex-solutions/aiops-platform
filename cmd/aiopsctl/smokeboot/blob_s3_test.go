// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"crypto/rand"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	blobs3 "github.com/mutex-solutions/aiops-platform/plugins/blob-s3"
	configrefs "github.com/mutex-solutions/aiops-platform/plugins/config-refs"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// Refs writes every file that a row of aiops-base or of aiops-datasources names, and an error of it holds
// no key.
func TestRefsNameEveryFileOfTheBundles(t *testing.T) {
	const dsn = "postgres://postgres@127.0.0.1:54321/db?sslmode=disable"
	refs, err := Refs(dsn, "sitea_", "http://key:se%2Fcret@127.0.0.1:8333/a-bucket")
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, bundle := range []string{"aiops-base", "aiops-datasources"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "dist", "bundles", bundle, "bundle.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "#") {
				continue
			}
			for _, s := range strings.Split(line, "${file:")[1:] {
				name, _, _ := strings.Cut(s, "}")
				named = append(named, name)
			}
		}
	}
	slices.Sort(named)
	if got := slices.Sorted(maps.Keys(refs)); !slices.Equal(got, named) {
		t.Errorf("Refs writes %v; the rows of the bundles name %v", got, named)
	}
	runtime, err := BootstrapDSN(dsn, "sitea_", driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"s3-endpoint": "http://127.0.0.1:8333", "s3-bucket": "a-bucket", "s3-access-key": "key", "s3-secret-key": "se/cret", "sql-runtime-dsn": runtime} {
		if string(refs[name]) != want {
			t.Errorf("%s holds %q, want %q", name, refs[name], want)
		}
	}
	if len(refs["kek-key"]) != 32 {
		t.Errorf("kek-key holds %d bytes, want 32", len(refs["kek-key"]))
	}
	for _, bad := range []string{"", "127.0.0.1:8333/b", "http://127.0.0.1:8333/b", "http://key:hunter@127.0.0.1:8333", "http://key:hunter@127.0.0.1:8333/", "http://key:hunter@:port/b"} {
		if _, err := Refs(dsn, "sitea_", bad); err == nil || strings.Contains(err.Error(), "hunter") {
			t.Errorf("Refs with the store %q: %v; want a refusal without its key", bad, err)
		}
	}
}

// The row of blob-s3, with the config of aiops-base and the files of Refs, reaches the
// object test store: a boot alone does not say so, since the row dials nothing before a
// call (ADR-064 decisions 16, 34 and 55).
func TestShippedRefsReachTheStoreOnS3(t *testing.T) {
	s3 := os.Getenv("AIOPS_TEST_S3")
	if s3 == "" {
		t.Skip("AIOPS_TEST_S3 is unset; set it to run this case on the object test store")
	}
	refs, err := Refs("postgres://postgres@127.0.0.1:1/db", "sitea_", s3)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range refs {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	launcher, lp := launchfake.New()
	launcher.Flags = map[string]string{"refs-dir": dir}
	root := kerneltest.New(t)
	site := conformance.NewSite(t, root)
	launcher.TableFn = site.Table(blobs3.ID)
	kerneltest.Mount(root, lp, site.Durable())
	if err := root.Plugin(configrefs.Plugin, map[string]any{"maxFileBytes": int64(65536)}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	file := func(name string) launch.Ref { return launch.Ref{Scheme: "file", Name: name} }
	site.Provider(t, launcher, blobs3.Plugin, map[string]any{"endpoint": file("s3-endpoint"), "bucket": file("s3-bucket"), "accessKey": file("s3-access-key"), "secretKey": file("s3-secret-key")})
	blob := site.Consumer(t, conformance.One, "").Blob
	// The bucket is the shared one of the store, so the case has a key of its own there.
	ctx, key := tenantsfake.As(t.Context(), "acme"), "refs/"+rand.Text()
	if err := blob.Put(ctx, key, []byte("v")); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := blob.Get(ctx, key); err != nil || !ok || string(got) != "v" {
		t.Errorf("Get = %q, %v, %v; want the value that Put wrote", got, ok, err)
	}
	if err := blob.Delete(ctx, key); err != nil {
		t.Error(err)
	}
}
