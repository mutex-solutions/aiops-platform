// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the operations key: consumer-bound, class C, at major 0, so the release
// manifest lists the rows that may call it, the command rows and from S6a the plugin
// manager, and no contributed tool can wrap it (ADR-061 decision 15).
var Key = kernel.NewKey[Operations]("operations", 0, kernel.ConsumerBound())

// The errors of every provider, matched with errors.Is. Once the provider is
// released, every method returns an error that matches kernel.ErrInactive
// (07-c4-plugin-sdk.md:520).
var (
	// ErrUsage is a request that cannot run as asked: a method that needs a home
	// without one ($AIOPS_HOME unset or empty), a path that is not absolute, a name that
	// is not that of a profile, or a key password that the environment does not set. Its text names what is missing, and
	// aiopsctl answers it as a usage error (ADR-061 decisions 10 and 17).
	ErrUsage = errors.New("operations: usage")
	// ErrRefused is a request that the rules refuse: a form of trust add that ADR-020
	// decisions 5 and 6 do not allow, a key file of another kind, a key pair that
	// exists, a signature that no trusted key verifies, a profile that the binary does
	// not ship. A refused method writes nothing, but Start: a refusal of its run phase
	// keeps the pair, the pin, the line of the endpoint table and the label that its write
	// phase wrote (ADR-061 decision 45). A Purge writes no file of the home either way.
	ErrRefused = errors.New("operations: refused")
	// ErrLayer is a change that the site layer or a --patch file overrides. It matches
	// ErrRefused: nothing is written, and the text names the row and the layer (ADR-073 decision 21).
	ErrLayer = fmt.Errorf("%w: a later layer controls the row", ErrRefused)
	// ErrNotAdded refuses a write of a person to a row that the site did not add, and ErrTwoPeople one that takes
	// two people: a row whose plugin registers identities or chatSurfaces (added at 0.10; ADR-073 decision 13).
	ErrNotAdded  = fmt.Errorf("%w: the site did not add this row", ErrRefused)
	ErrTwoPeople = fmt.Errorf("%w: this takes two people", ErrRefused)
	// ErrChanged refuses settings that were made from others than those that stand there now (added at 0.11).
	ErrChanged = fmt.Errorf("%w: somebody changed these settings meanwhile", ErrRefused)
	// ErrUnreachable is a registry that does not answer, that does not have the artifact, or that the server may
	// not reach (added at 0.10). Its text is for the log: a page says one of a few sentences (ADR-073 decision 6).
	ErrUnreachable = fmt.Errorf("%w: the registry does not give it", ErrRefused)
	// ErrLocked is a write that did not get the write lock of the home within its
	// bound; its text names the holder from the record in write.lock (ADR-061
	// decision 19).
	ErrLocked = errors.New("operations: write.lock is held by another writer")
	// ErrRebuildRequired is an install of in-process code that every clause of its
	// entry point passed, into a home whose distribution lacks its module: nothing is
	// written, and the Change holds the dist.yaml lines (08:397; ADR-060 decision 23).
	ErrRebuildRequired = errors.New("operations: rebuild-required")
	// ErrSubmission is a write whose submission did not show the change: a final result
	// other than passed, a pass that a later layer overrides, an error line, no final
	// result, or a process that did not answer. The Change says what is kept or
	// restored, and aiopsctl exits 1 (ADR-061 decision 17).
	ErrSubmission = errors.New("operations: the submission does not show the change")
	// ErrNotStopped is a Disable or a Remove of remote code that kept its change and did
	// not stop the unit: Change.Unit says why, and the command that stops it (added at
	// 0.5; ADR-061 decision 49).
	ErrNotStopped = errors.New("operations: the unit is not stopped")
	// ErrNotRestarted is a RenewKernel that kept the new pair of the kernel and did not
	// restart a unit that ran: Renewed.Units says which, why, and the command that
	// restarts it (added at 0.5; ADR-061 decisions 70 and 73).
	ErrNotRestarted = errors.New("operations: a unit is not restarted")
	// ErrNotPurged is a Purge with no confirmed end: it was sent, and the answer was lost,
	// did not come within Wait or is an error that is no refusal. A part may be purged, and
	// the same Purge finishes it (added at 0.7; ADR-061 decision 86).
	ErrNotPurged = errors.New("operations: the purge is not confirmed")
)

// The names of the environment that the library reads through Caller.Env only.
const (
	HomeVar        = "AIOPS_HOME"         // the home, which a command row passes as a request's Home
	KeyPasswordVar = "AIOPS_KEY_PASSWORD" // the password of a private key, which may be empty (ADR-020 decision 4)
)

// Mounts are the directories of a home that the plugin manager writes, beside run/ and the file
// write.lock. A kernel in a container needs a read-write mount of each, over a home that it has
// read-only: nothing it does writes the home itself (added at 0.8; ADR-067 decision 2).
var Mounts = []string{"profiles", "bundles", "content", "verified", "remote", "snapshot", "index"}

// Release in Home.Distributions is the default release root, whose key the release
// binary carries (ADR-020 decision 13).
const Release = "release"

// Caller is embedded in every request.
type Caller struct {
	// Env looks up a variable of the invocation's environment, the only way the
	// library reads it (ADR-061 decision 17); nil reads nothing.
	Env func(name string) (string, bool)
	// Progress takes the progress lines, stderr in aiopsctl; nil drops them.
	Progress io.Writer
	// Dial connects to a registry and to an index (added at 0.8): a row of the kernel hands its
	// dialer over (ADR-067 decision 4), and what it dials takes no proxy. nil, as in aiopsctl,
	// dials as the process of the caller does.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Registries are the server's registry authorities and credential files (added at 0.10).
	// A non-nil list, even empty, requires Dial and uses no credentials from the environment.
	Registries []Registry
	// Reload is the queue of this process, which a row of the process that runs the profile hands
	// over, as it does its dialer (added at 0.8; ADR-067 decision 2). The library then opens no
	// connection: Enable, Disable, Install and Remove submit there, Told gets each result with an
	// id that is not final, Purge asks Purger, and no unit is stopped and no directory labelled,
	// which only aiopsctl can do on the host (decision 5).
	Reload reload.Reload
	Told   func(wire.Result)
	Purger Purger
	// Actor is who asked, as the row that hands Reload over has checked it, for the audit chain
	// (added at 0.8; ADR-066 decision 17). With no Reload it is not read: the process that runs the
	// profile names who its verifiers let in.
	Actor string
	// AcceptLoss names the definitions whose rows the caller accepts to lose where Install, Enable,
	// Disable, Remove or the candidate of Render takes their provider away (added at 0.8).
	AcceptLoss []string
	// Patches are the absolute paths of the running process's --patch files, in order, from the
	// row that hands over Reload. They apply only to the profile of the request; aiopsctl leaves
	// them empty (ADR-073 decision 21).
	Patches []string
	// Trust is the absolute path to the site's read-only trust.yaml, or "" for the home's.
	Trust string
	// Stage, where it is not nil, hears each stage of a change as it is reached: the Stage constants (added at
	// 0.10; ADR-073 decision 10).
	Stage func(stage string)
	// Person is a person who came through the manager, and not the operator of the site on the host: such a
	// caller writes the rows of what the site added and of nothing else, but may switch off a row that blocks,
	// and does not switch on a row that says who a person is (added at 0.10; ADR-073 decision 13).
	Person bool
}

// Registry names an OCI registry authority and its absolute config.json path, or "" for no credential.
type Registry struct {
	Host        string `json:"host"`
	Credentials string `json:"credentials"`
}

// Purger drops what scope stored for the tenant of the site, once the external namespaces that the
// operator cleared by hand are recorded, and answers as the route of a purge does (added at 0.8;
// ADR-042 decisions 11 and 12).
type Purger func(ctx context.Context, scope string, cleared []string) (*wire.Purged, *wire.Error)

// HomeRequest asks what a home holds. Every path of a request is absolute.
type HomeRequest struct {
	Caller
	Home        string
	Profile     string // the profile whose bundles, departures and lock Home reports; "" for none
	IndexesOnly bool   // read only the operator's trust file for the server's dial policy (added at 0.10)
}

// Home is what a home holds, as its files are read without the lock (ADR-061
// decision 19). A home that does not exist reads empty, with the default root.
type Home struct {
	Profiles      []string // the profiles of the home, each a profiles/<p>/profile.yaml, sorted
	Signers       []Signer // signers of trust.yaml, in file order
	Distributions []string // key ids of distributions, Release among them; [Release] when the field is absent
	AllowUnsigned []string
	Indexes       []Index  // indexes of trust.yaml, in file order (added at 0.8)
	Records       []Record // the records under verified/, by digest
	Current       string   // verified/current: the digest of the distribution that dist use verified last
	Image         string   // image.yaml: the image that dist use verified last, by digest
	Snapshot      bool     // whether an interrupted write left its snapshot (ADR-061 decision 17)
	// For the profile of the request: its bundle list, the enabled departures of its
	// profile layer by row id, and the entries of its plugins.lock (ADR-047 decision 8).
	Bundles []string
	Enabled map[string]bool
	Locked  []Locked
	// Remote is what the home holds of remote code (added at 0.5; ADR-061 decisions 46
	// and 70), which the suite reads in place of the files (decision 18).
	Remote Remote
}

// Remote is what a home holds of remote code: the SHA-256 fingerprint of the kernel's
// certificate in remote/kernel/, "" for none, and by installed remote plugin id what the
// home holds of its unit, its endpoint and its credential; nil for none.
type Remote struct {
	Kernel string
	IDs    map[string]RemoteID
}

// RemoteID is what a home holds of one remote plugin id: whether remote/units/<id>/
// holds its unit files, its line of the endpoint table, "" for none, and the SHA-256
// fingerprint of the certificate that its pin holds, "" for none.
type RemoteID struct {
	Unit          bool
	Endpoint, Pin string
}

// Locked is one entry of plugins.lock: a plugin id, the digest of its artifact and
// the digest of its content layer, "" for none. In-process code has no entry.
type Locked struct {
	ID      string `json:"id"`
	Digest  string `json:"digest"`
	Content string `json:"content,omitempty"`
}

// Signer is one entry of signers of trust.yaml, its key by id (ADR-020 decisions 4
// to 7).
type Signer struct {
	KeyID                 string
	IDs, Runtimes, Signed []string
}

// Record is one record under verified/ (ADR-020 decision 10). ID is empty for a
// distribution. Index names the index that the spec of the install came through, "" for none
// (added at 0.8; ADR-067 decision 19).
type Record struct {
	Digest, Kind, Signer, ID string
	Index                    string
}

// RenderRequest is profile render and profile verify: a request of the launcher's
// toolbox, with the caller. Its Home is "" for none, and then the shipped profiles are
// composed alone (ADR-061 decision 25).
type RenderRequest struct {
	Caller
	launch.RenderRequest
}

// ProfileRequest names a profile of a home: profile init and profile sanitize. A
// profile is a name, not a path.
type ProfileRequest struct {
	Caller
	Home, Profile string
}

// TrustRequest is trust add (ADR-020 decisions 5 and 6). With IDs it appends a
// signer limited to those id patterns, each <owner>/<name> or <owner>/*, of an owner
// other than aiops and contrib, and to Runtimes, inproc or remote, none covering packs
// only, trusted for the keys and hooks of Signed. With Distribution it appends a
// distribution root, and writes the default root first when it creates the field
// (ADR-020 decision 13). One of the two forms, not both.
type TrustRequest struct {
	Caller
	Home, KeyFile         string
	IDs, Runtimes, Signed []string
	Distribution          bool
}

// KeyRequest is key generate: the key pair <Prefix>.key and <Prefix>.pub in the format
// of the release pipeline's signing tool, the private key encrypted with the password
// of KeyPasswordVar (ADR-020 decisions 4 and 21). It refuses a prefix whose files
// exist.
type KeyRequest struct {
	Caller
	Prefix string
}

// KeyShowRequest is key show: the key file Key, public or private, whose fingerprint
// the answer carries. A private key is decrypted with the password of KeyPasswordVar.
type KeyShowRequest struct {
	Caller
	Key string
}

// KeyShown is what key show answers: Fingerprint is the key id, the base64 of the
// SHA-256 of the DER public key (ADR-020 decision 4).
type KeyShown struct {
	Fingerprint string
}

// An image is an OCI image reference, <registry>/<repository> with :<tag> or
// @sha256:<digest>, and optionally oci:// before it, or, since 0.3, the absolute path of
// the OCI image layout of one image, which dist build writes. The builder writes the
// distribution manifest beside its image as a referrer of it, of artifactType
// DistributionType, whose one layer of DistributionLayer holds the manifest's bytes;
// dist sign pushes one more referrer of that type, with the manifest and a layer of
// the bundle media type of ADR-020 decision 2, the manifest's bundle (ADR-020
// decision 12; ADR-044 decision 1). A request reads the credentials of a registry from
// the credential file of the client of the caller's container runtime, where the
// caller's environment puts it, and reaches a registry on the loopback interface over
// plain HTTP.
const (
	DistributionType  = "application/vnd.aiops.distribution.v1"
	DistributionLayer = "application/vnd.aiops.distribution.manifest.v1+yaml"
)

// BuildRequest is dist build (added at 0.3): the builder's request of the toolbox
// (ADR-044; ADR-060 decision 22), whose dist.yaml path is absolute. It writes no home.
type BuildRequest struct {
	Caller
	launch.BuildRequest
	// Repository is where plugin smoke of remote code pushes its throwaway artifact,
	// <registry>/<repository> with no tag and no digest; it is not read for in-process
	// code (added at 0.5; ADR-061 decision 71).
	Repository string
	// Seed is that of CheckRequest, for the suites of the pack that plugin smoke of remote code
	// makes alone: the site that it boots holds no secret. For other code it is ErrUsage
	// (added at 0.7).
	Seed string
}

// SignDistRequest is dist sign: the distribution manifest of Image signed with the
// private key file Key and pushed with its bundle as one referrer of the image. It
// refuses an image whose referrers hold no distribution manifest, or two.
type SignDistRequest struct {
	Caller
	Image, Key string
}

// UseRequest is dist use: the bundle of each distribution referrer of Image verified
// with each key of distributions, then the record of the manifest's digest,
// verified/current and image.yaml, which names the image by digest, written, or
// nothing (ADR-020 decisions 10 and 12; ADR-047 decision 13).
type UseRequest struct {
	Caller
	Home, Image string
}

// PackRequest is plugin pack: the plugin directory Dir, which holds plugin.yaml and
// bundle.yaml, go.mod for in-process code and content/ and fixtures/ for a pack,
// written as one artifact into the OCI image layout Out, a directory that does not
// exist or is empty, with its attestation as a referrer, unsigned (ADR-047 decisions 1
// to 3; ADR-020 decisions 9 and 24). Seed is that of CheckRequest: the suites that the
// attestation names run again, and those of remote code need what plugin check gave them
// (added at 0.7).
type PackRequest struct {
	Caller
	Dir, Out string
	Seed     string
}

// SignRequest is plugin sign: the artifact of the layout Out and its attestation
// signed with the private key file Key, each signature a referrer of the artifact
// (ADR-020 decisions 2 and 9).
type SignRequest struct {
	Caller
	Out, Key string
}

// PushRequest is plugin push: the artifact of the layout Out with its referrers copied
// to Registry, <registry>/<repository>, and tagged with its version.
type PushRequest struct {
	Caller
	Out, Registry string
}

// Pushed is the spec by digest of what plugin push pushed:
// oci://<registry>/<repository>@sha256:<hex> (ADR-047 decision 1).
type Pushed struct{ Spec string }

// SpecRequest names an artifact by its spec: oci:// and a reference, the absolute path of an OCI
// image layout, or, since 0.8, <id>@<version>, which an index of trust.yaml of Home resolves, and
// <id> alone, which is its newest version that is not taken down. Index names that index, and is
// ErrUsage for another spec. With it "", exactly one index may have a pattern of the id: where two
// have, the request names one, and an id that an index does not list is not looked for in another
// (ADR-067 decision 14). Home is the home whose trust.yaml plugin verify reads,
// and Builder the builder of its suites, image or local. For in-process code plugin
// verify builds the artifact's module on the release artifact Against, by digest, from
// the module source ModCache, through Mirrors (added at 0.4; ADR-044 decision 1). DSN, S3
// and Network are the test stores of its suites, as in launch.BuildRequest. Seed is that of
// CheckRequest, for the suites of remote code; for an artifact of other code it is ErrUsage
// (added at 0.7).
type SpecRequest struct {
	Caller
	Spec, Home, Builder string
	Against, ModCache   string
	Mirrors             map[string]string
	DSN, S3, Network    string
	Seed                string
	Index               string
}

// Inspected is what plugin inspect read of an artifact, its manifest and its bundle
// only (ADR-060 decision 58, reading 2): the digest of its OCI manifest, its id,
// version and runtimes, each row of its bundle and the paths of its content. Signer is
// "": inspect verifies no signer, and install verifies the signature over Digest
// (ADR-047 decision 2). Image is the image reference by digest of remote code, "" for
// other code (added at 0.5; ADR-061 decision 56).
type Inspected struct {
	Digest   string   `json:"digest"`
	ID       string   `json:"id"`
	Version  string   `json:"version"`
	Runtimes []string `json:"runtimes"`
	Rows     []Row    `json:"rows"`
	Content  []string `json:"content"`
	Signer   string   `json:"signer"`
	Image    string   `json:"image"`
}

// Row is one row that a bundle inserts: its id, plugin and config.
type Row struct {
	ID     string         `json:"id"`
	Plugin string         `json:"plugin"`
	Config map[string]any `json:"config"`
}

// Verified is what plugin verify found (ADR-060 decisions 31 and 46): the digest, the
// signer whose signature verified, the steps in order, signature, attestation and
// suites, and whether every step passed.
type Verified struct {
	Digest, Signer string
	Steps          []VerifyStep
	Passed         bool
}

// VerifyStep is one step of plugin verify with its outcome, pass, fail or not-built,
// and why. From 0.5 remote code has the step image between attestation and suites, and
// a step that cannot run for want of a container runtime or of the kernel image is
// not-run (ADR-061 decisions 54, 81 and 84).
type VerifyStep struct{ Name, Outcome, Reason string }

// NewRequest is plugin new (ADR-060 decision 24): the template of Registry, a registry
// of the release or Connector, for the plugin ID in Lang, written into Dir, which does
// not exist or is empty. Contrib writes the owner contrib. For Connector, Against is the
// signed manifest of the release whose instantiable plugins the pack's rows take, ""
// for the one this binary embeds, and Plugins, when set, names the plugins whose rows
// it writes (ADR-047 decision 12). Runtime is inproc or remote, the default of the
// language where empty (added at 0.5; ADR-061 decision 50).
type NewRequest struct {
	Caller
	Registry, ID, Lang string
	Contrib            bool
	Against            string
	Plugins            []string
	Dir                string
	Runtime            string
}

// Connector is the Registry of NewRequest that writes a connector pack.
const Connector = "connector"

// CheckRequest is plugin check on the plugin in Dir (07-c4-plugin-sdk.md:1565-1574).
// Write writes the generated half of plugin.yaml and the generated tests first, as
// plugingen does; Against is the signed manifest of the release that step 7 gates
// against, "" for the one this binary embeds. Seed is the file, readable by its owner
// alone, that holds a launch.Seed for a plugin of the runtime remote, "" for none; for
// another plugin it is ErrUsage (added at 0.7; ADR-041, the addition of 2026-12-23 under
// decision 35).
type CheckRequest struct {
	Caller
	Dir     string
	Write   bool
	Against string
	Seed    string
}

// The outcomes of a step of plugin check.
const (
	StepPass          = "pass"
	StepFail          = "fail"
	StepNotApplicable = "not applicable"
	StepSkipped       = "skipped" // a step after a failed one: the check stops at the first
	// StepNotRun is step 7 of remote code where Image answers launch.ErrNoRuntime: the
	// gate read the manifest and the bundle, and nothing was packed (added at 0.5;
	// ADR-061 decision 53).
	StepNotRun = "not run"
)

// Steps are the names of the steps of plugin check, step n at n-1
// (07-c4-plugin-sdk.md:1565-1574).
var Steps = [8]string{"manifest", "parity", "static", "alone", "conformance", "effects", "pack and verify", "scenario"}

// Step is one step of plugin check: its number, 1 to 8, its name, its outcome and its
// findings. A failed obligation is a diagnostic whose Check is the obligation id.
type Step struct {
	N           int
	Name        string
	Outcome     string
	Diagnostics []launch.Diagnostic
}

// CheckReport is what plugin check found: the eight steps in order, and the
// attestation it would sign, an in-toto Statement v1 of the conformance predicate
// (ADR-020 decision 9), which is nil unless every step passed or does not apply. plugin
// pack records the same statement, with the subject of the artifact it packs. NotRun
// names, by number, the steps that are StepNotRun, which Passed does not read: a caller
// that must not pass without them reads both (added at 0.5; ADR-061 decision 53).
type CheckReport struct {
	Steps       []Step
	Attestation []byte
	NotRun      []int
	// Manifest is the manifest as boot's strict reader read it at step 1, in the JSON
	// form of G4-D43, which the library fills from launch's ManifestSummary.Manifest;
	// nil when step 1 did not read the manifest (added at 0.6; ADR-048 decision 41;
	// ADR-061 decision 30, its note of 2026-12-11).
	Manifest json.RawMessage
	// Calls are the callbacks of remote code that the runs of steps 4 and 5 answered, in
	// their order. No text of the report holds a value of the secrets of Seed (added at 0.7).
	Calls []launch.Call
}

// AttestationType is the predicate type of the conformance attestation (ADR-020
// decisions 9 and 25).
const AttestationType = "https://github.com/mutex-solutions/aiops-platform/attestation/conformance/v1"

// Attested is what the attestation says of one definition: its version, and for a
// definition whose suite ran the suite revision and the halves that ran (ADR-060
// decisions 18 and 56).
type Attested struct {
	Version string   `json:"version"`
	Suite   *int     `json:"suite,omitempty"`
	Halves  []string `json:"halves,omitempty"`
}

// Scenario is the scenario a pack ran: its name, its version and its halves (ADR-060
// decision 49).
type Scenario struct {
	Name    string   `json:"name"`
	Version int      `json:"version"`
	Halves  []string `json:"halves"`
}

// Statement returns the conformance attestation of the plugin id at version whose
// subject has the sha256 digest hex: the definitions, the scenario of a pack, nil for
// code, the generated tests that did not run (ADR-020 decision 9), and the runtimes in
// which step 5 ran the suites, sorted, none for a pack (added at 0.5; ADR-020 decision
// 42).
func Statement(id, version, hex string, defs map[string]Attested, scenario *Scenario, notRun []string, runtimes ...string) []byte {
	pred := map[string]any{"definitions": defs}
	if scenario != nil {
		pred["scenario"] = scenario
	}
	if len(notRun) > 0 {
		pred["notRun"] = notRun
	}
	if len(runtimes) > 0 {
		pred["runtimes"] = runtimes
	}
	b, _ := json.Marshal(map[string]any{"_type": "https://in-toto.io/Statement/v1", "predicateType": AttestationType,
		"subject":   []any{map[string]any{"name": id + "@" + version, "digest": map[string]string{"sha256": hex}}},
		"predicate": pred})
	return b
}

// Passed reports whether no step failed.
func (r CheckReport) Passed() bool {
	for _, s := range r.Steps {
		if s.Outcome == StepFail {
			return false
		}
	}
	return len(r.Steps) > 0
}

// InstallRequest is plugin install (ADR-047 decisions 5 to 10 and 17): the artifact of
// Spec, as SpecRequest names one, into Profile of Home. ConnectWait and Wait bound the
// submission (ADR-062 decisions 9 and 10); zero takes 60 seconds and 10 minutes. Index is that of
// SpecRequest, and the record of the artifact then names the index that resolved the spec (added
// at 0.8). Incoming, where it is not "", is the digest of the artifact, which the library then reads
// from the OCI layout incoming/sha256-<hex>/ of Home and from nowhere else; Spec then says where it
// came from, which the unit of remote code needs, or is "" (added at 0.8; ADR-067 decision 4).
type InstallRequest struct {
	Caller
	Home, Profile, Spec string
	Index, Incoming     string
	ConnectWait, Wait   time.Duration
	Digest              string // what a person read: anything else at Spec is refused, "" for any (added at 0.10)
}

// SettleRequest names the operation of Caller.Reload whose write Settle ends (added at 0.8).
type SettleRequest struct {
	Caller
	Home string
	ID   reload.ID
}

// RowRequest is plugin enable and plugin disable: Row, a row id of the composition of
// Profile, an installed row as <group>:<row>.
type RowRequest struct {
	Caller
	Home, Profile, Row string
	ConnectWait, Wait  time.Duration
	More               []string // further rows of the same act, which go on or off in the one generation (added at 0.10)
}

// RemoveRequest is plugin remove: ID, the plugin id of an artifact installed into
// Profile.
type RemoveRequest struct {
	Caller
	Home, Profile, ID string
	ConnectWait, Wait time.Duration
}

// PurgeRequest is plugin purge: Scope, the id of a plugin or of an installed artifact that
// has no row left in the composition, whose durable data the process that runs Profile
// drops. Without Confirm nothing is sent (added at 0.7; ADR-042; ADR-061 decision 86).
type PurgeRequest struct {
	Caller
	Home, Profile, Scope string
	Confirm              bool
	// ExternalCleared names the external namespaces of Scope whose outside system the operator
	// cleared by hand. The process records each before it purges (ADR-042 decision 11; 0.8).
	ExternalCleared   []string
	ConnectWait, Wait time.Duration
}

// Purged is what a purge dropped of Scope: each namespace by its kind and its name, at
// least one.
type Purged struct {
	Scope      string
	Namespaces []wire.Namespace
}

// GateRequest is plugin gate <spec> --against <dist.yaml>: the artifact of Spec gated
// against the published signed manifest at the absolute path Against (08:493).
type GateRequest struct {
	Caller
	Spec, Against string
}

// AgentRequest is agent render and agent check (added at 0.8; ADR-061 decisions 89 and 90):
// the configuration that the agent profile Profile composes of the features documents at the
// paths Files, in YAML or JSON, none for the defaults, on each host of Points. Every document
// counts as selected: its matchers are read and match nothing here, since there is no agent.
// Facts, in place of Points, is the file that the facts hook of a host writes, from which the
// one host is read. Binary, where it is not "", is the agent's own binary, which then
// validates each configuration. Features are the feature keys that the answer explains, for a
// caller that writes something else of them than a configuration (ADR-005 decision 5).
type AgentRequest struct {
	Caller
	Home, Profile string
	Files         []string
	Points        []AgentPoint
	Facts, Binary string
	Features      []string
}

// AgentPoint is what a configuration depends on beside the documents: the tier A, B or C, the
// system linux or windows, and the architecture of a host.
type AgentPoint struct{ Tier, OS, Arch string }

// AgentConfig is the configuration of one host: its text, the hex SHA-256 of it, and what the
// agent said against it, "" where it accepted it or was not asked. Features is the JSON of an
// AgentFeature for each key that the request names and a template has, "" where it names none.
type AgentConfig struct {
	AgentPoint
	Content, Hash, Refusal string
	Features               string
}

// AgentFeature is one feature on one host: the block that holds for it, whole and with every
// default, and whether the configuration has it. A block that is enabled is off below the tier of
// its template.
type AgentFeature struct {
	Block map[string]any `json:"block"`
	On    bool           `json:"on"`
}

// Written is the paths a method wrote outside the home.
type Written struct{ Paths []string }

// Change is what a method that writes the home did (ADR-061 decision 17).
type Change struct {
	Written []string `json:"written"`           // the home paths written, in rename order
	Notes   []string `json:"notes"`             // what the operator is told: a snapshot restored, an item kept
	Outcome Outcome  `json:"outcome,omitempty"` // NotRunning or RestartRequired, "" otherwise
	Reason  string   `json:"reason,omitempty"`  // why, for RestartRequired
	// The submission by Install, Enable, Disable and Remove, through the plugin manager of the
	// running process or to Caller.Reload (ADR-061 decision 44; ADR-067 decision 2): the final result
	// as an answer carries it; or, with none, the error before an id, or each operation id and the
	// last status. An answer that
	// carries a Change holds the first two beside it.
	Result *wire.Result  `json:"-"`
	Error  *wire.Error   `json:"-"`
	IDs    []reload.ID   `json:"ids,omitempty"`
	Last   reload.Status `json:"last,omitempty"`
	// Install: the clauses of the gate, and with rebuild-required the dist.yaml lines
	// of the module, plugins: with its module, version and sum (08:397, :401).
	Verdict   launch.Verdict `json:"verdict,omitzero"`
	DistLines []string       `json:"distLines,omitempty"`
	// Artifact is what Install verified and what Remove detached, by id and digest (added at 0.8).
	Artifact Locked `json:"artifact,omitzero"`
	// Disable and Remove of remote code: what they did to its unit, the zero value where
	// they reached none (added at 0.5; ADR-061 decision 49).
	Unit UnitDone `json:"unit,omitzero"`
}

// UnitDone is what a method did to the unit of a remote plugin id (added at 0.5; ADR-061
// decisions 49 and 70): its outcome; for one that failed, why and the command that does
// it; and the image reference by digest and the target of a unit that it restarted.
type UnitDone struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
	Image   string `json:"image,omitempty"`
	Target  string `json:"target,omitempty"`
}

// The outcomes of a unit (added at 0.5).
const (
	UnitStopped      = "stopped"       // Disable or Remove stopped it
	UnitNotRunning   = "not-running"   // it did not run, and nothing was stopped or restarted
	UnitLeft         = "left"          // an enabled row of another profile names the plugin: its pin and its unit stay
	UnitNotStopped   = "not-stopped"   // the change is kept and the unit runs: ErrNotStopped
	UnitRestarted    = "restarted"     // RenewKernel restarted it on the new pair
	UnitNotRestarted = "not-restarted" // the new pair is kept and the unit runs on the old one: ErrNotRestarted
)

// StartRequest is plugin start: the plugin id ID of a remote artifact installed in Home
// (added at 0.5; ADR-061 decisions 45 and 46).
type StartRequest struct {
	Caller
	Home, ID string
}

// Started is what plugin start did: Outcome is started, restarted, where the write phase
// made a new pair while the instance ran, or running, where it ran and was left; Image is
// the image reference by digest of the running container; Target compose or systemd
// (ADR-061 decision 48); Kernel attached, already-attached or none, with KernelContainer
// the name of the kernel container; and Change what the write phase wrote.
type Started struct {
	ID, Outcome, Image, Target string
	Kernel, KernelContainer    string
	Change                     Change
}

// RenewKernelRequest is plugin renew-kernel of the home Home (added at 0.5; ADR-061
// decisions 70 and 72).
type RenewKernelRequest struct {
	Caller
	Home string
}

// Renewed is what plugin renew-kernel did: the SHA-256 fingerprint of the new
// certificate of the kernel, what it did to the unit of each installed remote plugin id,
// sorted by id, and what its write phase wrote.
type Renewed struct {
	Fingerprint string
	Units       []UnitDone
	Change      Change
}

// Outcome is the outcome of the submission that ends every write of the home
// (ADR-061 decision 17).
type Outcome string

// The outcomes of a write that submits nothing and the reasons of RestartRequired
// (ADR-061 decision 17). Version 1 of the wire of ADR-062 carries plugin install,
// enable, disable and remove only, whose methods return the outcome of its decision
// 11 when they join; the writes of 0.1 submit nothing.
const (
	NotRunning      Outcome = "not-running"      // no run/status.json names a running process: the change applies at its next start
	RestartRequired Outcome = "restart-required" // kept; the running process takes it at its next start

	ReasonNotSubmitted = "not-submitted" // a write the wire does not carry: the running process reads it at its next start
	ReasonImage        = "image"         // a new image is a new process (07-c4-plugin-sdk.md:1869)
	ReasonNoAnswer     = "no-answer"     // a process runs the profile and took no request within ConnectWait
)

// The names of the rows of the table of ADR-062 decision 11 that end with no final
// result (ADR-061 decision 44). The text of ErrSubmission begins with one, or with
// the status of a final result that does not show the change.
const (
	SubmitRefused  = "refused"         // an error line before an id: Error; the files are restored
	NoFinalResult  = "no-final-result" // no final result on the second submission either: IDs and Last
	VerdictUnknown = "verdict-unknown" // Wait elapsed, or the connection was lost, after the operation was accepted: IDs and Last; kept
)

// Operations is what the key serves (ADR-061 decision 16). Each method takes the
// caller's context first. A method that writes the home holds its write lock from
// before the checks that read the home to the end of its submission, restores a
// snapshot that an interrupted write left before it writes and says so, and on a
// failure or the end of ctx restores what it changed (ADR-061 decisions 17 and 19).
type Operations interface {
	// Home reads what a home holds; it takes no lock.
	Home(ctx context.Context, r HomeRequest) (Home, error)
	// Site says what the site has beside its release (added at 0.9; ADR-073 decision 23). It writes nothing and
	// connects to nobody, and a file that does not read is an error of the whole.
	Site(ctx context.Context, r SiteRequest) (Site, error)
	// Review says what stands at a spec and whether the site takes it (added at 0.10; ADR-073 decision 6). It runs
	// nothing and writes nothing.
	Review(ctx context.Context, r ReviewRequest) (Review, error)
	// Settings and Wants read the settings of one row that the site added, and the secrets that one plugin wants with
	// where each goes. Configure writes settings, as Enable writes a switch, and Forget drops what it kept (added at
	// 0.11; ADR-073 decisions 13 to 16).
	Settings(ctx context.Context, r SettingsRequest) (RowSettings, error)
	Wants(ctx context.Context, r WantsRequest) ([]Want, error)
	Configure(ctx context.Context, r ConfigureRequest) (Change, error)
	Forget(ctx context.Context, r ForgetRequest) error
	// Render is profile render: it composes and admits a profile as the server would,
	// with the toolbox of the launcher, and writes nothing. With a home, its diagnostics
	// name each durable swap of the profile with what the running process says of the
	// provider that goes, or that no process answered (ADR-064 decision 30).
	Render(ctx context.Context, r RenderRequest) (launch.Rendered, error)
	// VerifyProfile is profile verify: it renders a profile, cli when none is named,
	// for its departures from the release bindings, with no dump, and writes nothing.
	VerifyProfile(ctx context.Context, r RenderRequest) (launch.Rendered, error)
	// InitProfile is profile init: it copies the shipped template of the profile into
	// the home, unless the home holds the profile, which it keeps and says so, and
	// submits the profile when it wrote it (ADR-060 decision 27).
	InitProfile(ctx context.Context, r ProfileRequest) (Change, error)
	// SanitizeProfile is profile sanitize: it renames each layer file of the home that
	// stops the composition of the profile, cli when none is named, to
	// <name>.bak-<time>, and submits the profile when it set one aside (ADR-061
	// decision 41).
	SanitizeProfile(ctx context.Context, r ProfileRequest) (Change, error)
	// AddTrust is trust add. It writes trust.yaml and submits the profile that
	// run/status.json names.
	AddTrust(ctx context.Context, r TrustRequest) (Change, error)
	// GenerateKey is key generate. It writes no home.
	GenerateKey(ctx context.Context, r KeyRequest) (Written, error)
	// ShowKey is key show (added at 0.9): the fingerprint of a public key file, or
	// of a private key file with the password of KeyPasswordVar (ADR-020 decision 4;
	// ADR-073 decision 17). It writes no home.
	ShowKey(ctx context.Context, r KeyShowRequest) (KeyShown, error)
	// Build is dist build (added at 0.3): what the toolbox's builder built, the image,
	// the signed manifest and the site's aiopsctl. It writes no home; it refuses a
	// dist.yaml path or a module cache that is not absolute.
	Build(ctx context.Context, r BuildRequest) (launch.Built, error)
	// Smoke is plugin smoke (added at 0.4): the toolbox's builder builds a throwaway
	// distribution of the release artifact r.Against and the module of the plugin
	// directory r.Plugin, and boots its test-only profile; it answers each row's state
	// and passes when every row is ACTIVE or names the keys it waits for (ADR-060
	// decision 58, reading 1). It writes no home and nothing beside the plugin; it
	// refuses a plugin directory or a module cache that is not absolute, and no release.
	Smoke(ctx context.Context, r BuildRequest) (launch.Built, error)
	// SignDist is dist sign. It writes no home, and Written names the referrer it
	// pushed by digest.
	SignDist(ctx context.Context, r SignDistRequest) (Written, error)
	// UseDist is dist use. It writes the record of the distribution, then
	// verified/current, then image.yaml and, where the site runs by a compose file, the image in
	// its .env, and answers RestartRequired with ReasonImage. For such a site it refuses the path of a
	// layout, which no compose file starts. An error beside Written is a home that names the image and a
	// .env that may not: it has the line to write.
	UseDist(ctx context.Context, r UseRequest) (Change, error)
	// Pack is plugin pack. It writes no home; Written names the layout.
	Pack(ctx context.Context, r PackRequest) (Written, error)
	// Sign is plugin sign. It writes no home; Written names the layout.
	Sign(ctx context.Context, r SignRequest) (Written, error)
	// Push is plugin push. It writes no home.
	Push(ctx context.Context, r PushRequest) (Pushed, error)
	// Inspect is plugin inspect: it fetches the manifest and the bundle of an artifact
	// only, and installs and runs nothing.
	Inspect(ctx context.Context, r SpecRequest) (Inspected, error)
	// Verify is plugin verify: it verifies the signature with the signers of trust.yaml
	// that cover the artifact, then the attestation with the same key, before it uses
	// any other blob, then runs the suites of plugin check on what the artifact
	// carries. A signature or an attestation that does not verify is a refusal; a suite
	// step not built is a step that did not pass.
	Verify(ctx context.Context, r SpecRequest) (Verified, error)
	// Gate is plugin gate --against: the clauses of that entry point on the artifact,
	// with no signer verified. It writes nothing.
	Gate(ctx context.Context, r GateRequest) (launch.Verdict, error)
	// Install is plugin install. It verifies the signature and the attestation as
	// Verify does, runs every clause of the entry point plugin install and the group
	// rule of ADR-047 decision 17, and only then writes the kept files under
	// bundles/<id>/ and content/<id>/, the record, plugins.lock for a pack and the
	// bundle list, and submits. A denial writes nothing; so does rebuild-required.
	Install(ctx context.Context, r InstallRequest) (Change, error)
	// Enable and Disable write the row's enabled departure into the profile layer,
	// keep it only when the changed profile renders, and submit. With nothing to write
	// they submit the layers as they stand to a process that runs the profile, but for a
	// Disable of a remote row. Disable refuses what
	// CannotDisable refuses. From 0.5, Enable of a remote row refuses where the home
	// lacks its endpoint or its pin, and Disable and Remove of the last enabled row of a
	// remote plugin delete its pin before the submission and stop its unit once the
	// change is kept (ADR-061 decisions 49 and 52).
	Enable(ctx context.Context, r RowRequest) (Change, error)
	Disable(ctx context.Context, r RowRequest) (Change, error)
	// Remove detaches the artifact's bundle and its lock entry, keeps the departures of
	// its rows in the profile layer and names them, submits, and deletes bundles/<id>/
	// and content/<id>/ when the change was kept and no other profile names the id.
	Remove(ctx context.Context, r RemoveRequest) (Change, error)
	// Purge is plugin purge (added at 0.7). It asks the process that runs the profile once,
	// which drops the data under the write lock, and writes no file of the home: it takes no snapshot
	// and leaves one that it finds. It is no submission. It refuses, with nothing purged,
	// where no process runs the profile or none answers within ConnectWait, where the
	// process refuses; and where nothing is recorded for the scope, when what a store still
	// held under it without a record is deleted, as the text says (ADR-042 decision 4). What
	// ExternalCleared names stays recorded where the process refuses the purge for another
	// namespace.
	Purge(ctx context.Context, r PurgeRequest) (Purged, error)
	// New is plugin new (added at 0.2). It writes the files of the template into Dir
	// and returns their paths, sorted; it refuses a Dir that holds anything, a template
	// that the toolbox has not and a language other than go, and writes nothing then.
	// It writes no home.
	New(ctx context.Context, r NewRequest) (Written, error)
	// Check is plugin check (added at 0.2). It runs the eight steps through the
	// toolbox, stops at the first failed step and reports the rest as skipped; a failed
	// step is a report, not an error. It writes no home, and the author's directory only
	// with Write.
	Check(ctx context.Context, r CheckRequest) (CheckReport, error)
	// Start is plugin start (added at 0.5). It reads the state of the unit, writes what
	// the home lacks of the id under the lock, and with no lock starts the unit and
	// attaches the kernel container through the toolbox's Unit (ADR-061 decisions 45 and
	// 46). It refuses an id for which the home holds no unit, or whose unit differs from
	// what install renders, and writes nothing then.
	Start(ctx context.Context, r StartRequest) (Started, error)
	// RenewKernel is plugin renew-kernel (added at 0.5). It makes a new pair of the
	// kernel under the lock, writes it with kernel.pem of every instance, and with no
	// lock restarts each unit that runs (ADR-061 decisions 70 and 73). It refuses a home
	// with no kernel pair and writes nothing then.
	RenewKernel(ctx context.Context, r RenewKernelRequest) (Renewed, error)
	// Agent is agent render and agent check (added at 0.8). It answers one AgentConfig for each
	// host, in order, and writes nothing. A document that the templates of the profile refuse is
	// ErrRefused, and a host that no agent runs on, or none, is ErrUsage; what the agent refuses
	// is no error.
	Agent(ctx context.Context, r AgentRequest) ([]AgentConfig, error)
	// AddIndex is index add (added at 0.8). It appends an entry to indexes of trust.yaml, whose
	// other entries it keeps as they are, and answers as AddTrust does.
	AddIndex(ctx context.Context, r IndexRequest) (Change, error)
	// ComposeIndex is index compose (added at 0.8). It lints each entry with the marks and the
	// tiers of the toolbox, and reads the artifact of each version that Previous does not list. A
	// finding that is no warning is ErrRefused, with the findings, and nothing is written. It
	// writes no home.
	ComposeIndex(ctx context.Context, r ComposeIndexRequest) (ComposedIndex, error)
	// SignIndex is index sign (added at 0.8). It refuses a document that no client would read. It
	// writes no home.
	SignIndex(ctx context.Context, r SignIndexRequest) (Written, error)
	// VerifyIndex is index verify (added at 0.8). It reads no home: a serial that a client has
	// seen is not judged.
	VerifyIndex(ctx context.Context, r VerifyIndexRequest) (IndexInfo, error)
	// Search is plugin search (added at 0.8). It fetches the document of each index asked,
	// verifies its signature before anything parses it, and keeps it in the home, against which a
	// later one of a lower serial is refused. With an error it answers what the other indexes
	// list. No index is ErrUsage.
	Search(ctx context.Context, r SearchRequest) ([]Found, error)
	// Resolve is what Install, Inspect and Verify do first with a spec that an index resolves
	// (added at 0.8): the document as Search reads it, then the one version, or ErrRefused for one
	// that the index does not list or that was taken down. It reads no artifact.
	Resolve(ctx context.Context, r SpecRequest) (Found, error)
	// Settle ends a write whose submission Caller.Reload took as the operation ID, and whose verdict
	// its caller did not hear, as the generation restarted the row that asked: it waits for the final
	// result, and restores the files where that did not pass (added at 0.8; ADR-062 decision 11).
	// Until then they stay, and another write keeps them. It writes nothing else.
	Settle(ctx context.Context, r SettleRequest) (Change, error)
}
