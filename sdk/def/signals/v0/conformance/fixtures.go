// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

// Fixtures reads the families of a contribution from dir, the directory fixtures/signals of its
// plugin, for a run that has no Go of the plugin to ask, as that of plugin check in the runtime
// remote (07-c4-plugin-sdk.md section 8.2). There cases.json lists a family for each route, and
// names in it the files beside it, each a payload as the sender sent it:
//
//	[{"suffix": "", "firing": "firing.json", "resolved": "resolved.json",
//	  "truncated": "cut.json", "omitted": 3,
//	  "changes": [{"body": "sync.json", "outcome": "synced", "targets": ["workload:prod/shop/Deployment/web"]}],
//	  "complete": "all.json", "partial": "some.json", "foreign": ["other.json"]}]
func Fixtures(t testing.TB, dir string) (out []Family) {
	t.Helper()
	read := func(name string) []byte {
		t.Helper()
		if name == "" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.Base(name)))
		if err != nil {
			t.Fatalf("signals: the fixtures of the plugin: %v", err)
		}
		return b
	}
	var cases []struct {
		Suffix, Firing, Resolved, Truncated, Complete, Partial string
		Omitted                                                int
		Changes                                                []struct {
			Body    string
			Outcome signals.Outcome
			Targets []string
		}
		Foreign []string
	}
	d := json.NewDecoder(bytes.NewReader(read("cases.json")))
	d.DisallowUnknownFields()
	if err := d.Decode(&cases); err != nil {
		t.Fatalf("signals: cases.json of the fixtures of the plugin: %v", err)
	}
	for _, c := range cases {
		f := Family{Suffix: c.Suffix, Firing: read(c.Firing), Resolved: read(c.Resolved), Truncated: read(c.Truncated), Omitted: c.Omitted, Complete: read(c.Complete), Partial: read(c.Partial)}
		for _, x := range c.Changes {
			f.Changes = append(f.Changes, Landed{read(x.Body), x.Outcome, x.Targets})
		}
		for _, name := range c.Foreign {
			f.Foreign = append(f.Foreign, read(name))
		}
		out = append(out, f)
	}
	return out
}
