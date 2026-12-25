// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The run of a plugin that uses kv, secrets and tenants, with what plugin check --seed gives it: the
// fakes answer the callbacks through the wire forms of a server, under the tenant of the
// seed, which has a record whatever its id, secrets holds the seed in the scope of the plugin, and the report lists each callback
// that was answered, in its order (ADR-041, the addition of 2026-12-23 under decision 35).
func TestTheRunServesTheSeed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the cases start the process of the fixture")
	}
	signed, err := os.ReadFile(repoFile(t, "dist/distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	tl := Tools{Signed: signed}
	q := launch.SuiteRequest{Dir: repoFile(t, "internal/authoring/testdata/seeded"), Runtime: "remote"}
	calls := func(tenant string) []launch.Call {
		return []launch.Call{
			{Definition: "secrets", Tenant: tenant, Method: "Get", Args: []string{"absent"}},
			{Definition: "secrets", Tenant: tenant, Method: "Get", Args: []string{"api-token"}},
			{Definition: "kv", Tenant: tenant, Method: "Set", Args: []string{"seen"}},
			{Definition: "kv", Tenant: tenant, Method: "Get", Args: []string{"seen"}},
			{Definition: "tenants", Tenant: tenant, Method: "Info"},
		}
	}
	for _, c := range []struct {
		name, tenant string
		seed         launch.Seed
	}{
		{"the tenant and the secrets of the seed", "initech", launch.Seed{Tenant: "initech", Secrets: map[string]string{"api-token": "a value"}}},
		{"no tenant is default", "default", launch.Seed{Secrets: map[string]string{"api-token": "a value"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := q
			q.Seed = c.seed
			rep, err := tl.Suite(t.Context(), q)
			if err != nil || len(rep.Definitions) != 1 || len(rep.Definitions[0].Failed) > 0 {
				t.Fatalf("step 4 of acme/seeded: %+v, %v; want a pass", rep, err)
			}
			if want := calls(c.tenant); !reflect.DeepEqual(rep.Calls, want) {
				t.Errorf("the run served %+v; want %+v", rep.Calls, want)
			}
		})
	}
	t.Run("a run with no seed holds no secret", func(t *testing.T) {
		rep, err := tl.Suite(t.Context(), q)
		if err != nil || len(rep.Definitions) != 1 || len(rep.Definitions[0].Failed) == 0 {
			t.Fatalf("step 4 of acme/seeded with no secret: %+v, %v; want a failure", rep, err)
		}
		if want := calls("default")[:2]; !reflect.DeepEqual(rep.Calls, want) {
			t.Errorf("the run served %+v; want %+v", rep.Calls, want)
		}
	})
	t.Run("secrets for a release that serves none", func(t *testing.T) {
		// A release of before S3: the same manifest with secrets no callback.
		old := filepath.Join(t.TempDir(), "distribution.yaml")
		_, serves, ok := strings.Cut(string(signed), "\n    secrets:\n      - version:")
		if !ok {
			t.Fatal("the signed manifest serves no secrets")
		}
		head := strings.TrimSuffix(string(signed), serves)
		if err := os.WriteFile(old, []byte(head+strings.Replace(serves, "remote: callback", `remote: "no"`, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		q := launch.SuiteRequest{Dir: repoFile(t, "examples/echoer-remote"), Runtime: "remote", Against: old, Seed: launch.Seed{Secrets: map[string]string{"api-token": "a value"}}}
		rep, err := tl.Suite(t.Context(), q)
		if err != nil || len(rep.Definitions) != 1 || len(rep.Definitions[0].Failed) != 1 || !strings.Contains(rep.Definitions[0].Failed[0], "the release of the run serves no callback of secrets") {
			t.Errorf("a seed of secrets against such a release: %+v, %v; want one failure that says so", rep, err)
		}
	})
}

// The fixture acme/seeded embeds a copy of its plugin.yaml in its main.
func TestTheSeededEmbedsItsManifest(t *testing.T) {
	a, err := os.ReadFile(filepath.Join("testdata", "seeded", "plugin.yaml"))
	b, berr := os.ReadFile(filepath.Join("testdata", "seeded", "cmd", "seeded", "plugin.yaml"))
	if err != nil || berr != nil || string(a) != string(b) {
		t.Errorf("testdata/seeded/cmd/seeded/plugin.yaml is not testdata/seeded/plugin.yaml: %v, %v", err, berr)
	}
}
