// SPDX-License-Identifier: Apache-2.0

package surface

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// schema is version 1 (06-c3-chatops-oncall.md section 4). The first four tables are of the platform, with
// no row-level security: they are read before the tenant is known. bot_token is sealed under a data key of
// the platform, never one of a tenant. The others are of the tenant of the handle. One channel is bound for one
// tenant, whoever binds it, since the binding names the tenant of what comes from there.
const schema = `CREATE TABLE installation (
	installation_id text NOT NULL PRIMARY KEY,
	app_id text NOT NULL,
	owner_tenant_id text NOT NULL,
	enterprise_id text NOT NULL,
	team_id text NOT NULL,
	is_enterprise_install boolean NOT NULL,
	bot_user_id text NOT NULL,
	installed_by_slack_user_id text NOT NULL,
	bot_token bytea NOT NULL,
	default_pillar text NOT NULL,
	updated_at timestamptz NOT NULL,
	revoked_at timestamptz,
	UNIQUE (app_id, enterprise_id, team_id)
);
CREATE TABLE installation_grant (
	installation_id text NOT NULL REFERENCES installation,
	tenant_id text NOT NULL,
	status text NOT NULL,
	requested_by text NOT NULL,
	approved_by text NOT NULL,
	approved_at timestamptz,
	PRIMARY KEY (installation_id, tenant_id)
);
CREATE TABLE installation_workspace (
	installation_id text NOT NULL REFERENCES installation,
	team_id text NOT NULL,
	granted_at timestamptz NOT NULL,
	revoked_at timestamptz,
	PRIMARY KEY (installation_id, team_id)
);
CREATE TABLE user_link (
	installation_id text NOT NULL REFERENCES installation,
	slack_user_id text NOT NULL,
	platform_user_id text NOT NULL,
	link_method text NOT NULL,
	verified_for_approvals boolean NOT NULL,
	dm_tenant_id text NOT NULL,
	last_pillar text NOT NULL,
	linked_at timestamptz NOT NULL,
	PRIMARY KEY (installation_id, slack_user_id),
	UNIQUE (installation_id, platform_user_id)
);
CREATE TABLE channel_binding (
	tenant_id text NOT NULL,
	installation_id text NOT NULL,
	channel_id text NOT NULL,
	default_pillar text NOT NULL,
	allow_external boolean NOT NULL,
	PRIMARY KEY (tenant_id, installation_id, channel_id),
	UNIQUE (installation_id, channel_id)
);
CREATE TABLE thread_session (
	tenant_id text NOT NULL,
	installation_id text NOT NULL,
	channel_id text NOT NULL,
	thread_ts text NOT NULL,
	pillar text NOT NULL,
	session_state text NOT NULL,
	incident_id text NOT NULL,
	run_id text NOT NULL,
	stream_ts text NOT NULL,
	rearm_at timestamptz,
	PRIMARY KEY (tenant_id, installation_id, channel_id, thread_ts)
);
CREATE TABLE interaction_log (
	tenant_id text NOT NULL,
	installation_id text NOT NULL,
	envelope_key text NOT NULL,
	kind text NOT NULL,
	slack_user_id text NOT NULL,
	platform_user_id text NOT NULL,
	verb text NOT NULL,
	question_sha256 text NOT NULL,
	approval_id text NOT NULL,
	verdict text NOT NULL,
	outcome text NOT NULL,
	received_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, installation_id, envelope_key)
);`

const approved = "approved" // the status of a grant that counts

type (
	none struct{}

	ofInstallation struct {
		ID string `sql:"installation_id"`
	}
	installation struct {
		ID          string     `sql:"installation_id"`
		App         string     `sql:"app_id"`
		Owner       string     `sql:"owner_tenant_id"`
		Enterprise  string     `sql:"enterprise_id"`
		Team        string     `sql:"team_id"`
		Org         bool       `sql:"is_enterprise_install"`
		Bot         string     `sql:"bot_user_id"`
		InstalledBy string     `sql:"installed_by_slack_user_id"`
		Token       []byte     `sql:"bot_token"`
		Pillar      string     `sql:"default_pillar"`
		Updated     time.Time  `sql:"updated_at"`
		Revoked     *time.Time `sql:"revoked_at"`
	}
	renewal struct {
		ID      string     `sql:"installation_id"`
		Bot     string     `sql:"bot_user_id"`
		Token   []byte     `sql:"bot_token"`
		Pillar  string     `sql:"default_pillar"`
		Updated time.Time  `sql:"updated_at"`
		Revoked *time.Time `sql:"revoked_at"`
	}
	revocation struct {
		ID      string     `sql:"installation_id"`
		Token   []byte     `sql:"bot_token"`
		Revoked *time.Time `sql:"revoked_at"`
	}
	ofGrant struct {
		ID     string `sql:"installation_id"`
		Status string `sql:"status"`
	}
	ofStatus struct {
		Status string `sql:"status"`
	}
	grant struct {
		ID     string `sql:"installation_id"`
		Tenant string `sql:"tenant_id"`
	}
	ofOwner struct {
		Tenant string `sql:"owner_tenant_id"`
	}
	grantee struct {
		Tenant string `sql:"tenant_id"`
	}
	workspace struct {
		ID      string     `sql:"installation_id"`
		Team    string     `sql:"team_id"`
		Granted time.Time  `sql:"granted_at"`
		Revoked *time.Time `sql:"revoked_at"`
	}

	ofUser struct {
		ID   string `sql:"installation_id"`
		User string `sql:"slack_user_id"`
	}
	ofAccount struct {
		ID      string `sql:"installation_id"`
		Account string `sql:"platform_user_id"`
	}
	userLink struct {
		ID       string    `sql:"installation_id"`
		User     string    `sql:"slack_user_id"`
		Account  string    `sql:"platform_user_id"`
		Method   string    `sql:"link_method"`
		Verified bool      `sql:"verified_for_approvals"`
		DM       string    `sql:"dm_tenant_id"`
		Last     string    `sql:"last_pillar"`
		Linked   time.Time `sql:"linked_at"`
	}
	ofVerified struct {
		ID       string `sql:"installation_id"`
		Verified bool   `sql:"verified_for_approvals"`
	}
	userPillar struct {
		ID   string `sql:"installation_id"`
		User string `sql:"slack_user_id"`
		Last string `sql:"last_pillar"`
	}
	userTenant struct {
		ID   string `sql:"installation_id"`
		User string `sql:"slack_user_id"`
		DM   string `sql:"dm_tenant_id"`
	}

	ofChannel struct {
		ID      string `sql:"installation_id"`
		Channel string `sql:"channel_id"`
	}
	ofPillar struct {
		Pillar string `sql:"default_pillar"`
	}
	binding struct {
		ID       string `sql:"installation_id"`
		Channel  string `sql:"channel_id"`
		Pillar   string `sql:"default_pillar"`
		External bool   `sql:"allow_external"`
	}

	ofThread struct {
		ID      string `sql:"installation_id"`
		Channel string `sql:"channel_id"`
		Thread  string `sql:"thread_ts"`
	}
	thread struct {
		ID       string     `sql:"installation_id"`
		Channel  string     `sql:"channel_id"`
		Thread   string     `sql:"thread_ts"`
		Pillar   string     `sql:"pillar"`
		State    string     `sql:"session_state"`
		Incident string     `sql:"incident_id"`
		Run      string     `sql:"run_id"`
		Stream   string     `sql:"stream_ts"`
		Rearm    *time.Time `sql:"rearm_at"`
	}
	line struct {
		ID       string    `sql:"installation_id"`
		Key      string    `sql:"envelope_key"`
		Kind     string    `sql:"kind"`
		User     string    `sql:"slack_user_id"`
		Account  string    `sql:"platform_user_id"`
		Verb     string    `sql:"verb"`
		Question string    `sql:"question_sha256"`
		Approval string    `sql:"approval_id"`
		Verdict  string    `sql:"verdict"`
		Outcome  string    `sql:"outcome"`
		Received time.Time `sql:"received_at"`
	}
)

// maxRows bounds a list. More channels, workspaces or approvers than that are not looked at.
const maxRows = 1000

// equal has a list hold the rows whose columns are those of its input.
func equal(columns ...string) (out []sql.Filter) {
	for _, c := range columns {
		out = append(out, sql.Filter{Column: c, Op: sql.FilterEqual})
	}
	return out
}

var (
	addInstall    = sql.Insert[installation, none]("add_installation", "installation")
	getInstall    = sql.Get[ofInstallation, installation]("get_installation", "installation", []string{"installation_id"})
	renewInstall  = sql.Update[renewal, none]("renew_installation", "installation", []string{"installation_id"}, []string{"bot_user_id", "bot_token", "default_pillar", "updated_at", "revoked_at"})
	revokeInstall = sql.Update[revocation, none]("revoke_installation", "installation", []string{"installation_id"}, []string{"bot_token", "revoked_at"})
	listGrants    = sql.List[ofGrant, grantee]("list_grants", "installation_grant", equal("installation_id", "status"), []sql.Order{{Column: "tenant_id"}}, maxRows)
	listGrantees  = sql.List[ofInstallation, grantee]("list_grantees", "installation_grant", equal("installation_id"), []sql.Order{{Column: "tenant_id"}}, maxRows)
	listOwned     = sql.List[ofOwner, ofInstallation]("list_owned", "installation", equal("owner_tenant_id"), []sql.Order{{Column: "installation_id"}}, maxRows)
	listGranted   = sql.List[ofStatus, grant]("list_granted", "installation_grant", equal("status"), []sql.Order{{Column: "installation_id"}, {Column: "tenant_id"}}, maxRows)
	putWorkspace  = sql.Upsert[workspace, none]("put_workspace", "installation_workspace", []string{"installation_id", "team_id"})
	listWorkspace = sql.List[ofInstallation, workspace]("list_workspaces", "installation_workspace", equal("installation_id"), []sql.Order{{Column: "team_id"}}, maxRows)

	lockLinks   = sql.Update[installation, none]("lock_links", "installation", []string{"installation_id"}, []string{"owner_tenant_id"})
	getLink     = sql.Get[ofUser, userLink]("get_link", "user_link", []string{"installation_id", "slack_user_id"})
	findAccount = sql.Get[ofAccount, userLink]("find_account", "user_link", []string{"installation_id", "platform_user_id"})
	putLink     = sql.Upsert[userLink, none]("put_link", "user_link", []string{"installation_id", "slack_user_id"})
	dropLink    = sql.Delete[ofUser, none]("drop_link", "user_link", []string{"installation_id", "slack_user_id"})
	listLinks   = sql.List[ofVerified, userLink]("list_links", "user_link", equal("installation_id", "verified_for_approvals"), []sql.Order{{Column: "slack_user_id"}}, maxRows)
	keepPillar  = sql.Update[userPillar, none]("keep_pillar", "user_link", []string{"installation_id", "slack_user_id"}, []string{"last_pillar"})
	keepTenant  = sql.Update[userTenant, none]("keep_tenant", "user_link", []string{"installation_id", "slack_user_id"}, []string{"dm_tenant_id"})

	getChannel   = sql.Get[ofChannel, binding]("get_channel", "channel_binding", []string{"installation_id", "channel_id"})
	listChannels = sql.List[ofInstallation, binding]("list_channels", "channel_binding", equal("installation_id"), []sql.Order{{Column: "channel_id"}}, maxRows)
	listPlaces   = sql.List[ofPillar, binding]("list_places", "channel_binding", equal("default_pillar"), []sql.Order{{Column: "installation_id"}, {Column: "channel_id"}}, 1)
	putChannel   = sql.Upsert[binding, none]("put_channel", "channel_binding", []string{"installation_id", "channel_id"})
	dropChannel  = sql.Delete[ofChannel, none]("drop_channel", "channel_binding", []string{"installation_id", "channel_id"})

	getThread = sql.Get[ofThread, thread]("get_thread", "thread_session", []string{"installation_id", "channel_id", "thread_ts"})
	putThread = sql.Upsert[thread, none]("put_thread", "thread_session", []string{"installation_id", "channel_id", "thread_ts"})
	putLine   = sql.Upsert[line, none]("put_line", "interaction_log", []string{"installation_id", "envelope_key"})
)

// Durable is what the row owns: its schema, and in kv the time of the last message of a channel.
func Durable() durable.Spec {
	return durable.Spec{KV: true, Schema: &durable.Schema{
		Version:        1,
		Migrations:     []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		PlatformTables: []string{"installation", "installation_grant", "installation_workspace", "user_link"},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{addInstall, getInstall, renewInstall, revokeInstall, listGrants, listGrantees, listOwned, listGranted, putWorkspace, listWorkspace,
			lockLinks, getLink, findAccount, putLink, dropLink, listLinks, keepPillar, keepTenant, getChannel, listChannels, listPlaces, putChannel, dropChannel, getThread, putThread, putLine}},
	}}
}

// find is a Get whose row may not be there.
func find[In, Out any](ctx context.Context, tx sql.Tx, op sql.Operation[In, Out], in In) (out Out, found bool, err error) {
	out, err = sql.Exec(ctx, tx, op, in)
	if errors.Is(err, sql.ErrNotFound) {
		return out, false, nil
	}
	return out, err == nil, err
}

// change is an operation that may change no row.
func change[In any](ctx context.Context, tx sql.Tx, op sql.Operation[In, none], in In) error {
	if _, err := sql.Exec(ctx, tx, op, in); err != nil && !errors.Is(err, sql.ErrNotFound) {
		return err
	}
	return nil
}

// tenantsOf returns the tenants that have the installation: its owner first, and who holds a grant that the
// owner approved.
func tenantsOf(ctx context.Context, tx sql.Tx, in installation) ([]string, error) {
	held, err := sql.ExecList(ctx, tx, listGrants, ofGrant{in.ID, approved})
	out := []string{in.Owner}
	for _, g := range held {
		if !slices.Contains(out, g.Tenant) {
			out = append(out, g.Tenant)
		}
	}
	return out, err
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// errForeign is a call for an installation that the tenant of the call does not have.
var errForeign = errors.New("chat-surface-slack: the tenant has no such installation")

// has reads the installation id, which the tenant of ctx has to have.
func (s *surface) has(ctx context.Context, tx sql.Tx, id string) (installation, error) {
	in, found, err := find(ctx, tx, getInstall, ofInstallation{id})
	if err != nil {
		return in, err
	}
	tenant := tenantOf(ctx)
	if tenant == "" {
		return in, tenants.ErrNoTenant
	}
	if !found || in.Revoked != nil {
		return in, errForeign
	}
	all, err := tenantsOf(ctx, tx, in)
	if err == nil && !slices.Contains(all, tenant) {
		err = errForeign
	}
	return in, err
}

// Session implements chatsurfaces.Surface.
func (s *surface) Session(ctx context.Context, at chatsurfaces.Place, person string) (*chatsurfaces.Session, error) {
	out := &chatsurfaces.Session{}
	return out, s.within(ctx, func(ctx context.Context) error {
		return s.db.InTx(ctx, func(tx sql.Tx) error {
			in, err := s.has(ctx, tx, at.Installation)
			if err != nil {
				return err
			}
			var t thread
			if talk(at) {
				if t, _, err = find(ctx, tx, getThread, ofThread{at.Installation, at.Channel, at.Thread}); err != nil {
					return err
				}
			}
			b, _, err := find(ctx, tx, getChannel, ofChannel{at.Installation, at.Channel})
			if err != nil {
				return err
			}
			var l userLink
			if direct(at.Channel) {
				if l, _, err = find(ctx, tx, getLink, ofUser{at.Installation, person}); err != nil {
					return err
				}
			}
			*out = chatsurfaces.Session{Thread: chatsurfaces.Thread{State: chatsurfaces.State(t.State), Pillar: t.Pillar, Subject: t.Incident, Run: t.Run}, Channel: b.Pillar, Last: l.Last, Installation: in.Pillar}
			return nil
		})
	})
}

// Record implements chatsurfaces.Surface. The line on a vote names its ticket, which stands before the dot
// of the reference, and what the vote was.
func (s *surface) Record(ctx context.Context, i *chatsurfaces.Interaction) error {
	l := line{ID: i.At.Installation, Key: i.Key, Kind: string(i.Kind), User: i.Person, Account: i.Subject, Verb: i.Verb, Question: i.Question, Outcome: string(i.Outcome), Received: i.Received}
	if i.Verb == "approve" || i.Verb == "deny" {
		l.Approval, _, _ = strings.Cut(i.Ref, ".")
		l.Verdict = i.Verb
	}
	return s.within(ctx, func(ctx context.Context) error {
		return s.db.InTx(ctx, func(tx sql.Tx) error { return change(ctx, tx, putLine, l) })
	})
}

// links is who the people of the workspaces are.
type links struct{ s *surface }

// person runs do for a person of an installation that the tenant has.
func (l links) person(ctx context.Context, id string, do func(context.Context, sql.Tx, installation) error) error {
	return l.s.within(ctx, func(ctx context.Context) error {
		return l.s.db.InTx(ctx, func(tx sql.Tx) error {
			in, err := l.s.has(ctx, tx, id)
			if err != nil {
				return err
			}
			return do(ctx, tx, in)
		})
	})
}

func (l links) Link(ctx context.Context, id, person string) (out *chatsurfaces.Link, err error) {
	err = l.person(ctx, id, func(ctx context.Context, tx sql.Tx, _ installation) error {
		held, found, err := find(ctx, tx, getLink, ofUser{id, person})
		if err == nil && !found {
			err = chatsurfaces.ErrNotLinked
		}
		if err != nil {
			return err
		}
		issuer, subject, _ := strings.Cut(held.Account, "#")
		out = &chatsurfaces.Link{Issuer: issuer, Subject: subject, Verified: held.Verified}
		return nil
	})
	return out, err
}

func (l links) SetLink(ctx context.Context, id, person string, v chatsurfaces.Link) error {
	if v.Issuer == "" || strings.Contains(v.Issuer, "#") || v.Subject == "" {
		return errors.New("chat-surface-slack: a link names an issuer and a subject")
	}
	return l.person(ctx, id, func(ctx context.Context, tx sql.Tx, in installation) error {
		// Lock the installation before checking the links: both rows may be absent.
		if _, err := sql.Exec(ctx, tx, lockLinks, in); err != nil {
			return err
		}
		account := v.Issuer + "#" + v.Subject
		was, _, err := find(ctx, tx, getLink, ofUser{id, person})
		if err != nil {
			return err
		}
		if was.Verified && !v.Verified {
			return chatsurfaces.ErrLinked
		}
		other, found, err := find(ctx, tx, findAccount, ofAccount{id, account})
		if err != nil {
			return err
		}
		if found && other.User != person {
			if other.Verified || !v.Verified {
				return chatsurfaces.ErrLinked
			}
			if err := change(ctx, tx, dropLink, ofUser{id, other.User}); err != nil {
				return err
			}
		}
		next := userLink{ID: id, User: person, Account: account, Method: "email", Verified: v.Verified, DM: was.DM, Last: was.Last, Linked: stored(l.s.clk.Now())}
		if v.Verified {
			next.Method = "oidc"
		}
		if err := change(ctx, tx, putLink, next); err != nil {
			return err
		}
		return l.s.audit.AppendTx(tx, audit.Record{Actor: account, Action: "chat.linked", Object: id + "/" + person, Detail: map[string]string{"method": next.Method}})
	})
}

// stored is t as the database keeps it.
func stored(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// Mail asks Slack. A bot, one who has left, a stranger and a person of another workspace have none: nobody
// links them.
func (l links) Mail(ctx context.Context, id, person string) (mail string, err error) {
	err = l.s.within(ctx, func(ctx context.Context) error {
		in, api, err := l.s.api(ctx, chatsurfaces.Place{Installation: id})
		if err != nil {
			return err
		}
		p, err := api.Person(ctx, person)
		l.s.count(ctx, "users.info", err)
		if err != nil {
			return later(err)
		}
		if ours, err := l.s.ours(ctx, in, p.Team); err != nil || !ours || !p.Known {
			return err
		}
		mail = p.Mail
		return nil
	})
	return mail, err
}

func (l links) Holds(ctx context.Context, id, team string) (is bool, err error) {
	if team == "" {
		return false, nil
	}
	err = l.s.within(ctx, func(ctx context.Context) error {
		var in installation
		if err := l.s.db.InTx(ctx, func(tx sql.Tx) (err error) { in, err = l.s.has(ctx, tx, id); return err }); err != nil {
			return err
		}
		is, err = l.s.ours(ctx, in, team)
		return err
	})
	return is, err
}
