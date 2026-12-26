// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// schema is version 1. The ids of a group and of a signal are digests, so what comes again has the
// row that it had. A token is kept as its hash, and a payload as it came. ingest_day counts what a
// tenant sent in a day, and its row is the lock that keeps two replicas inside the bound. The defaults
// of signal are for the moment in which a job holds the row of a new one and has not written it.
const schema = `CREATE TABLE ingest_token (
	tenant_id text NOT NULL,
	id text NOT NULL,
	token_hash text NOT NULL,
	name text NOT NULL,
	created_by text NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id),
	UNIQUE (tenant_id, token_hash)
);
CREATE TABLE raw_group (
	tenant_id text NOT NULL,
	id text NOT NULL,
	row_id text NOT NULL,
	name text NOT NULL,
	suffix text NOT NULL,
	family text NOT NULL,
	body_sha256 text NOT NULL,
	body bytea NOT NULL,
	received_at timestamptz NOT NULL,
	heard_at timestamptz NOT NULL,
	status text NOT NULL,
	reason text NOT NULL DEFAULT '',
	doc text NOT NULL DEFAULT '{}',
	PRIMARY KEY (tenant_id, id),
	UNIQUE (tenant_id, row_id, suffix, body_sha256)
);
CREATE INDEX raw_group_age ON raw_group (tenant_id, received_at);
CREATE INDEX raw_group_waiting ON raw_group (tenant_id, received_at) WHERE status = 'waiting';
CREATE TABLE signal (
	tenant_id text NOT NULL,
	id text NOT NULL,
	row_id text NOT NULL,
	source_id text NOT NULL DEFAULT '',
	kind text NOT NULL DEFAULT '',
	state text NOT NULL DEFAULT '',
	signal_type text NOT NULL DEFAULT '',
	correlation_key text NOT NULL DEFAULT '',
	group_id text NOT NULL DEFAULT '',
	starts_at timestamptz,
	seen_at timestamptz NOT NULL DEFAULT 'epoch',
	doc text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (tenant_id, id)
);
CREATE INDEX signal_source ON signal (tenant_id, row_id, source_id, seen_at);
CREATE TABLE tenant_map (
	tenant_id text NOT NULL,
	kind text NOT NULL,
	row_id text NOT NULL,
	version integer NOT NULL,
	doc text NOT NULL,
	created_by text NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, kind, row_id, version)
);
CREATE TABLE ingest_day (
	tenant_id text NOT NULL,
	day text NOT NULL,
	bytes bigint NOT NULL DEFAULT 0,
	bound bigint NOT NULL,
	PRIMARY KEY (tenant_id, day)
);`

// The states of a raw group.
const (
	waiting = "waiting" // for its job
	read    = "read"
	refused = "refused" // its payload is none of the family
)

type (
	none struct{}
	ofID struct {
		ID string `sql:"id"`
	}
	ofHash struct {
		Hash string `sql:"token_hash"`
	}
	tokenRow struct {
		ID        string    `sql:"id"`
		Hash      string    `sql:"token_hash"`
		Name      string    `sql:"name"`
		CreatedBy string    `sql:"created_by"`
		CreatedAt time.Time `sql:"created_at"`
	}
	groupRow struct {
		ID       string    `sql:"id"`
		Row      string    `sql:"row_id"`
		Name     string    `sql:"name"`
		Suffix   string    `sql:"suffix"`
		Family   string    `sql:"family"`
		Sum      string    `sql:"body_sha256"`
		Body     []byte    `sql:"body"`
		Received time.Time `sql:"received_at"`
		Heard    time.Time `sql:"heard_at"` // first receipt still waiting for a job to end
		Status   string    `sql:"status"`
	}
	groupHead struct {
		ID       string    `sql:"id"`
		Row      string    `sql:"row_id"`
		Family   string    `sql:"family"`
		Received time.Time `sql:"received_at"`
		Status   string    `sql:"status"`
		Doc      string    `sql:"doc"`
	}
	groupWaits struct {
		ID     string    `sql:"id"`
		Status string    `sql:"status"`
		Heard  time.Time `sql:"heard_at"`
	}
	groupRead struct {
		ID       string    `sql:"id"`
		Received time.Time `sql:"received_at"` // that the job read
		Status   string    `sql:"status"`
		Reason   string    `sql:"reason"`
		Doc      string    `sql:"doc"`
	}
	groupSays struct {
		ID  string `sql:"id"`
		Doc string `sql:"doc"`
	}
	inState struct {
		Status string    `sql:"status"`
		Since  time.Time `sql:"received_at"`
	}
	before struct {
		At time.Time `sql:"received_at"`
	}
	signalRow struct {
		ID       string     `sql:"id"`
		Row      string     `sql:"row_id"`
		SourceID string     `sql:"source_id"`
		Kind     string     `sql:"kind"`
		State    string     `sql:"state"`
		Type     string     `sql:"signal_type"`
		Key      string     `sql:"correlation_key"`
		Group    string     `sql:"group_id"`
		StartsAt *time.Time `sql:"starts_at"`
		Seen     time.Time  `sql:"seen_at"`
		Doc      string     `sql:"doc"`
	}
	ofRow struct {
		ID  string `sql:"id"`
		Row string `sql:"row_id"`
	}
	docRow struct {
		Doc string `sql:"doc"`
	}
	latest struct {
		Row      string    `sql:"row_id"`
		SourceID string    `sql:"source_id"`
		Seen     time.Time `sql:"seen_at"`
		StartsAt time.Time `sql:"starts_at"`
	}
	ofMap struct {
		Kind string `sql:"kind"`
		Row  string `sql:"row_id"`
	}
	mapRow struct {
		Kind      string    `sql:"kind"`
		Row       string    `sql:"row_id"`
		Version   int32     `sql:"version"`
		Doc       string    `sql:"doc"`
		CreatedBy string    `sql:"created_by"`
		CreatedAt time.Time `sql:"created_at"`
	}
	ofDay struct {
		Day string `sql:"day"`
	}
	dayBound struct {
		Day   string `sql:"day"`
		Bound int64  `sql:"bound"`
	}
	dayBytes struct {
		Day   string `sql:"day"`
		Bytes int64  `sql:"bytes"`
	}
)

// page is how many rows one query reads or drops of a table that has no bound.
const page = 200

var (
	addToken   = sql.Insert[tokenRow, none]("add_token", "ingest_token")
	findToken  = sql.Get[ofHash, tokenRow]("find_token", "ingest_token", []string{"token_hash"})
	dropToken  = sql.Delete[ofID, none]("drop_token", "ingest_token", []string{"id"})
	listTokens = sql.List[none, tokenRow]("list_tokens", "ingest_token", nil, []sql.Order{{Column: "name"}, {Column: "id"}}, 1000)

	putGroup   = sql.Upsert[groupRow, groupRead]("put_group", "raw_group", []string{"id"})
	headGroup  = sql.Get[ofID, groupHead]("head_group", "raw_group", []string{"id"})
	getGroup   = sql.Get[ofID, groupRow]("get_group", "raw_group", []string{"id"})
	againGroup = sql.Update[groupRow, groupWaits]("again_group", "raw_group", []string{"id"}, []string{"name", "family", "received_at"})
	waitGroup  = sql.Update[groupWaits, none]("wait_group", "raw_group", []string{"id"}, []string{"status", "heard_at"})
	endGroup   = sql.Update[groupRead, none]("end_group", "raw_group", []string{"id", "received_at"}, []string{"status", "reason", "doc"})
	sayGroup   = sql.Update[groupSays, none]("say_group", "raw_group", []string{"id"}, []string{"doc"})
	countGroup = sql.Count[inState]("count_groups", "raw_group", []sql.Filter{{Column: "status", Op: sql.FilterEqual}, {Column: "received_at", Op: sql.FilterGreater}})
	oldGroups  = sql.List[before, ofID]("old_groups", "raw_group", []sql.Filter{{Column: "received_at", Op: sql.FilterLess}}, []sql.Order{{Column: "received_at"}}, page)
	dropGroup  = sql.Delete[ofID, none]("drop_group", "raw_group", []string{"id"})

	lockSignal = sql.Upsert[ofRow, docRow]("lock_signal", "signal", []string{"id"}) // "" of a new one
	putSignal  = sql.Upsert[signalRow, none]("put_signal", "signal", []string{"id"})
	getSignal  = sql.Get[ofID, docRow]("get_signal", "signal", []string{"id"})
	lastSignal = sql.List[latest, docRow]("last_signal", "signal", []sql.Filter{{Column: "row_id", Op: sql.FilterEqual}, {Column: "source_id", Op: sql.FilterEqual}},
		[]sql.Order{{Column: "seen_at", Desc: true}, {Column: "starts_at", Desc: true}}, 1)

	addMap  = sql.Insert[mapRow, none]("add_map", "tenant_map")
	lastMap = sql.List[ofMap, mapRow]("last_map", "tenant_map", []sql.Filter{{Column: "kind", Op: sql.FilterEqual}, {Column: "row_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "version", Desc: true}}, 1)

	getDay   = sql.Get[ofDay, dayBytes]("get_day", "ingest_day", []string{"day"})
	boundDay = sql.Upsert[dayBound, none]("bound_day", "ingest_day", []string{"day"})
	spendDay = sql.GuardedUpdate[dayBytes, none]("spend_day", "ingest_day", []string{"day"}, sql.Guard{Column: "bytes", Bound: "bound"})
	oldDays  = sql.List[ofDay, ofDay]("old_days", "ingest_day", []sql.Filter{{Column: "day", Op: sql.FilterLess}}, []sql.Order{{Column: "day"}}, page)
	dropDay  = sql.Delete[ofDay, none]("drop_day", "ingest_day", []string{"day"})
)

// The job kinds of the row.
const (
	kindIngest = "ingest" // reads one raw group
	kindExpire = "expire" // drops the groups that are too old
)

// Durable is what the row owns.
func Durable() durable.Spec {
	return durable.Spec{Secrets: true,
		JobKinds: []durable.JobKind{{Name: kindIngest, Class: durable.QueueIngest}, {Name: kindExpire, Class: durable.QueueReconcile}},
		Schema: &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog: sql.Catalog{Operations: []sql.OperationDecl{addToken, findToken, dropToken, listTokens, putGroup, headGroup, getGroup, againGroup, waitGroup, endGroup, sayGroup, countGroup, oldGroups, dropGroup,
				lockSignal, putSignal, getSignal, lastSignal, addMap, lastMap, getDay, boundDay, spendDay, oldDays, dropDay}}},
	}
}

// digest is one value for each list of parts.
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// groupDoc is what a group says beside its signals, and their ids in the order of the payload.
type groupDoc struct {
	Read      bool                              `json:"read"` // once, whatever the group waits for since
	Truncated int                               `json:"truncated,omitempty"`
	Complete  bool                              `json:"complete,omitempty"`
	Snapshot  *signals.Snapshot                 `json:"snapshot,omitempty"`
	Signals   []string                          `json:"signals,omitempty"`
	Findings  map[string]*signals.FindingDetail `json:"findings,omitempty"`
}

// errNoJSON refuses a payload that says what cannot be written, now or ever, such as a time in the year
// 10000. It says nothing of the payload.
var errNoJSON = fmt.Errorf("%w: it says what cannot be stored", signals.ErrPayload)

func rowOf(s signals.Stored) (signalRow, error) {
	doc, err := json.Marshal(s)
	if err != nil {
		return signalRow{}, errNoJSON
	}
	r := signalRow{ID: s.ID, Row: s.Row, SourceID: s.SourceID, Kind: string(s.Kind), State: string(s.State), Type: s.SignalType, Key: s.Placement.Key.String(), Group: s.Group, Seen: s.Seen, Doc: string(doc)}
	if !s.StartsAt.IsZero() {
		r.StartsAt = &s.StartsAt
	}
	return r, nil
}

func (d docRow) signal() (s signals.Stored, err error) {
	err = json.Unmarshal([]byte(d.Doc), &s)
	return s, err
}

// find reads the signal id in tx, and says whether there is one.
func find(ctx context.Context, tx sql.Tx, id string) (signals.Stored, bool, error) {
	d, err := sql.Exec(ctx, tx, getSignal, ofID{id})
	if errors.Is(err, sql.ErrNotFound) {
		return signals.Stored{}, false, nil
	}
	if err != nil {
		return signals.Stored{}, false, err
	}
	s, err := d.signal()
	return s, err == nil, err
}

// known turns the absence of a row into the refusal of the definition.
func known(err error) error {
	if errors.Is(err, sql.ErrNotFound) {
		return signals.ErrUnknown
	}
	return err
}
