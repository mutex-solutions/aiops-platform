// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// delivers starts the server of the site on its home and has the sample sender post one alarm to it, which
// has to be one incident on the service that the alarm names, and its end the end of the incident.
func (d *desk) delivers(server string) {
	d.Helper()
	db, people := sqlfake.New(d.T), harness.NewOperators(d.T)
	files, err := smokeboot.Refs(db.DSN, db.RolePrefix, os.Getenv("AIOPS_TEST_S3"))
	if err == nil {
		err = smokeboot.ApplyBootstrap(d.Context(), db.DSN, db.RolePrefix)
	}
	if err != nil {
		d.Fatal(err)
	}
	refs := d.TempDir()
	for name, b := range files {
		exitenv.Write(d.T, filepath.Join(refs, name), string(b))
	}
	layer := filepath.Join(d.home, "profiles", connector.Profile, "aiops.patch.yml")
	b, _ := os.ReadFile(layer)                                                                                                          // which plugin enable wrote
	exitenv.Write(d.T, filepath.Join(d.home, "profiles", "cli", "profile.yaml"), "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n") // the commands of a sender's token
	exitenv.Write(d.T, layer, string(b)+fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: tenant-lifecycle, config: {tenants: [default]}}
- {id: tenant-directory, config: {admins: [{subject: %[2]q, role: tenant-admin}, {subject: %[3]q, role: operator}]}}
%[4]s- insert:
%[5]s`, db.RolePrefix, people.Subject("default", admin), people.Subject("default", operator), smokeboot.AnyPorts, people.Rows("[api, worker]", "default")))
	p, err := harness.Start(d.T, server, harness.Options{Profile: connector.Profile, Home: d.home, Context: d.Context(), Limits: harness.ReleaseLimits, RefsDir: refs})
	if err != nil {
		d.Fatal(err)
	}
	d.Cleanup(p.Release)
	until := func(what string, ok func(harness.Snapshot) bool) {
		d.Helper()
		if last, is := p.Until(2*time.Minute, ok); !is {
			d.Fatalf("not in two minutes: %s\n%s", what, last.Output)
		}
	}
	until("the row of the contributor", func(s harness.Snapshot) bool {
		return s.Running() && s.Status.Ready && slices.ContainsFunc(s.Status.Rows, func(r serve.StatusRow) bool { return r.ID == sampleRow+":"+sampleRow && r.State == "ACTIVE" })
	})
	url, own := people.At(p, "default", admin).Site()
	d.env = append(d.env, "AIOPS_API_TOKEN="+own)
	token := ""
	until("the administrator of the tenant, who comes with it", func(harness.Snapshot) bool {
		got := d.run("", "ingest-token", "create", "--name", "sample-sender")
		token = strings.TrimSpace(got.Out)
		return got.Code == 0
	})
	post := func(file string) {
		d.Helper()
		body := exitenv.Read(d.T, filepath.Join(repo(), filepath.FromSlash(sample), "fixtures", "signals", file))
		q, err := http.NewRequestWithContext(d.Context(), http.MethodPost, url+"/v1/ingest/"+sampleRow+":"+sampleRow, strings.NewReader(body))
		if err != nil {
			d.Fatal(err)
		}
		q.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(q)
		if err != nil {
			d.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			d.Fatalf("the alarm %s is answered %d", file, res.StatusCode)
		}
	}
	is := func(state incidents.State) func(harness.Snapshot) bool {
		return func(harness.Snapshot) bool {
			var page struct{ Incidents []incidents.Record }
			code, text := people.At(p, "default", operator).Ask("GET /v1/incidents?limit=100", "")
			if code != http.StatusOK || json.Unmarshal([]byte(text), &page) != nil {
				d.Fatalf("the incidents are answered %d %s", code, text)
			}
			return len(page.Incidents) == 1 && strings.HasPrefix(page.Incidents[0].Key.String(), "service:") && strings.HasSuffix(page.Incidents[0].Key.String(), "/cart") && page.Incidents[0].State == state
		}
	}
	post("raised.json")
	until("one incident on the service cart", is(incidents.Open))
	post("cleared.json")
	until("the end of the incident", is(incidents.Resolved))
}
