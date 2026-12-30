// SPDX-License-Identifier: Apache-2.0

package operations

import "time"

// SiteRequest asks what a site has beside its release, by the files of the home and the --patch files of
// Caller (added at 0.9; ADR-073 decision 23). Profile is the one that the process runs.
type SiteRequest struct {
	Caller
	Home, Profile string
}

// Site is the answer: what a page of the administration reads. It holds no value of a config, only the names
// of its settings and secrets, and each text of a manifest is what its publisher says.
type Site struct {
	Added   []Added   `json:"added"`   // sorted by ID
	Blocked []Blocked `json:"blocked"` // while there is one, each change of the site is refused but the one that takes it away
	Trust   SiteTrust `json:"trust"`
}

// Added is an installed artifact of the profile, or a bundle of the release that the profile as it ships does
// not list. A bundle has its ID, Bundle and Rows alone.
type Added struct {
	ID          string     `json:"id"`
	Bundle      bool       `json:"bundle"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Version     string     `json:"version"`
	License     string     `json:"license"`
	Publisher   string     `json:"publisher"` // its name, or its id where it gives none
	Source      string     `json:"source"`
	Support     []string   `json:"support"` // an address of the web, of mail, or both
	Digest      string     `json:"digest"`
	Signer      string     `json:"signer"` // the id of the key that verified at install, or "unsigned"
	Index       string     `json:"index"`  // the index that it came through, "" for an address
	Runtimes    []string   `json:"runtimes"`
	Registers   []string   `json:"registers"` // the registries that it adds something to
	Network     []string   `json:"network"`   // where it may connect to, as the manifest has it
	Started     bool       `json:"started"`   // remote code whose instance has a credential: plugin start ran
	Why         string     `json:"why"`       // why its bundle does not compose, "" for one that does
	Rows        []AddedRow `json:"rows"`
}

// AddedRow is one row of an Added as the profile composes it.
type AddedRow struct {
	ID        string    `json:"id"`
	Plugin    string    `json:"plugin"`
	Enabled   bool      `json:"enabled"`
	EnabledBy SiteLayer `json:"enabledBy"`
	ConfigBy  SiteLayer `json:"configBy"`
	Settings  []string  `json:"settings"` // the names at the top of its config, sorted
	Secrets   []string  `json:"secrets"`  // the names that its config refers to by ${secret:}, sorted
	Denied    string    `json:"denied"`   // why the gate denies it, "" where it does not
}

// The layers that a value comes from, as a person knows them.
const (
	LayerBundle  = "bundle"  // the artifact or the release itself
	LayerProfile = "profile" // what the plugin manager writes
	LayerSite    = "site"    // aiops.patch.yml of the home
	LayerPatch   = "patch"   // a --patch file of the process: Git, on most sites
)

// SiteLayer is one of those. File is the path of a --patch file, "" for the others.
type SiteLayer struct {
	Layer string `json:"layer"`
	File  string `json:"file"`
}

// Above reports whether the layer decides over what the plugin manager writes.
func (l SiteLayer) Above() bool { return l.Layer == LayerSite || l.Layer == LayerPatch }

// Blocked is a row that the gate denies. Added is the ID of what brought it, "" for a row of the release.
type Blocked struct {
	Row    string `json:"row"`
	Added  string `json:"added"`
	Reason string `json:"reason"`
}

// SiteTrust is trust.yaml with what the home keeps of each index. File is the path that --trust names, "" for
// that of the home.
type SiteTrust struct {
	File          string       `json:"file"`
	ReleaseKey    string       `json:"releaseKey"` // the id of the key that the binary carries, "" for a build with none
	Release       bool         `json:"release"`    // whether the default release root is trusted
	Signers       []SiteSigner `json:"signers"`
	Indexes       []SiteIndex  `json:"indexes"`
	AllowUnsigned []string     `json:"allowUnsigned"`
	Additions     string       `json:"additions"` // two-people, one-person or off
	Confirmers    []string     `json:"confirmers"`
}

// SiteSigner is a Signer in the form of the route.
type SiteSigner struct {
	KeyID    string   `json:"keyID"`
	IDs      []string `json:"ids"`
	Runtimes []string `json:"runtimes"` // none: plugins without code alone
	Signed   []string `json:"signed"`
}

// SiteIndex is an Index with the last document that the home keeps of it. Serial is 0 where it keeps none.
type SiteIndex struct {
	Name                string    `json:"name"`
	URL                 string    `json:"url"`
	KeyID               string    `json:"keyID"` // Release for the release key
	IDs                 []string  `json:"ids"`
	RequireAttestations []string  `json:"requireAttestations"`
	Serial              uint64    `json:"serial"`
	Expires             time.Time `json:"expires"`
	Read                time.Time `json:"read"` // when the document came
}
