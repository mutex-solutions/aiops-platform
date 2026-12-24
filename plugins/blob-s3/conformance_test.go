// SPDX-License-Identifier: Apache-2.0

package blobs3_test

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	blobs3 "github.com/mutex-solutions/aiops-platform/plugins/blob-s3"
	"github.com/mutex-solutions/aiops-platform/plugins/blob-s3/internal/s3"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself over the object test store of AIOPS_TEST_S3. With no such
// variable it fails, naming it: a pass on anything else would attest a provider that never
// ran. infra-suites runs it, and plugin check and dist build, none of them with -short.
func TestConformance(t *testing.T) {
	if testing.Short() {
		t.Skip("infra-suites runs the suite of blob on the object test store")
	}
	conformance.Run(t, MountBlob)
}

// MountBlob is the mount that step 5 of plugin check looks up by its name. Each case has a
// bucket of its own, since Drained() looks at the whole of one.
func MountBlob(t *testing.T) *conformance.Env { return mountOn(t, os.Getenv("AIOPS_TEST_S3")) }

// mountOn mounts the row on a new bucket of the server at store, the URL
// http://<key id>:<secret>@<host>:<port>/<bucket>, whose bucket it leaves alone.
func mountOn(t *testing.T, store string) *conformance.Env {
	t.Helper()
	if store == "" {
		t.Fatal("AIOPS_TEST_S3 is unset: the suite of blob on blob-s3 needs the object test store; make test-stores starts one and names it")
	}
	u, err := url.Parse(store)
	if err != nil || u.User == nil {
		t.Fatal("AIOPS_TEST_S3 is no URL of the form http://<key id>:<secret>@<host>:<port>/<bucket>") // without its text, which holds a key
	}
	secret, _ := u.User.Password()
	id := u.User.Username()
	u.User, u.Path = nil, ""
	bucket := "aiops-suite-" + strings.ToLower(rand.Text())
	c := s3.New(s3.Config{Endpoint: u, Region: "us-east-1", Bucket: bucket, AccessKey: id, SecretKey: secret})
	if _, err := c.Do(t.Context(), http.MethodPut, "", nil, nil); err != nil {
		t.Fatalf("make the bucket of the case: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		defer c.Close()
		for {
			keys, err := c.List(ctx, "", 1000)
			for _, k := range keys {
				if err == nil {
					err = c.Delete(ctx, k)
				}
			}
			if err != nil {
				t.Errorf("empty the bucket of the case: %v", err)
				return
			}
			if len(keys) == 0 {
				break
			}
		}
		if _, err := c.Do(ctx, http.MethodDelete, "", nil, nil); err != nil {
			t.Errorf("remove the bucket of the case: %v", err)
		}
	})
	return mount(t, map[string]any{"endpoint": u.String(), "bucket": bucket, "accessKey": id, "secretKey": secret})
}

// mount mounts the row with cfg on a root of its own, with the fakes of the other definitions
// around it.
func mount(t *testing.T, cfg map[string]any) *conformance.Env {
	t.Helper()
	launcher, lp := launchfake.New()
	root := kerneltest.New(t)
	site := conformance.NewSite(t, root)
	launcher.TableFn = site.Table(blobs3.ID)
	kerneltest.Mount(root, lp, site.Durable())
	return &conformance.Env{Provider: site.Provider(t, launcher, blobs3.Plugin, cfg), Consumer: site.Consumer, Purge: site.Purge}
}
