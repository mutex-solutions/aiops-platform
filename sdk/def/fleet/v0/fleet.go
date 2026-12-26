// SPDX-License-Identifier: Apache-2.0

// Package fleet is the inventory of the agents of a tenant and the configuration that they are
// served (00-decisions.md:239; 04-c3-agent-fleet-gateway.md section 3). An enrolment gives an
// agent its id, each poll of the agent is its heartbeat and gets the composition of the published
// features documents that select it, and a sweep says which agents fell silent. The tenant is
// that of the handle in the context and never an argument, so a caller that verified the token of
// an agent reaches the rows of its tenant alone.
//
// Who may be that agent is not decided here: the secrets and the tokens are of the definition
// tokens, and a caller of Serve, Started or Stopped has verified that the token is of the
// agent that it names (04 section 3.1, "agentapi").
package fleet

import (
	"context"
	"errors"
	"time"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the fleet key, class `-` (open) on both sides, at major 0.
var Key = kernel.NewKey[Fleet]("fleet", 0)

// Errors of the fleet definition. A call with no tenant handle is tenants.ErrNoTenant, a
// document that the templates refuse is fleettemplates.ErrDocument, and a call after the release
// of the provider matches kernel.ErrInactive.
var (
	// ErrInvalid refuses a call that no provider takes.
	ErrInvalid = errors.New("fleet: invalid call")
	// ErrNotFound reports an agent that the tenant does not have, and ErrNoRevision a pipeline,
	// or a revision of it.
	ErrNotFound   = errors.New("fleet: no such agent")
	ErrNoRevision = errors.New("fleet: no such revision")
	// ErrRevoked reports a call for an agent that is revoked.
	ErrRevoked = errors.New("fleet: the agent is revoked")
	// ErrRefused refuses a revision with which an agent in use would get no configuration.
	ErrRefused = errors.New("fleet: the revision does not compose for every agent that it reaches")
)

// PollInterval is how often an agent asks for its configuration, which its local configuration
// fixes (04 section 2.1). An agent that was not heard for InactiveAfter is inactive.
const (
	PollInterval  = time.Minute
	InactiveAfter = 3 * PollInterval
)

// Bounds of what a call may hold.
const (
	MaxText       = 1024    // the bytes of one name, fact, attribute or message
	MaxAttributes = 64      // of one agent
	MaxEffective  = 8 << 20 // the bytes of one effective configuration
	MaxPipelines  = 100     // the enabled pipelines of a tenant
	MaxPage       = 1000    // the agents of one page
	MaxRevisions  = 100     // the revisions of one page
)

// The topics of the events, each written in the transaction of what it reports (04 section 3.5).
// Their payload is a Notice.
const (
	Enrolled     = "agent.enrolled"        // detail kind, matched, token
	ReEnrolled   = "agent.re_enrolled"     // beside Enrolled, for a match that polled a moment ago (ADR-025 decision 10); detail address, token
	Revoked      = "agent.revoked"         //
	Removed      = "agent.removed"         // an enrolment that was cut off and never got a client (ADR-068 decision 5)
	Applied      = "agent_config.applied"  // detail hash
	Failed       = "agent_config.failed"   // detail hash, error
	Withheld     = "agent_config.withheld" // nothing composes for the agent, which keeps what it runs; detail error
	Reduced      = "agent_config.reduced"  // templates that a composition had are registered no more; the object is the new key, detail templates
	Lapsed       = "agent.lapsed"
	Recovered    = "agent.recovered"
	Deaf         = "agent.deaf"         // it polls no more and its telemetry still arrives; it lapses once that ends
	RevisionMade = "revision.published" // the object is the pipeline, detail revision and, for a restore, restored
)

// Notice is the payload of an event, as JSON: the id of what it is about, an agent where the
// topic does not say otherwise, and strings that tell more.
type Notice struct {
	Object string            `json:"object"`
	Detail map[string]string `json:"detail,omitempty"`
}

// Kind says what one enrolment serves.
type Kind string

// The kinds.
const (
	Host    Kind = "host"
	Cluster Kind = "cluster" // every collector pod of one cluster
)

// EnrolFacts is what an enrolment says of the machine or the cluster, and of itself.
type EnrolFacts struct {
	Kind        Kind   `json:"kind"`
	Hostname    string `json:"hostname,omitempty"`
	MachineID   string `json:"machineId,omitempty"` // an alias, never a key
	OS          string `json:"os,omitempty"`
	Arch        string `json:"arch,omitempty"`
	Distro      string `json:"distro,omitempty"`
	Kernel      string `json:"kernel,omitempty"`
	ClusterName string `json:"clusterName,omitempty"` // of a cluster, where it is the name of the agent
	PodCount    int    `json:"podCount,omitempty"`

	// Attributes are those that the server gives the agent, such as those of its bootstrap
	// token: they become its remote attributes. What the installer was told the agent reports
	// itself, with each poll.
	Attributes map[string]string `json:"-"`
	// New asks for a new agent whatever matches: the caller found that no secret can be added to
	// the one that does (ADR-001 decision 5).
	New bool `json:"-"`
	// Address is what the gateway saw, and Token the id of the bootstrap token, never the token.
	Address string `json:"-"`
	Token   string `json:"-"`
}

// Enrolment is the answer of Enrol.
type Enrolment struct {
	AgentID string // <tenant>.<uuid>, the value of the label fleet_collector_id
	Matched bool   // it is an agent that was there
}

// ServeRequest is one poll. A nil field was not sent, which means unchanged and never cleared.
type ServeRequest struct {
	AgentID         string
	Hash            string            // the last hash that the agent was answered; "" after its start
	LocalAttributes map[string]string // what it reports of itself, all of them
	Status          *ConfigStatus     // with nil a later Hash has the outcome that was told last
	EffectiveConfig []byte            // what it loaded
}

// ConfigStatus says how the agent took a configuration.
type ConfigStatus struct {
	State ConfigState
	Error string
}

// ConfigState is the state of a configuration at the agent.
type ConfigState string

// The states of the protocol.
const (
	ConfigUnset    ConfigState = "UNSET"
	ConfigApplied  ConfigState = "APPLIED"
	ConfigApplying ConfigState = "APPLYING"
	ConfigFailed   ConfigState = "FAILED"
)

// Served is the answer to a poll: that the agent has the configuration already, or the whole of
// it. Both are empty, and NotModified false, where there is nothing to serve.
type Served struct {
	NotModified bool
	Hash        string // the hex SHA-256 of Content
	Content     string
}

// Agent is one row of the inventory.
type Agent struct {
	ID         string
	Entity     entity.Ref // host:agent/<ID>, or cluster:<Name>
	Name       string     // of the host, as the agent reports it, or of the cluster
	Facts      EnrolFacts // of its last enrolment
	Revoked    bool
	EnrolledAt time.Time

	RemoteAttributes map[string]string // given by the server; they win over what the agent reports
	LocalAttributes  map[string]string // reported at the last contact
	Version          string
	LastSeen         time.Time // zero for one that was never heard
	Inactive         bool      // not heard for InactiveAfter, or never

	Config     ConfigStatus // as last reported
	ServedHash string
	Withheld   string // why nothing composes for it now, "" while something does
}

// Effective is one configuration that an agent loaded.
type Effective struct {
	At   time.Time
	Body []byte
}

// AgentQuery asks for one agent, or for a page of them in the order of their ids.
type AgentQuery struct {
	ID    string
	After string // the last id of the page before
	Limit int    // 0 for 100, at most MaxPage
}

// Pipeline is a features document to publish. Its id is the name in the document.
type Pipeline struct {
	Document []byte // JSON
	Disabled bool   // it stays, and selects no agent
}

// Revision is one published form of a pipeline. Revisions are only added.
type Revision struct {
	Pipeline string
	Number   int
	Document fleettemplates.Document // with every default
	Disabled bool
	Author   string // the subject that published it
	At       time.Time
	Parsed   int // the compositions that were made and parsed for it
	// Operation is what made it: Created, Updated or Restored.
	Operation string
}

// The operations that make a revision.
const (
	Created  = "create"
	Updated  = "update"
	Restored = "restore"
)

// Probe is what a sweep asks others about one agent. A nil function has no answer.
type Probe struct {
	// Arriving reports whether telemetry of the agent itself arrived in the last minutes. With
	// no answer, and with an error, an agent that fell silent has lapsed.
	Arriving func(ctx context.Context, agentID string) (bool, error)
	// HasClient reports whether the agent has a client in auth. With no answer, and with an
	// error, no agent is removed.
	HasClient func(ctx context.Context, agentID string) (bool, error)
}

// SweepReport counts what a sweep did.
type SweepReport struct{ Lapsed, Deaf, Recovered, Removed, Compositions int }

// Fleet is what Key serves.
type Fleet interface {
	// Enrol gives the id of the agent for f, and enrols it. A host whose machine id and name are
	// those of exactly one active host of the tenant keeps its id, also while that one polls;
	// every other enrolment is a new agent, also where the machine id or the name is empty or
	// where several match (ADR-025 decisions 9 to 11). Nothing is refused over a duplicate. A
	// repeated call after a crash of the caller gives the same agent where such a match exists. Of
	// an agent that was there nothing changes yet but the time of its last enrolment, for which a
	// sweep leaves it: the caller may find that it has no secret for one more machine, and calls
	// Confirm where it has.
	Enrol(ctx context.Context, f EnrolFacts) (Enrolment, error)
	// Confirm completes the enrolment of an agent that Enrol matched, once there is a secret for
	// it: it gets the facts of f and, over those that it has, its attributes, and that it was
	// enrolled is told, with ReEnrolled where it polled a moment ago. It fails as Serve does.
	Confirm(ctx context.Context, agentID string, f EnrolFacts) error
	// Serve is the heartbeat of the agent and its question for a configuration. It keeps what
	// the request reports and answers the composition of the enabled pipelines that select the
	// agent. An agent for which nothing composes keeps what it runs: it is told that nothing
	// changed or, after its start, gets again what it was served last. ErrNotFound and
	// ErrRevoked are for an agent that has no row or was revoked. With no database it is an
	// error, on which an agent goes on as it runs.
	Serve(ctx context.Context, r ServeRequest) (Served, error)
	// Started keeps the name and the attributes of an agent that starts, which the protocol
	// calls its registration. For a call with a tenant, an agent id and a live provider it is
	// never an error, since an agent whose registration fails polls no more: a write that the
	// database does not take is held in memory and made later, and one for an agent that has no
	// row or is revoked is dropped.
	Started(ctx context.Context, agentID, name string, attrs map[string]string) error
	// Stopped says that the agent stops. It stays in the inventory, and a sweep takes its
	// silence for a stop. It fails as Started does.
	Stopped(ctx context.Context, agentID string) error
	// Agents returns the agents that q asks for, the revoked ones too; none for an unknown id.
	Agents(ctx context.Context, q AgentQuery) ([]Agent, error)
	// EffectiveConfigs returns what the agent loaded, the newest first. A provider keeps the last
	// ones, 20 at least.
	EffectiveConfigs(ctx context.Context, agentID string, limit int) ([]Effective, error)
	// Revoke ends the agent for good; again it is nothing. Its secrets are for tokens to end.
	Revoke(ctx context.Context, agentID string) error
	// PutPipeline publishes p as the next revision of its pipeline, current at once, after it
	// composed for every configuration in use that p changes: ErrRefused where one fails. With
	// validateOnly it does all but the writing. A document that is published already as it stands
	// makes no revision, and its current one is returned.
	PutPipeline(ctx context.Context, p Pipeline, validateOnly bool) (Revision, error)
	// Pipelines returns the current revision of each pipeline, by name.
	Pipelines(ctx context.Context) ([]Revision, error)
	// Revisions returns the revisions of a pipeline below the number before, 0 for all of them, the
	// newest first and at most limit, from 1 to MaxRevisions. ErrNoRevision for a pipeline that was
	// never published.
	Revisions(ctx context.Context, pipeline string, before, limit int) ([]Revision, error)
	// Restore publishes the revision number of a pipeline again, with what it said of Disabled, as
	// PutPipeline publishes a document: it is checked as if it were new and gets the next number, or
	// is none where it is what the pipeline has now.
	Restore(ctx context.Context, pipeline string, number int, validateOnly bool) (Revision, error)
	// Sweep reports each agent that fell silent, or was heard again, since the sweep before, and
	// removes what nobody uses: compositions of no agent, and an agent that after a day has
	// neither been heard nor got a client.
	Sweep(ctx context.Context, p Probe) (SweepReport, error)
}
