// SPDX-License-Identifier: Apache-2.0

package issuer

import (
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// schema is version 1. Every table is one of the tenant of the handle but signing_key, whose keys
// are of the cell. jti_denylist holds rows of the reserved id platform alone, which the row mints
// for them: a denied token stays denied while its tenant is suspended and after it is purged, and
// the gateway reads the ids of all tenants at once. No table holds a secret or a token.
const schema = `CREATE TABLE bootstrap_token (
	tenant_id text NOT NULL,
	id text NOT NULL,
	token_hash bytea NOT NULL,
	expires_at timestamptz NOT NULL,
	max_uses integer NOT NULL,
	uses integer NOT NULL,
	cidr text NOT NULL,
	attributes text NOT NULL,
	created_by text NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id),
	UNIQUE (tenant_id, token_hash)
);
CREATE TABLE agent_client (
	tenant_id text NOT NULL,
	client_id text NOT NULL,
	line integer NOT NULL,
	beside boolean NOT NULL,
	status text NOT NULL,
	kind text NOT NULL,
	pods integer NOT NULL,
	secret_hash bytea NOT NULL,
	issued_at timestamptz NOT NULL,
	last_used_at timestamptz,
	next_hash bytea,
	next_issued_at timestamptz,
	next_used_at timestamptz,
	updated_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, client_id, line)
);
CREATE TABLE service_token (
	tenant_id text NOT NULL,
	jti text NOT NULL,
	name text NOT NULL,
	scopes text NOT NULL,
	status text NOT NULL,
	warned boolean NOT NULL,
	expires_at timestamptz NOT NULL,
	created_by text NOT NULL,
	updated_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, jti)
);
CREATE TABLE jti_denylist (
	tenant_id text NOT NULL,
	jti text NOT NULL,
	expires_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, jti)
);
CREATE TABLE signing_key (
	kid text NOT NULL PRIMARY KEY,
	purpose text NOT NULL,
	wrapped bytea NOT NULL,
	public_jwk text NOT NULL,
	created_at timestamptz NOT NULL,
	rendered_at timestamptz,
	published_at timestamptz,
	not_before timestamptz,
	retire_after timestamptz,
	held_until timestamptz,
	updated_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX signing_key_next ON signing_key (purpose) WHERE published_at IS NULL;`

const statusActive, statusRevoked = "active", "revoked"

type (
	none struct{}
	ofID struct {
		ID string `sql:"id"`
	}
	ofHash struct {
		Hash []byte `sql:"token_hash"`
	}
	endsBefore struct {
		Expires time.Time `sql:"expires_at"`
	}
	bootstrapRow struct {
		ID         string    `sql:"id"`
		Hash       []byte    `sql:"token_hash"`
		Expires    time.Time `sql:"expires_at"`
		MaxUses    int32     `sql:"max_uses"`
		Uses       int32     `sql:"uses"`
		CIDR       string    `sql:"cidr"`
		Attributes string    `sql:"attributes"`
		CreatedBy  string    `sql:"created_by"`
		CreatedAt  time.Time `sql:"created_at"`
	}
	spend struct {
		ID   string `sql:"id"`
		Uses int32  `sql:"uses"`
	}

	ofClient struct {
		Client string `sql:"client_id"`
	}
	lineRow struct {
		Client     string     `sql:"client_id"`
		Line       int32      `sql:"line"`
		Beside     bool       `sql:"beside"`
		Status     string     `sql:"status"`
		Kind       string     `sql:"kind"`
		Pods       int32      `sql:"pods"`
		Hash       []byte     `sql:"secret_hash"`
		Issued     time.Time  `sql:"issued_at"`
		Used       *time.Time `sql:"last_used_at"`
		NextHash   []byte     `sql:"next_hash"`
		NextIssued *time.Time `sql:"next_issued_at"`
		NextUsed   *time.Time `sql:"next_used_at"`
		Updated    time.Time  `sql:"updated_at"`
	}
	lineKey struct {
		Client string `sql:"client_id"`
		Line   int32  `sql:"line"`
	}
	touchLine struct {
		Client  string    `sql:"client_id"`
		Line    int32     `sql:"line"`
		Updated time.Time `sql:"updated_at"`
	}
	useSecret struct {
		Client string    `sql:"client_id"`
		Line   int32     `sql:"line"`
		Hash   []byte    `sql:"secret_hash"`
		Used   time.Time `sql:"last_used_at"`
	}
	useNewer struct {
		Client string    `sql:"client_id"`
		Line   int32     `sql:"line"`
		Hash   []byte    `sql:"next_hash"`
		Used   time.Time `sql:"next_used_at"`
	}

	ofJTI struct {
		JTI string `sql:"jti"`
	}
	serviceRow struct {
		JTI       string    `sql:"jti"`
		Name      string    `sql:"name"`
		Scopes    string    `sql:"scopes"`
		Status    string    `sql:"status"`
		Warned    bool      `sql:"warned"`
		Expires   time.Time `sql:"expires_at"`
		CreatedBy string    `sql:"created_by"`
		Updated   time.Time `sql:"updated_at"`
	}
	touchJTI struct {
		JTI     string    `sql:"jti"`
		Updated time.Time `sql:"updated_at"`
	}
	serviceStatus struct {
		JTI    string `sql:"jti"`
		Status string `sql:"status"`
	}
	serviceWarned struct {
		JTI    string `sql:"jti"`
		Warned bool   `sql:"warned"`
	}
	dueWarning struct {
		Status  string    `sql:"status"`
		Warned  bool      `sql:"warned"`
		Expires time.Time `sql:"expires_at"`
	}
	deniedRow struct {
		JTI     string    `sql:"jti"`
		Expires time.Time `sql:"expires_at"`
	}

	ofKid struct {
		Kid string `sql:"kid"`
	}
	keyRow struct {
		Kid         string     `sql:"kid"`
		Purpose     string     `sql:"purpose"`
		Wrapped     []byte     `sql:"wrapped"`
		Public      string     `sql:"public_jwk"`
		Created     time.Time  `sql:"created_at"`
		Rendered    *time.Time `sql:"rendered_at"`
		Published   *time.Time `sql:"published_at"`
		NotBefore   *time.Time `sql:"not_before"`
		RetireAfter *time.Time `sql:"retire_after"`
		HeldUntil   *time.Time `sql:"held_until"`
		Updated     time.Time  `sql:"updated_at"`
	}
	touchKey struct {
		Kid     string    `sql:"kid"`
		Updated time.Time `sql:"updated_at"`
	}
	keyTimes struct {
		Kid         string     `sql:"kid"`
		Rendered    *time.Time `sql:"rendered_at"`
		Published   *time.Time `sql:"published_at"`
		NotBefore   *time.Time `sql:"not_before"`
		RetireAfter *time.Time `sql:"retire_after"`
		HeldUntil   *time.Time `sql:"held_until"`
	}
)

// pageSize is how many rows one query reads of a table that has no bound.
const pageSize = 1000

// An operation of a table of a tenant reaches the rows of the transaction's tenant alone. Each
// touch takes the lock of its row and returns the row as it is under it.
var (
	addBootstrap  = sql.Insert[bootstrapRow, none]("add_bootstrap", "bootstrap_token")
	getBootstrap  = sql.Get[ofID, bootstrapRow]("get_bootstrap", "bootstrap_token", []string{"id"})
	findBootstrap = sql.Get[ofHash, bootstrapRow]("find_bootstrap", "bootstrap_token", []string{"token_hash"})
	useBootstrap  = sql.GuardedUpdate[spend, none]("use_bootstrap", "bootstrap_token", []string{"id"}, sql.Guard{Column: "uses", Bound: "max_uses"})
	dropBootstrap = sql.Delete[ofID, none]("drop_bootstrap", "bootstrap_token", []string{"id"})
	oldBootstraps = sql.List[endsBefore, ofID]("old_bootstraps", "bootstrap_token", []sql.Filter{{Column: "expires_at", Op: sql.FilterLess}}, []sql.Order{{Column: "id"}}, pageSize)

	listLines = sql.List[ofClient, lineRow]("list_lines", "agent_client", []sql.Filter{{Column: "client_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "line"}}, 2)
	lockLine  = sql.Update[touchLine, lineRow]("lock_line", "agent_client", []string{"client_id", "line"}, []string{"updated_at"})
	addLine   = sql.Insert[lineRow, none]("add_line", "agent_client")
	putLine   = sql.Upsert[lineRow, none]("put_line", "agent_client", []string{"client_id", "line"})
	dropLine  = sql.Delete[lineKey, none]("drop_line", "agent_client", []string{"client_id", "line"})
	noteUse   = sql.Update[useSecret, none]("note_use", "agent_client", []string{"client_id", "line", "secret_hash"}, []string{"last_used_at"})
	noteNewer = sql.Update[useNewer, none]("note_newer", "agent_client", []string{"client_id", "line", "next_hash"}, []string{"next_used_at"})

	addService    = sql.Insert[serviceRow, none]("add_service", "service_token")
	getService    = sql.Get[ofJTI, serviceRow]("get_service", "service_token", []string{"jti"})
	lockService   = sql.Update[touchJTI, serviceRow]("lock_service", "service_token", []string{"jti"}, []string{"updated_at"})
	denyService   = sql.Update[serviceStatus, none]("deny_service", "service_token", []string{"jti"}, []string{"status"})
	warnedService = sql.Update[serviceWarned, none]("warned_service", "service_token", []string{"jti"}, []string{"warned"})
	dropService   = sql.Delete[ofJTI, none]("drop_service", "service_token", []string{"jti"})
	dueServices   = sql.List[dueWarning, serviceRow]("due_services", "service_token", []sql.Filter{{Column: "status", Op: sql.FilterEqual}, {Column: "warned", Op: sql.FilterEqual},
		{Column: "expires_at", Op: sql.FilterLessOrEqual}}, []sql.Order{{Column: "jti"}}, pageSize)
	oldServices = sql.List[endsBefore, ofJTI]("old_services", "service_token", []sql.Filter{{Column: "expires_at", Op: sql.FilterLess}}, []sql.Order{{Column: "jti"}}, pageSize)

	addDenied  = sql.Insert[deniedRow, none]("add_denied", "jti_denylist")
	getDenied  = sql.Get[ofJTI, deniedRow]("get_denied", "jti_denylist", []string{"jti"})
	listDenied = sql.List[ofJTI, deniedRow]("list_denied", "jti_denylist", []sql.Filter{{Column: "jti", Op: sql.FilterGreater}}, []sql.Order{{Column: "jti"}}, pageSize)
	dropDenied = sql.Delete[ofJTI, none]("drop_denied", "jti_denylist", []string{"jti"})
	oldDenied  = sql.List[endsBefore, ofJTI]("old_denied", "jti_denylist", []sql.Filter{{Column: "expires_at", Op: sql.FilterLess}}, []sql.Order{{Column: "jti"}}, pageSize)

	addKey  = sql.Insert[keyRow, none]("add_key", "signing_key")
	listKey = sql.List[none, keyRow]("list_keys", "signing_key", nil, []sql.Order{{Column: "created_at", Desc: true}, {Column: "kid"}}, pageSize)
	lockKey = sql.Update[touchKey, keyRow]("lock_key", "signing_key", []string{"kid"}, []string{"updated_at"})
	putKey  = sql.Update[keyTimes, none]("put_key", "signing_key", []string{"kid"}, []string{"rendered_at", "published_at", "not_before", "retire_after", "held_until"})
	dropKey = sql.Delete[ofKid, none]("drop_key", "signing_key", []string{"kid"})
)

// Schema is what the row declares to durable.
func Schema() *durable.Schema {
	return &durable.Schema{
		Version:        1,
		Migrations:     []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		PlatformTables: []string{"signing_key"},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{addBootstrap, getBootstrap, findBootstrap, useBootstrap, dropBootstrap, oldBootstraps,
			listLines, lockLine, addLine, putLine, dropLine, noteUse, noteNewer,
			addService, getService, lockService, denyService, warnedService, dropService, dueServices, oldServices,
			addDenied, getDenied, listDenied, dropDenied, oldDenied, addKey, listKey, lockKey, putKey, dropKey}},
	}
}

// at is a time of a column that may be empty: nil is the zero time.
func at(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func column(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// client reads the rows of one agent. A line with no hash is one of a revoked agent that never
// had a secret.
func client(id string, rows []lineRow) tokens.Client {
	c := tokens.Client{ID: id}
	for _, r := range rows {
		c.Kind, c.Pods, c.Revoked = tokens.Kind(r.Kind), int(r.Pods), c.Revoked || r.Status == statusRevoked
		if len(r.Hash) == 0 {
			continue
		}
		l := tokens.Line{N: int(r.Line), Beside: r.Beside, Secret: tokens.Secret{Issued: r.Issued, Used: at(r.Used)}, Newer: tokens.Secret{Issued: at(r.NextIssued), Used: at(r.NextUsed)}}
		copy(l.Secret.Hash[:], r.Hash)
		copy(l.Newer.Hash[:], r.NextHash)
		c.Lines = append(c.Lines, l)
	}
	return c
}

// lines is client the other way round.
func lines(c tokens.Client, now time.Time) (rows []lineRow) {
	status := statusActive
	if c.Revoked {
		status = statusRevoked
	}
	for _, l := range c.Lines {
		r := lineRow{Client: c.ID, Line: int32(l.N), Beside: l.Beside, Status: status, Kind: string(c.Kind), Pods: int32(c.Pods), Updated: now,
			Hash: l.Secret.Hash[:], Issued: l.Secret.Issued, Used: column(l.Secret.Used), NextIssued: column(l.Newer.Issued), NextUsed: column(l.Newer.Used)}
		if r.NextIssued != nil {
			r.NextHash = l.Newer.Hash[:]
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 && c.Revoked {
		rows = []lineRow{{Client: c.ID, Line: 1, Status: status, Hash: []byte{}, Issued: now, Updated: now}}
	}
	return rows
}

func (r keyRow) state() tokens.SigningKey {
	return tokens.SigningKey{Kid: r.Kid, Purpose: tokens.Purpose(r.Purpose), Created: r.Created, Rendered: at(r.Rendered), Published: at(r.Published),
		NotBefore: at(r.NotBefore), RetireAfter: at(r.RetireAfter), HeldUntil: at(r.HeldUntil)}
}

func times(k tokens.SigningKey) keyTimes {
	return keyTimes{Kid: k.Kid, Rendered: column(k.Rendered), Published: column(k.Published), NotBefore: column(k.NotBefore), RetireAfter: column(k.RetireAfter), HeldUntil: column(k.HeldUntil)}
}

func states(rows []keyRow) (out []tokens.SigningKey) {
	for _, r := range rows {
		out = append(out, r.state())
	}
	return out
}
