// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// SecretMark is the keyword of a config schema for a field that takes a reference ${secret:<name>} and nothing else
// (ADR-073 decision 14).
const SecretMark = "x-aiops-secret"

// SettingsRequest asks for the settings of Row, a row of what the site added (added at 0.11; ADR-073 decision 13).
type SettingsRequest struct {
	Caller
	Home, Profile, Row string
}

// RowSettings are the settings of a row as the profile composes it, with their values. Of a field with SecretMark,
// or one that holds such a field, it has a value only where that is a reference: a literal that stands there is
// Hidden, and in no text of an error either.
type RowSettings struct {
	Row     string         `json:"row"`
	Plugin  string         `json:"plugin"`
	Added   string         `json:"added"` // the ID of what brought it
	Enabled bool           `json:"enabled"`
	Schema  []byte         `json:"-"`      // the config schema of its plugin
	Fields  []SettingField `json:"fields"` // each field of the schema, and each other one that is set, by name
	Digest  string         `json:"digest"` // of the config as it stands: a write names what it was made from
	// TwoPeople is a row that says who a person is, whose settings one person does not write.
	TwoPeople bool `json:"twoPeople"`
	// WholeConfigBy is the later layer that replaces the whole config, even if a set follows it.
	// A zero layer means only individual fields can be held above; nil means this is not known.
	WholeConfigBy *SiteLayer `json:"wholeConfigBy,omitempty"`
}

// WholeConfigLayer falls back to the aggregate origin unless a field is known to come from below.
func (s RowSettings) WholeConfigLayer(configBy SiteLayer) SiteLayer {
	if s.WholeConfigBy != nil {
		return *s.WholeConfigBy
	}
	if configBy.Above() && !slices.ContainsFunc(s.Fields, func(f SettingField) bool { return f.By.Layer != "" && !f.By.Above() }) {
		return configBy
	}
	return SiteLayer{}
}

// SettingField is one field at the top of a config.
type SettingField struct {
	Name   string          `json:"name"`
	Set    bool            `json:"set"`             // a layer sets it; else the default of the schema holds
	Value  json.RawMessage `json:"value,omitempty"` // as JSON, a reference as its text ${secret:<name>}
	Hidden bool            `json:"hidden"`
	By     SiteLayer       `json:"by"` // the layer that set it, by the provenance of the field where a patch used set
}

// RowConfig is what a person wrote for a row. The library writes it into the profile layer as the one mechanism of a
// layer has it (ADR-059, the addition of 2026-12-30): Set as a patch with set, for the fields that it names, and
// Config as a patch with config, which takes the place of the whole. One of the two, or none where Unset alone is given.
type RowConfig struct {
	Row    string `json:"row"`
	Digest string `json:"digest"` // of the RowSettings that it was made from: another one is refused (ErrChanged)
	// Set has values as JSON. Unset are fields that go back to what the layers below say.
	Set    map[string]json.RawMessage `json:"set,omitempty"`
	Unset  []string                   `json:"unset,omitempty"`
	Config string                     `json:"config,omitempty"` // the whole, in YAML
}

// KeptSettings is the file of a home in which Configure keeps under name, 64 hex digits, what it replaced in a profile.
func KeptSettings(profile, name string) string {
	return "profiles/" + profile + "/acts/" + name + ".yml"
}

// ConfigureRequest writes the settings of rows of one plugin, and with On switches them on in the same generation
// (added at 0.11; ADR-073 decisions 13 to 15). Neither env nor file references are taken, and in a field with
// SecretMark nothing but ${secret:<name>}. Keep, 64 hex digits, is the name under which the home keeps what the profile
// layer held of these rows before; Back puts back what was kept under that name, with Rows naming their Digest alone.
type ConfigureRequest struct {
	Caller
	Home, Profile     string
	Rows              []RowConfig
	On                bool
	Keep, Back        string
	ConnectWait, Wait time.Duration
}

// ForgetRequest drops what Configure kept under Keep.
type ForgetRequest struct {
	Caller
	Home, Profile, Keep string
}

// FieldError is what is wrong with the fields of a RowConfig, by the path of each in the config of Row, "" for the
// whole. It matches ErrUsage, holds no value, and nothing was written.
type FieldError struct {
	Row    string            `json:"row"`
	Fields map[string]string `json:"fields"`
}

func (e *FieldError) Error() string {
	var out []string
	for path, says := range e.Fields {
		out = append(out, strings.TrimPrefix(path+": "+says, ": "))
	}
	slices.Sort(out)
	return "operations: usage: the settings of " + e.Row + " do not hold: " + strings.Join(out, "; ")
}

// Is has it match ErrUsage.
func (e *FieldError) Is(target error) bool { return target == ErrUsage }

// WantsRequest asks which secrets the rows of ID want (added at 0.11; ADR-073 decision 16).
type WantsRequest struct {
	Caller
	Home, Profile, ID string
}

// Want is a secret that a config refers to: its name in the scope of the plugin, and where it goes.
type Want struct {
	Scope string   `json:"scope"`
	Name  string   `json:"name"`
	Rows  []string `json:"rows"`
	To    []string `json:"to"` // the addresses in the configs of these rows, and those that the manifest names
	// Digest is over Scope, Name, Rows and To: whoever gives the secret sends it back, and one that is another now is
	// refused, so that no value goes to an address that the person did not see.
	Digest string `json:"digest"`
}
