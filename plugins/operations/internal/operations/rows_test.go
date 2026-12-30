// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"errors"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
)

func TestBatchSwitchRefusesWithoutWritingOrSubmitting(t *testing.T) {
	for _, c := range []struct {
		name string
		row  launch.Row
		keys []launch.KeyProviders
		want error
	}{
		{"crosses plugins", launch.Row{ID: "other", Plugin: "acme/other", Enabled: true}, nil, def.ErrUsage},
		{"later layer", launch.Row{ID: "other", Plugin: "acme/echo", Enabled: true, EnabledBy: launch.Layer{Number: 4, File: "git.yml"}}, nil, def.ErrLayer},
		{"last bound providers", launch.Row{ID: "other", Plugin: "acme/echo", Enabled: true},
			[]launch.KeyProviders{{Name: "work", Provider: "bound", Rows: []string{"echo", "other"}}}, def.ErrRefused},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHome(t)
			put(t, h, "profiles/dev/profile.yaml", "bundles: [aiops-core]\n")
			rd := launch.Rendered{Composition: launch.Composition{Rows: []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true}, c.row}}, Keys: c.keys}
			l := Library{Box: rowsBox{installBox{&packBox{}}, rd}, LockWait: time.Second}
			q, _ := reloadfake.New()
			r := def.RowRequest{Caller: def.Caller{Reload: q}, Home: h.Dir, Profile: "dev", Row: "echo", More: []string{"other"}}
			before := tree(t, h)
			if ch, err := l.Disable(t.Context(), r); !errors.Is(err, c.want) || len(q.Submissions()) != 0 || len(ch.Written) != 0 || !equal(tree(t, h), before) {
				t.Errorf("Disable = %+v, %v; want %v without a write or a submission", ch, err, c.want)
			}
		})
	}
}
