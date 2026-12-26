// SPDX-License-Identifier: Apache-2.0

package core

import (
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// schema is version 1. Each table is one of the tenant of the handle. agent and agent_status have
// a row for each agent, made and deleted together: the first changes with an enrolment, and the
// second holds all that a poll reads of an agent and writes. There is no table rollout, whose
// rows exist in hosted alone (ADR-068 decision 1). agent_view is what the dashboards read, of the
// tenant default alone (ADR-064, the addition on the reader login).
const schema = `CREATE TABLE agent (
	tenant_id text NOT NULL,
	id text NOT NULL,
	name text NOT NULL,
	machine_id text NOT NULL,
	kind text NOT NULL,
	status text NOT NULL,
	facts text NOT NULL,
	enrolled_at timestamptz NOT NULL,
	last_enrolled_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE INDEX agent_machine ON agent (tenant_id, machine_id, name);
CREATE TABLE agent_status (
	tenant_id text NOT NULL,
	agent_id text NOT NULL,
	state text NOT NULL,
	remote_attributes text NOT NULL,
	last_seen timestamptz,
	stopped boolean NOT NULL DEFAULT false,
	local_attributes text NOT NULL DEFAULT '{}',
	agent_version text NOT NULL DEFAULT '',
	remote_config_status text NOT NULL DEFAULT '',
	error_message text NOT NULL DEFAULT '',
	status_hash text NOT NULL DEFAULT '',
	effective_hash text NOT NULL DEFAULT '',
	served_hash text NOT NULL DEFAULT '',
	composition_key text NOT NULL DEFAULT '',
	withheld text NOT NULL DEFAULT '',
	judged_at timestamptz,
	PRIMARY KEY (tenant_id, agent_id)
);
CREATE INDEX agent_status_state ON agent_status (tenant_id, state, agent_id);
CREATE INDEX agent_status_composition ON agent_status (tenant_id, composition_key);
CREATE TABLE effective_config (
	tenant_id text NOT NULL,
	agent_id text NOT NULL,
	observed_at timestamptz NOT NULL,
	body bytea NOT NULL,
	PRIMARY KEY (tenant_id, agent_id, observed_at)
);
CREATE TABLE pipeline (
	tenant_id text NOT NULL,
	id text NOT NULL,
	kind text NOT NULL,
	matchers text NOT NULL,
	priority bigint NOT NULL,
	enabled boolean NOT NULL,
	current_revision bigint NOT NULL,
	snapshot text NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE TABLE pipeline_revision (
	tenant_id text NOT NULL,
	pipeline_id text NOT NULL,
	revision bigint NOT NULL,
	snapshot text NOT NULL,
	enabled boolean NOT NULL,
	operation text NOT NULL,
	author text NOT NULL,
	parsed bigint NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, pipeline_id, revision)
);
CREATE TABLE served_config (
	tenant_id text NOT NULL,
	composition_key text NOT NULL,
	content text NOT NULL,
	hash text NOT NULL,
	composer_version text NOT NULL,
	templates text NOT NULL,
	computed_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, composition_key)
);
CREATE VIEW agent_view WITH (security_barrier) AS SELECT a.id, a.name, a.kind, s.state, s.last_seen, s.stopped, s.agent_version, s.remote_config_status, s.error_message, s.withheld, a.enrolled_at, a.last_enrolled_at
	FROM agent a JOIN agent_status s ON s.tenant_id = a.tenant_id AND s.agent_id = a.id WHERE a.tenant_id = 'default';`

// The values of agent.status.
const active, revoked = "active", "revoked"

// The values of agent_status.state, which the sweep moves: an agent that was never judged, one
// that polls, one that fell silent, with its telemetry or without, and one that is revoked.
const isNew, polling, lapsed, deaf, ended = "new", "polling", "lapsed", "deaf", "revoked"

type (
	none struct{}
	ofID struct {
		ID string `sql:"id"`
	}
	ofAgent struct {
		Agent string `sql:"agent_id"`
	}
	ofKey struct {
		Key string `sql:"composition_key"`
	}

	agentRow struct {
		ID         string    `sql:"id"`
		Name       string    `sql:"name"`
		Machine    string    `sql:"machine_id"`
		Kind       string    `sql:"kind"`
		Status     string    `sql:"status"`
		Facts      string    `sql:"facts"`
		EnrolledAt time.Time `sql:"enrolled_at"`
		Last       time.Time `sql:"last_enrolled_at"`
	}
	sameMachine struct {
		Machine string `sql:"machine_id"`
		Name    string `sql:"name"`
		Kind    string `sql:"kind"`
		Status  string `sql:"status"`
	}
	enrolledAgain struct {
		ID    string    `sql:"id"`
		Facts string    `sql:"facts"`
		Last  time.Time `sql:"last_enrolled_at"`
	}
	enrolledAt struct {
		ID   string    `sql:"id"`
		Last time.Time `sql:"last_enrolled_at"`
	}
	named struct {
		ID   string `sql:"id"`
		Name string `sql:"name"`
	}
	inStatus struct {
		ID     string `sql:"id"`
		Status string `sql:"status"`
	}

	// status is a row of agent_status.
	status struct {
		Agent    string     `sql:"agent_id"`
		State    string     `sql:"state"`
		Remote   string     `sql:"remote_attributes"`
		LastSeen *time.Time `sql:"last_seen"`
		Stopped  bool       `sql:"stopped"`
		Local    string     `sql:"local_attributes"`
		Version  string     `sql:"agent_version"`
		Config   string     `sql:"remote_config_status"`
		Error    string     `sql:"error_message"`
		Of       string     `sql:"status_hash"` // the hash that Config is about
		Loaded   string     `sql:"effective_hash"`
		Hash     string     `sql:"served_hash"`
		Key      string     `sql:"composition_key"`
		Withheld string     `sql:"withheld"`
	}
	newStatus struct {
		Agent  string `sql:"agent_id"`
		State  string `sql:"state"`
		Remote string `sql:"remote_attributes"`
	}
	remote struct {
		Agent  string `sql:"agent_id"`
		Remote string `sql:"remote_attributes"`
	}
	heartbeat struct {
		Agent    string    `sql:"agent_id"`
		LastSeen time.Time `sql:"last_seen"`
		Stopped  bool      `sql:"stopped"`
		Local    string    `sql:"local_attributes"`
		Version  string    `sql:"agent_version"`
	}
	stop struct {
		Agent   string `sql:"agent_id"`
		Stopped bool   `sql:"stopped"`
	}
	reported struct {
		Agent  string `sql:"agent_id"`
		Config string `sql:"remote_config_status"`
		Error  string `sql:"error_message"`
		Of     string `sql:"status_hash"`
	}
	loadedNow struct {
		Agent  string `sql:"agent_id"`
		Loaded string `sql:"effective_hash"`
	}
	serving struct {
		Agent    string `sql:"agent_id"`
		Hash     string `sql:"served_hash"`
		Key      string `sql:"composition_key"`
		Withheld string `sql:"withheld"`
	}
	inState struct {
		Agent string `sql:"agent_id"`
		State string `sql:"state"`
	}
	silent struct {
		Agent    string    `sql:"agent_id"`
		State    string    `sql:"state"`
		LastSeen time.Time `sql:"last_seen"`
	}
	judged struct {
		Agent string    `sql:"agent_id"`
		At    time.Time `sql:"judged_at"`
	}

	effective struct {
		Agent string    `sql:"agent_id"`
		At    time.Time `sql:"observed_at"`
		Body  []byte    `sql:"body"`
	}
	loadedAt struct {
		Agent string    `sql:"agent_id"`
		At    time.Time `sql:"observed_at"`
	}

	head struct {
		ID       string `sql:"id"`
		Kind     string `sql:"kind"`
		Matchers string `sql:"matchers"`
		Priority int64  `sql:"priority"`
		Enabled  bool   `sql:"enabled"`
		Current  int64  `sql:"current_revision"`
		Snapshot string `sql:"snapshot"`
	}
	enabledIs struct {
		Enabled bool `sql:"enabled"`
	}
	ofRevision struct {
		Pipeline string `sql:"pipeline_id"`
		Revision int64  `sql:"revision"`
	}
	revision struct {
		Pipeline  string    `sql:"pipeline_id"`
		Revision  int64     `sql:"revision"`
		Snapshot  string    `sql:"snapshot"`
		Enabled   bool      `sql:"enabled"`
		Operation string    `sql:"operation"`
		Author    string    `sql:"author"`
		Parsed    int64     `sql:"parsed"`
		CreatedAt time.Time `sql:"created_at"`
	}

	composition struct {
		Key       string    `sql:"composition_key"`
		Content   string    `sql:"content"`
		Hash      string    `sql:"hash"`
		Composer  string    `sql:"composer_version"`
		Templates string    `sql:"templates"` // the names registered then, with spaces between
		At        time.Time `sql:"computed_at"`
	}
	composedBefore struct {
		Key string    `sql:"composition_key"`
		At  time.Time `sql:"computed_at"`
	}
)

// history is how many configurations that it loaded are kept of an agent: the newest.
const history = 20

// batch is how many rows a sweep and a publication read at once.
const batch = 500

// Every operation reaches the rows of the transaction's tenant alone, so none names one.
var (
	addAgent    = sql.Insert[agentRow, none]("add_agent", "agent")
	getAgent    = sql.Get[ofID, agentRow]("get_agent", "agent", []string{"id"})
	matchAgents = sql.List[sameMachine, agentRow]("match_agents", "agent", []sql.Filter{{Column: "machine_id", Op: sql.FilterEqual}, {Column: "name", Op: sql.FilterEqual},
		{Column: "kind", Op: sql.FilterEqual}, {Column: "status", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 2)
	listAgents  = sql.List[ofID, agentRow]("list_agents", "agent", []sql.Filter{{Column: "id", Op: sql.FilterGreater}}, []sql.Order{{Column: "id"}}, fleet.MaxPage)
	enrolAgain  = sql.Update[enrolledAgain, none]("enrol_again", "agent", []string{"id"}, []string{"facts", "last_enrolled_at"})
	touchAgent  = sql.Update[enrolledAt, none]("touch_agent", "agent", []string{"id"}, []string{"last_enrolled_at"})
	renameAgent = sql.Update[named, none]("rename_agent", "agent", []string{"id"}, []string{"name"})
	endAgent    = sql.Update[inStatus, none]("end_agent", "agent", []string{"id"}, []string{"status"})
	dropAgent   = sql.Delete[enrolledAt, none]("drop_agent", "agent", []string{"id", "last_enrolled_at"})

	addStatus    = sql.Insert[newStatus, none]("add_status", "agent_status")
	getStatus    = sql.Get[ofAgent, status]("get_status", "agent_status", []string{"agent_id"})
	listStatus   = sql.List[ofAgent, status]("list_status", "agent_status", []sql.Filter{{Column: "agent_id", Op: sql.FilterGreater}}, []sql.Order{{Column: "agent_id"}}, fleet.MaxPage)
	giveRemote   = sql.Update[remote, none]("give_remote", "agent_status", []string{"agent_id"}, []string{"remote_attributes"})
	beat         = sql.Update[heartbeat, status]("beat", "agent_status", []string{"agent_id"}, []string{"last_seen", "stopped", "local_attributes", "agent_version"})
	stopAgent    = sql.Update[stop, none]("stop_agent", "agent_status", []string{"agent_id"}, []string{"stopped"})
	putReport    = sql.Update[reported, none]("put_report", "agent_status", []string{"agent_id"}, []string{"remote_config_status", "error_message", "status_hash"})
	putLoaded    = sql.Update[loadedNow, none]("put_loaded", "agent_status", []string{"agent_id"}, []string{"effective_hash"})
	putServing   = sql.Update[serving, none]("put_serving", "agent_status", []string{"agent_id"}, []string{"served_hash", "composition_key", "withheld"})
	setState     = sql.Update[inState, none]("set_state", "agent_status", []string{"agent_id"}, []string{"state"})
	judge        = sql.Update[judged, status]("judge", "agent_status", []string{"agent_id"}, []string{"judged_at"}) // it locks the row
	dropStatus   = sql.Delete[ofAgent, none]("drop_status", "agent_status", []string{"agent_id"})
	listInState  = sql.List[inState, status]("list_in_state", "agent_status", []sql.Filter{{Column: "state", Op: sql.FilterEqual}, {Column: "agent_id", Op: sql.FilterGreater}}, []sql.Order{{Column: "agent_id"}}, batch)
	listSilent   = sql.List[silent, status]("list_silent", "agent_status", []sql.Filter{{Column: "state", Op: sql.FilterEqual}, {Column: "agent_id", Op: sql.FilterGreater}, {Column: "last_seen", Op: sql.FilterLess}}, []sql.Order{{Column: "agent_id"}}, batch)
	listHeard    = sql.List[silent, status]("list_heard", "agent_status", []sql.Filter{{Column: "state", Op: sql.FilterEqual}, {Column: "agent_id", Op: sql.FilterGreater}, {Column: "last_seen", Op: sql.FilterGreaterOrEqual}}, []sql.Order{{Column: "agent_id"}}, batch)
	countServing = sql.Count[ofKey]("count_serving", "agent_status", []sql.Filter{{Column: "composition_key", Op: sql.FilterEqual}})

	putEffective  = sql.Upsert[effective, none]("put_effective", "effective_config", []string{"agent_id", "observed_at"})
	listEffective = sql.List[ofAgent, effective]("list_effective", "effective_config", []sql.Filter{{Column: "agent_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "observed_at", Desc: true}}, history)
	listLoadedAt  = sql.List[ofAgent, loadedAt]("list_loaded_at", "effective_config", []sql.Filter{{Column: "agent_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "observed_at", Desc: true}}, history+1)
	dropEffective = sql.Delete[loadedAt, none]("drop_effective", "effective_config", []string{"agent_id", "observed_at"})

	putHead       = sql.Upsert[head, none]("put_head", "pipeline", []string{"id"})
	listHeads     = sql.List[ofID, head]("list_heads", "pipeline", []sql.Filter{{Column: "id", Op: sql.FilterGreater}}, []sql.Order{{Column: "id"}}, batch)
	listEnabled   = sql.List[enabledIs, head]("list_enabled", "pipeline", []sql.Filter{{Column: "enabled", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, fleet.MaxPipelines+1)
	getHead       = sql.Get[ofID, head]("get_head", "pipeline", []string{"id"})
	addRevision   = sql.Insert[revision, none]("add_revision", "pipeline_revision")
	getRevision   = sql.Get[ofRevision, revision]("get_revision", "pipeline_revision", []string{"pipeline_id", "revision"})
	listRevisions = sql.List[ofRevision, revision]("list_revisions", "pipeline_revision", []sql.Filter{{Column: "pipeline_id", Op: sql.FilterEqual}, {Column: "revision", Op: sql.FilterLess}}, []sql.Order{{Column: "revision", Desc: true}}, fleet.MaxRevisions)

	putComposition  = sql.Upsert[composition, none]("put_composition", "served_config", []string{"composition_key"})
	getComposition  = sql.Get[ofKey, composition]("get_composition", "served_config", []string{"composition_key"})
	listComposed    = sql.List[composedBefore, composedBefore]("list_composed", "served_config", []sql.Filter{{Column: "composition_key", Op: sql.FilterGreater}, {Column: "computed_at", Op: sql.FilterLess}}, []sql.Order{{Column: "composition_key"}}, batch)
	dropComposition = sql.Delete[ofKey, none]("drop_composition", "served_config", []string{"composition_key"})
)

// Schema is what the row declares to durable.
func Schema() *durable.Schema {
	return &durable.Schema{
		Version:    1,
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{addAgent, getAgent, matchAgents, listAgents, enrolAgain, touchAgent, renameAgent, endAgent, dropAgent,
			addStatus, getStatus, listStatus, giveRemote, beat, stopAgent, putReport, putLoaded, putServing, setState, judge, dropStatus, listInState, listSilent, listHeard, countServing,
			putEffective, listEffective, listLoadedAt, dropEffective, putHead, listHeads, listEnabled, getHead, addRevision, getRevision, listRevisions,
			putComposition, getComposition, listComposed, dropComposition}},
	}
}
