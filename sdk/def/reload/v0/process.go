// SPDX-License-Identifier: Apache-2.0

package reload

// What a process leaves in its home for aiopsctl, which reads whether one runs and which profile,
// and the names of the commands whose submissions reach the queue.

// The files under RunDir of the home.
const (
	RunDir     = "run"
	StatusFile = "status.json"
	// StoresFile holds by profile the plugins that keep the data of each durable-class key,
	// {"<profile>": {"<key>": ["<plugin id>"]}}, as the last process left them (ADR-064
	// decision 30).
	StoresFile = "stores.json"
)

// The commands of aiopsctl that submit. The source of their operation is SourcePrefix and the
// command, whichever process submits it (ADR-059 decision 45).
const (
	CommandEnable  = "plugin enable"
	CommandDisable = "plugin disable"
	CommandRemove  = "plugin remove"
	CommandInstall = "plugin install"
	SourcePrefix   = "aiopsctl "
)

// ProcessStatus is what a client reads of <home>/run/status.json, which
// internal/serve writes: the launcher's phase ("starting", "running", "stopping" or
// "stopped"), the profile it runs and its role, "all" for every one (from 0.3; ADR-062
// decision 28).
type ProcessStatus struct {
	Phase   string `json:"phase"`
	Profile string `json:"profile"`
	Role    string `json:"role"`
}

// PhaseStopped is the phase of a process that ended.
const PhaseStopped = "stopped"
