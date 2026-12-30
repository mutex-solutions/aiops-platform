// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConfigureKeepsNamesAndNoValues(t *testing.T) {
	s := newActSite(t, nil)
	m, ctx := s.manager(), as(t.Context(), "ann")
	heard := make(chan def.Change, 4)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/changed", Hooks: []kernel.HookUse{def.Changed.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
		def.Changed.On(c, kernel.DefaultStage, func(_ context.Context, ch def.Change) (any, error) { heard <- ch; return nil, nil })
		return nil
	}}))
	const marker = "test-config-value"
	row, off := conformance.Row, conformance.OffRow
	first, err := m.Settings(ctx, row)
	s.must(err)
	second, err := m.Settings(ctx, off)
	s.must(err)
	q := def.Ask{ID: formID(1), Do: def.Configure, On: true, Settings: []operations.RowConfig{
		{Row: row, Digest: first.Digest, Set: map[string]json.RawMessage{"a": json.RawMessage(`"` + marker + `"`), "b": json.RawMessage(`{"inner":"` + marker + `"}`)}, Unset: []string{conformance.ConfigField}},
		{Row: off, Digest: second.Digest, Config: `{"other":"` + marker + `"}`},
	}}
	a, err := m.Start(ctx, q)
	s.must(err)
	again, err := m.Start(ctx, q)
	if err != nil || !again.At.Equal(a.At) {
		t.Fatal("the same settings form did not return its existing act")
	}
	want := []string{row + ".a", row + ".b", row + "." + conformance.ConfigField, off}
	slices.Sort(want)
	if a.End != "" || !a.On || !slices.Equal(a.Fields, want) || !slices.Equal(a.Rows, []string{row, off}) {
		t.Fatal("Start did not record the names and switch")
	}
	a = actEnd(t, s, m, ctx, q.ID)
	if a.End != def.EndPassed || a.Undo != def.Configure {
		t.Fatal("the configure did not pass and offer undo")
	}
	changed := q
	changed.Settings = slices.Clone(q.Settings)
	changed.Settings[1].Config = `{"other":"` + marker + `-another"}`
	if _, err := m.Start(ctx, changed); !errors.Is(err, operations.ErrUsage) {
		t.Fatal("the same act ID took a different settings form")
	}
	conn := actDB(t, s)
	var stored []byte
	s.must(conn.QueryRow(ctx, `SELECT row_to_json(a) FROM plugin_manager.act a WHERE id=$1`, q.ID).Scan(&stored))
	rows := s.chain.records()
	if len(rows) != 1 || rows[0].Detail["fields"] != strings.Join(want, ", ") {
		t.Fatal("the audit row did not keep the field names")
	}
	var event def.Change
	select {
	case event = <-heard:
	case <-time.After(time.Second):
		t.Fatal("configure did not emit its event")
	}
	if event.Operation != def.Configure || event.Target != conformance.Scope {
		t.Error("the event did not name the Configure and its target")
	}
	// A reload failure may repeat what the plugin was given.
	now, err := m.Settings(ctx, row)
	s.must(err)
	s.queue.Next = &reload.Result{Status: reload.RolledBack, Err: fmt.Errorf("the plugin rejected %s", marker)}
	bad := def.Ask{ID: formID(2), Do: def.Configure, Settings: []operations.RowConfig{{Row: row, Digest: now.Digest, Set: q.Settings[0].Set}}}
	_, err = m.Start(ctx, bad)
	s.must(err)
	b := actEnd(t, s, m, ctx, bad.ID)
	if b.End != def.EndUndone || b.Says == "" {
		t.Error("a failed generation did not explain that Configure failed")
	}
	var refused []byte
	s.must(conn.QueryRow(ctx, `SELECT row_to_json(a) FROM plugin_manager.act a WHERE id=$1`, bad.ID).Scan(&refused))
	for at, text := range map[string]string{
		"table": string(stored) + string(refused), "audit": fmt.Sprint(s.chain.records()), "event": fmt.Sprint(event),
		"log": s.log.String(), "Says": b.Says,
	} {
		if strings.Contains(text, marker) {
			t.Errorf("%s kept a setting value", at)
		}
	}
	undo := def.Ask{ID: formID(3), Undoes: a.ID}
	s.queue.Next = nil
	_, err = m.Start(ctx, undo)
	s.must(err)
	if b := actEnd(t, s, m, ctx, undo.ID); b.End != def.EndPassed || b.Do != def.Configure {
		t.Fatal("the settings were not restored after a failed second write")
	}
	got, err := m.Settings(ctx, off)
	s.must(err)
	if got.Enabled || got.Digest != second.Digest {
		t.Error("undo did not restore the row's settings and switch")
	}
	// Another restoration needs the file of this act, not only matching settings.
	s.must(os.Remove(fixtureKept(s.home, "dev", undo.ID)))
	if a, err := m.Act(ctx, undo.ID); err != nil || a.Undo != "" {
		t.Error("an act whose kept file is gone still offers undo")
	}
}

func TestConfigureReportsAFieldAndAnOldDigestAsRefusals(t *testing.T) {
	s := newActSite(t, nil, "secrets")
	m, ctx := s.manager(), as(t.Context(), "ann")
	read, err := m.Settings(ctx, conformance.Row)
	s.must(err)
	for i, tc := range []struct{ digest, config, cause, says string }{
		{read.Digest, "not a map", wire.CauseConfig, "it is not a map"},
		{"old-digest", "{}", wire.CauseChanged, "somebody changed these settings meanwhile"},
	} {
		q := def.Ask{ID: formID(i + 1), Do: def.Configure, Settings: []operations.RowConfig{{Row: read.Row, Digest: tc.digest, Config: tc.config}}}
		_, err := m.Start(ctx, q)
		s.must(err)
		a := actEnd(t, s, m, ctx, q.ID)
		if a.End != def.EndRefused || a.Cause != tc.cause || !strings.Contains(a.Says, tc.says) {
			t.Errorf("configure ended as %s with cause %s; want refused with cause %s", a.End, a.Cause, tc.cause)
		}
	}
	if len(s.queue.Submissions()) != 0 {
		t.Error("a refused configure was submitted")
	}
}

type silentSecrets struct{ secrets.Admin }

func (silentSecrets) Names(context.Context, string) ([]string, error) {
	return nil, errors.New("the store does not answer")
}

func TestConfigureRefusesAnUnansweringSecretStore(t *testing.T) {
	s := newActSite(t, nil, "secrets")
	kerneltest.Mount(s.root, provides("aiops-test/silent-secrets", secrets.AdminKey, secrets.Admin(silentSecrets{})))
	m, ctx := s.manager(), as(t.Context(), "ann")
	read, err := m.Settings(ctx, conformance.Row)
	s.must(err)
	q := def.Ask{ID: formID(1), Do: def.Configure, Settings: []operations.RowConfig{{Row: read.Row, Digest: read.Digest, Config: "{}"}}}
	_, err = m.Start(ctx, q)
	s.must(err)
	a := actEnd(t, s, m, ctx, q.ID)
	if a.End != def.EndRefused || a.Cause != wire.CauseSecretsWrite || len(s.queue.Submissions()) != 0 {
		t.Error("configure did not fail closed when the store could not answer")
	}
}

func actDB(t *testing.T, s *site) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(t.Context(), s.dsn)
	if err != nil {
		t.Fatal("the act database did not open")
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func TestActRetentionForgetsTheExpiredAndTheOrphanedSettings(t *testing.T) {
	s := newActSite(t, nil)
	m, ctx := s.manager(), as(t.Context(), "ann")
	read, err := m.Settings(ctx, conformance.Row)
	s.must(err)
	q := def.Ask{ID: formID(1), Do: def.Configure, Settings: []operations.RowConfig{{Row: read.Row, Digest: read.Digest, Config: "{}"}}}
	_, err = m.Start(ctx, q)
	s.must(err)
	if a := actEnd(t, s, m, ctx, q.ID); a.End != def.EndPassed || a.Undo != def.Configure {
		t.Fatal("configure did not keep what undo needs")
	}
	// A later config: {} holds even an empty map, without changing its digest.
	s.lib.mu.Lock()
	s.lib.wholeConfigBy = &operations.SiteLayer{Layer: operations.LayerPatch}
	s.lib.mu.Unlock()
	if a, err := m.Act(ctx, q.ID); err != nil || a.Undo != "" {
		t.Error("an empty whole config from Git did not hold undo")
	}
	s.must(errors.Join(s.row.Dispose(t.Context()), s.row.Await(t.Context())))
	c := actDB(t, s)
	_, err = c.Exec(ctx, `UPDATE plugin_manager.act SET asked_at=$1 WHERE id=$2`, time.Now().Add(-def.ActsKept-time.Hour), q.ID)
	s.must(err)
	orphan := fixtureKept(s.home, "dev", formID(2))
	s.must(os.MkdirAll(filepath.Dir(orphan), 0o700))
	s.must(os.WriteFile(orphan, []byte("{}"), 0o600))
	s.row = s.root.Plugin(s.plugin, nil)
	m = s.manager()
	s.until("the expiry of the act and the two kept files", func() bool {
		_, actErr := m.Act(ctx, q.ID)
		_, expired := os.Stat(fixtureKept(s.home, "dev", q.ID))
		_, abandoned := os.Stat(orphan)
		return errors.Is(actErr, def.ErrNoAct) && os.IsNotExist(expired) && os.IsNotExist(abandoned)
	})
}
