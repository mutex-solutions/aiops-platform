// SPDX-License-Identifier: Apache-2.0

package directory

import (
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// schema is version 1. Each table is one of the tenant of the handle. The three before
// the last two hold rows of the reserved id platform alone, which the row mints for them (ADR-065
// decision 3): they are what a caller with no handle asks for. The last two have rows of it beside
// those of the tenants: write_turn holds one row, whose lock is the turn of a writer, and named_admin
// each administrator that the config named, bound since or not.
const schema = `CREATE TABLE tenant (
	tenant_id text NOT NULL PRIMARY KEY,
	plan text NOT NULL,
	status text NOT NULL,
	cohort text NOT NULL,
	pool text NOT NULL,
	cell text NOT NULL,
	created_at timestamptz NOT NULL
);
CREATE TABLE tenant_limits (
	tenant_id text NOT NULL,
	version bigint NOT NULL,
	doc text NOT NULL,
	PRIMARY KEY (tenant_id, version)
);
CREATE TABLE tenant_binding (
	tenant_id text NOT NULL,
	subject text NOT NULL,
	role text NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, subject, role)
);
CREATE TABLE profile_overlay (
	tenant_id text NOT NULL,
	row_id text NOT NULL,
	enabled boolean NOT NULL,
	PRIMARY KEY (tenant_id, row_id)
);
CREATE TABLE tenant_index (
	tenant_id text NOT NULL,
	id text NOT NULL,
	status text NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE TABLE tenant_tombstone (
	tenant_id text NOT NULL,
	id text NOT NULL,
	purged_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE TABLE platform_user (
	tenant_id text NOT NULL,
	subject text NOT NULL,
	role text NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, subject, role)
);
CREATE TABLE write_turn (
	tenant_id text NOT NULL,
	name text NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, name)
);
CREATE TABLE named_admin (
	tenant_id text NOT NULL,
	subject text NOT NULL,
	role text NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, subject, role)
);`

// members is version 2: what the token of a person said last of the groups that the config maps, and the roles that
// they gave, each a JSON list (ADR-071 decision 6). It has rows of the tenants alone.
const members = `CREATE TABLE group_member (
	tenant_id text NOT NULL,
	subject text NOT NULL,
	groups text NOT NULL,
	roles text NOT NULL,
	seen_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, subject)
);`

type (
	none   struct{}
	record struct {
		Plan   string `sql:"plan"`
		Status string `sql:"status"`
		Cohort string `sql:"cohort"`
		Pool   string `sql:"pool"`
		Cell   string `sql:"cell"`
	}
	made struct {
		Plan      string    `sql:"plan"`
		Status    string    `sql:"status"`
		Cohort    string    `sql:"cohort"`
		Pool      string    `sql:"pool"`
		Cell      string    `sql:"cell"`
		CreatedAt time.Time `sql:"created_at"`
	}
	inStatus struct {
		Status string `sql:"status"`
	}
	limitsRow struct {
		Version int64  `sql:"version"`
		Doc     string `sql:"doc"`
	}
	ofVersion struct {
		Version int64 `sql:"version"`
	}
	ofSubject struct {
		Subject string `sql:"subject"`
	}
	// grant is a binding, or a platform user in the table of those.
	grant struct {
		Subject string `sql:"subject"`
		Role    string `sql:"role"`
	}
	granted struct {
		Subject   string    `sql:"subject"`
		Role      string    `sql:"role"`
		CreatedAt time.Time `sql:"created_at"`
	}
	member struct {
		Subject string    `sql:"subject"`
		Groups  string    `sql:"groups"`
		Roles   string    `sql:"roles"`
		SeenAt  time.Time `sql:"seen_at"`
	}
	ofRow struct {
		Row string `sql:"row_id"`
	}
	overlay struct {
		Row     string `sql:"row_id"`
		Enabled bool   `sql:"enabled"`
	}
	ofID struct {
		ID string `sql:"id"`
	}
	listed struct {
		ID     string `sql:"id"`
		Status string `sql:"status"`
	}
	turnOf struct {
		Name string `sql:"name"`
	}
	turn struct {
		Name string    `sql:"name"`
		At   time.Time `sql:"at"`
	}
)

// pageSize is how many ids of tenants one query reads, and grantsMax how many bindings a tenant
// may have, and platform users the platform: what has more is an error, and no short answer.
const pageSize, grantsMax = 1000, 10_000

// turnName is the name of the one row of write_turn.
const turnName = "write"

// Every operation reaches the rows of the transaction's tenant alone, so none names one.
var (
	putTurn  = sql.Upsert[turn, none]("put_turn", "write_turn", []string{"name"})
	dropTurn = sql.Delete[turnOf, none]("drop_turn", "write_turn", []string{"name"})

	getTenant  = sql.List[none, record]("get_tenant", "tenant", nil, []sql.Order{{Column: "status"}}, 1)
	addTenant  = sql.Insert[made, none]("add_tenant", "tenant")
	dropTenant = sql.Delete[inStatus, none]("drop_tenant", "tenant", []string{"status"})

	// getLimits reads the current version, and behind it the ones before.
	getLimits  = sql.List[none, limitsRow]("get_limits", "tenant_limits", nil, []sql.Order{{Column: "version", Desc: true}}, 100)
	addLimits  = sql.Insert[limitsRow, none]("add_limits", "tenant_limits")
	dropLimits = sql.Delete[ofVersion, none]("drop_limits", "tenant_limits", []string{"version"})

	getBinding   = sql.Get[grant, grant]("get_binding", "tenant_binding", []string{"subject", "role"})
	putBinding   = sql.Upsert[granted, none]("put_binding", "tenant_binding", []string{"subject", "role"})
	dropBinding  = sql.Delete[grant, none]("drop_binding", "tenant_binding", []string{"subject", "role"})
	listBindings = sql.List[none, grant]("list_bindings", "tenant_binding", nil, []sql.Order{{Column: "subject"}, {Column: "role"}}, grantsMax+1)
	rolesOf      = sql.List[ofSubject, grant]("roles_of", "tenant_binding", []sql.Filter{{Column: "subject", Op: sql.FilterEqual}}, []sql.Order{{Column: "role"}}, grantsMax+1)

	getMember   = sql.Get[ofSubject, member]("get_member", "group_member", []string{"subject"})
	putMember   = sql.Upsert[member, none]("put_member", "group_member", []string{"subject"})
	dropMember  = sql.Delete[ofSubject, none]("drop_member", "group_member", []string{"subject"})
	listMembers = sql.List[none, ofSubject]("list_members", "group_member", nil, []sql.Order{{Column: "subject"}}, pageSize)

	getOverlay = sql.Get[ofRow, overlay]("get_overlay", "profile_overlay", []string{"row_id"})

	getIndex  = sql.Get[ofID, listed]("get_index", "tenant_index", []string{"id"})
	addIndex  = sql.Insert[listed, none]("add_index", "tenant_index")
	dropIndex = sql.Delete[ofID, none]("drop_index", "tenant_index", []string{"id"})
	listIndex = sql.List[ofID, listed]("list_index", "tenant_index", []sql.Filter{{Column: "id", Op: sql.FilterGreater}}, []sql.Order{{Column: "id"}}, pageSize)

	getTombstone = sql.Get[ofID, ofID]("get_tombstone", "tenant_tombstone", []string{"id"})

	getUser   = sql.Get[grant, grant]("get_user", "platform_user", []string{"subject", "role"})
	putUser   = sql.Upsert[granted, none]("put_user", "platform_user", []string{"subject", "role"})
	dropUser  = sql.Delete[grant, none]("drop_user", "platform_user", []string{"subject", "role"})
	listUsers = sql.List[none, grant]("list_users", "platform_user", nil, []sql.Order{{Column: "subject"}, {Column: "role"}}, grantsMax+1)
	usersOf   = sql.List[ofSubject, grant]("users_of", "platform_user", []sql.Filter{{Column: "subject", Op: sql.FilterEqual}}, []sql.Order{{Column: "role"}}, grantsMax+1)

	getNamed  = sql.Get[grant, grant]("get_named", "named_admin", []string{"subject", "role"})
	addNamed  = sql.Insert[granted, none]("add_named", "named_admin")
	dropNamed = sql.Delete[grant, none]("drop_named", "named_admin", []string{"subject", "role"})
	listNamed = sql.List[none, grant]("list_named", "named_admin", nil, []sql.Order{{Column: "subject"}, {Column: "role"}}, grantsMax+1)
)

// Schema is what the row declares to durable.
func Schema() *durable.Schema {
	return &durable.Schema{
		Version:    2,
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}, {Version: 2, Kind: durable.MigrationExpand, SQL: members}},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{putTurn, dropTurn, getTenant, addTenant, dropTenant, getLimits, addLimits, dropLimits,
			getBinding, putBinding, dropBinding, listBindings, rolesOf, getMember, putMember, dropMember, listMembers, getOverlay, getIndex, addIndex, dropIndex, listIndex,
			getTombstone, getUser, putUser, dropUser, listUsers, usersOf, getNamed, addNamed, dropNamed, listNamed}},
	}
}
