// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
)

func (l *library) Settings(_ context.Context, q operations.SettingsRequest) (operations.RowSettings, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settingsOf(q.Row)
}

func (l *library) settingsOf(row string) (operations.RowSettings, error) {
	if row != conformance.Row && row != conformance.OffRow {
		return operations.RowSettings{}, operations.ErrNotAdded
	}
	values := l.settings[row]
	if values == nil {
		values = map[string]json.RawMessage{conformance.ConfigField: json.RawMessage(`"the first label"`)}
	}
	b, err := json.Marshal(values)
	if err != nil {
		return operations.RowSettings{}, err
	}
	s := operations.RowSettings{Row: row, Added: conformance.Scope, Plugin: ordinaryPlugin, Enabled: l.enabled[row],
		Digest: fmt.Sprintf("%x", sha256.Sum256(b)), WholeConfigBy: l.wholeConfigBy}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		s.Fields = append(s.Fields, operations.SettingField{Name: name, Set: true, Value: slices.Clone(values[name])})
	}
	return s, nil
}

func (*library) Wants(_ context.Context, q operations.WantsRequest) ([]operations.Want, error) {
	if q.ID != conformance.Scope {
		return nil, operations.ErrNotAdded
	}
	return []operations.Want{{Scope: q.ID, Name: conformance.WantedSecret, Rows: []string{conformance.Row}, To: []string{"https://example.test"}, Digest: "want-digest"}}, nil
}

func fixtureKept(home, profile, id string) string {
	return filepath.Join(home, operations.KeptSettings(profile, id))
}

type fixtureSettings struct {
	Values map[string]json.RawMessage
	On     bool
}

func (l *library) Configure(ctx context.Context, q operations.ConfigureRequest) (operations.Change, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	before, after := map[string]fixtureSettings{}, map[string]fixtureSettings{}
	if q.Back != "" {
		b, err := os.ReadFile(fixtureKept(q.Home, q.Profile, q.Back))
		if err != nil || json.Unmarshal(b, &after) != nil {
			return operations.Change{}, operations.ErrChanged
		}
	}
	for _, r := range q.Rows {
		s, err := l.settingsOf(r.Row)
		if err != nil {
			return operations.Change{}, err
		}
		if r.Digest != s.Digest {
			return operations.Change{}, operations.ErrChanged
		}
		b := fixtureSettings{Values: map[string]json.RawMessage{}, On: s.Enabled}
		for _, f := range s.Fields {
			b.Values[f.Name] = f.Value
		}
		before[r.Row] = b
		if q.Back != "" {
			continue
		}
		a := fixtureSettings{Values: maps.Clone(b.Values), On: s.Enabled || q.On}
		if r.Config != "" {
			a.Values = nil
			if json.Unmarshal([]byte(r.Config), &a.Values) != nil || a.Values == nil {
				return operations.Change{}, &operations.FieldError{Row: r.Row, Fields: map[string]string{"": "it is not a map"}}
			}
		}
		maps.Copy(a.Values, r.Set)
		for _, field := range r.Unset {
			delete(a.Values, field)
		}
		after[r.Row] = a
	}
	ch, err := submitAct(ctx, q.Caller, "plugin configure")
	if err != nil {
		return ch, err
	}
	if q.Keep != "" {
		path := fixtureKept(q.Home, q.Profile, q.Keep)
		b, err := json.Marshal(before)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(path), 0o700)
		}
		if err == nil {
			err = os.WriteFile(path, b, 0o600)
		}
		if err != nil {
			return ch, err
		}
	}
	if l.settings == nil {
		l.settings = make(map[string]map[string]json.RawMessage)
	}
	for row, config := range after {
		l.settings[row], l.enabled[row] = config.Values, config.On
	}
	return ch, nil
}

func (*library) Forget(_ context.Context, q operations.ForgetRequest) error {
	err := os.Remove(fixtureKept(q.Home, q.Profile, q.Keep))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
