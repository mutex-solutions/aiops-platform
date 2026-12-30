// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pm "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

// ConfigField and WantedSecret name a field of Row and a secret Scope wants.
const (
	ConfigField   = "label"
	WantedSecret  = "login-token"
	settingChange = `"another label"`
)

func (u *user) settingsPermissions() {
	q := u.configureForm()
	if wants, err := u.Wants(u.asks(), Scope); !errors.Is(err, tenants.ErrDenied) || len(wants) != 0 {
		u.Error("a platform administrator without secrets.write was not denied Wants")
	}
	who := identitiesfake.Caller("default", "eve", true)
	ctx := identities.With(u.asks(), who)
	u.grantSecretsWrite(who)
	if s, err := u.Settings(ctx, Row); !errors.Is(err, tenants.ErrDenied) || len(s.Fields) != 0 {
		u.Error("a tenant administrator without platform.plugins was not denied Settings")
	}
	if wants, err := u.Wants(ctx, Scope); err != nil || !slices.ContainsFunc(wants, func(w operations.Want) bool {
		return w.Scope == Scope && w.Name == WantedSecret && slices.Contains(w.Rows, Row) && w.Digest != ""
	}) {
		u.Error("a tenant administrator did not get the plugin's wanted secret")
	}
	if a, err := u.Start(ctx, q); !errors.Is(err, tenants.ErrDenied) || a.ID != "" {
		u.Error("a tenant administrator without platform.plugins was not denied Configure")
	}
}

func (u *user) grantSecretsWrite(who identities.Caller) {
	_, _, dir := deftest.Consume(u.T, u.Root, tenants.Key)
	if err := dir.PutBinding(tenantsfake.As(u.Context(), "default"), tenants.Binding{Subject: who.Subject(), Role: tenants.TenantAdmin}); err != nil {
		u.Fatal("could not grant the tenant administrator role")
	}
}

func (u *user) settings() operations.RowSettings {
	u.Helper()
	s, err := u.Settings(u.asks(), Row)
	if err != nil || s.Row != Row || s.Added != Scope || s.Digest == "" {
		u.Fatal("could not read the settings of the fixture row")
	}
	return s
}

func (u *user) configureForm() pm.Ask {
	r := operations.RowConfig{Row: Row, Digest: u.settings().Digest, Set: map[string]json.RawMessage{ConfigField: json.RawMessage(settingChange)}}
	return pm.Ask{ID: actID(1), Do: pm.Configure, Settings: []operations.RowConfig{r}}
}

func (u *user) configure() {
	ctx, q := u.asks(), u.configureForm()
	u.noSettingValue(u.start(ctx, q))
	a := u.ended(q.ID, pm.EndPassed)
	if a.Undo != pm.Configure || !slices.Equal(a.Rows, []string{Row}) || !slices.Equal(a.Fields, []string{Row + "." + ConfigField}) {
		u.Error("the configure record did not name its field or offer undo")
	}
	if now := u.settings(); now.Digest == q.Settings[0].Digest || !slices.ContainsFunc(now.Fields, func(field operations.SettingField) bool {
		return field.Name == ConfigField && field.Set && string(field.Value) == settingChange
	}) {
		u.Error("configure did not change the specified field and its digest")
	}
	q.ID = actID(2)
	u.start(ctx, q)
	stale := u.ended(q.ID, pm.EndRefused)
	if stale.Cause != wire.CauseChanged {
		u.Error("replaying a form from the previous config was not refused as stale")
	}
	b := u.start(ctx, pm.Ask{ID: actID(3), Undoes: a.ID})
	b = u.ended(b.ID, pm.EndPassed)
	a = u.ended(a.ID, pm.EndPassed)
	if b.Do != pm.Configure || b.Undoes != a.ID || a.Undone != b.ID || a.Undo != "" || u.settings().Digest != q.Settings[0].Digest {
		u.Error("undo did not link its two acts and restore the original config")
	}
	u.recorded(3)
	if len(u.Records()) != 3 || len(u.Queue.Submissions()) != 2 {
		u.Error("each act should leave an audit row, and only the two passing acts should submit")
	}
	u.noSettingValue(a, stale, b, u.Records())
}

func (u *user) secretConfigure() {
	q := u.configureForm()
	u.PutSecret()
	u.start(u.asks(), q)
	a := u.ended(q.ID, pm.EndRefused)
	u.recorded(1)
	if a.Cause != wire.CauseSecretsWrite || len(u.Queue.Submissions()) != 0 || len(u.Records()) != 1 || u.settings().Digest != q.Settings[0].Digest {
		u.Error("a caller without secrets.write changed the settings of a plugin with a secret")
	}
	u.noSettingValue(a, u.Records())
	u.grantSecretsWrite(Ann)
	q.ID = actID(2)
	u.start(u.asks(), q)
	u.ended(q.ID, pm.EndPassed)
}

func (u *user) noSettingValue(records ...any) {
	u.Helper()
	b, err := json.Marshal(records)
	if err != nil || strings.Contains(string(b), strings.Trim(settingChange, `"`)) {
		u.Error("an act or audit record was unreadable or held a config value")
	}
}
