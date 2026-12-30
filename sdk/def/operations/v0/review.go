// SPDX-License-Identifier: Apache-2.0

package operations

// Stages of a change, in their order, as Caller.Stage hears them (added at 0.10; ADR-073 decision 10).
const (
	StageFetched   = "fetched"   // the artifact is here, whole
	StageVerified  = "verified"  // a key that this site trusts for the id signed it
	StageFits      = "fits"      // the gate admits it on this profile
	StageWritten   = "written"   // the files of the home are written, and what stood there is kept
	StageSubmitted = "submitted" // the server took the change
	StageRestored  = "restored"  // the files from before are back
)

// ReviewRequest asks what stands at Spec, oci:// with a reference or an id of an index, and whether the site
// takes it into Profile (added at 0.10; ADR-073 decision 6). Index is that of SpecRequest.
type ReviewRequest struct {
	Caller
	Home, Profile, Spec, Index string
}

// Review is the answer. Of an artifact that no trusted key signed it has ID, Version, Digest, Key and Stops
// alone: anybody could have written the rest. It holds no value of a config.
type Review struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
	// Key is the fingerprint of the key that signed it, "" where no signature says one. Pattern is the entry of
	// trust.yaml by which that key may sign the id, or "release" for the key of the release, "" for none.
	Key     string `json:"key"`
	Pattern string `json:"pattern"`
	// Added has what the publisher says, as Site has it of an installed one, with each row as it arrives: off.
	Added Added  `json:"added"`
	Index string `json:"index"` // the index that lists this digest, "" for none
	// Others are the installed artifacts of the same owner, sorted. Installed is the digest under which the id is
	// here already, "" where it is not.
	Others    []string `json:"others"`
	Installed string   `json:"installed"`
	Stops     []Stop   `json:"stops"` // why the site does not take it now, empty where it does
	// DistLines are the lines of dist.yaml with which Go code gets into a distribution (StopRebuild).
	DistLines []string `json:"distLines"`
}

// Stop is one reason why an artifact cannot be installed: Cause is one of those below, and Reason a sentence. It is
// the error of an Install that is refused for it.
type Stop struct {
	Cause  string `json:"cause"`
	Reason string `json:"reason"`
}

// The causes of a Stop.
const (
	StopUntrusted = "untrusted"        // no trusted key signed it for this id
	StopGate      = "gate"             // it does not fit this release or this profile
	StopRebuild   = "rebuild-required" // Go code that this distribution does not have
	StopTaken     = "taken-down"       // an index of the site took the digest down
	StopInstalled = "installed"        // the id is here, at this digest or another one
	StopKey       = "key-changed"      // the id came by another key before (ADR-073 decision 18)
)

func (s *Stop) Error() string { return "operations: refused: " + s.Reason }

// Is has a Stop match ErrRefused, and that of Go code ErrRebuildRequired in its place.
func (s *Stop) Is(target error) bool {
	return target == ErrRebuildRequired && s.Cause == StopRebuild || target == ErrRefused && s.Cause != StopRebuild
}
