// SPDX-License-Identifier: Apache-2.0

// Package acceptance holds the legs of the release test (docs/architecture/00-decisions.md section 7.1;
// 08-profiles-roadmap-adrs.md section 2.2). A script says what a site has to do and names the parts of it by
// their roles. Which row has a role is in a provider map, so no script names an upstream, and one script runs
// with another provider by another map.
//
//   - leg_a_test.go is leg A, the operator: the six steps of the demo with its host leg.
//   - replay_test.go is where it runs in CI: the release binary on a shipped profile, behind the pinned
//     gateway with the pinned agent on a host, and with a stand-in for each thing that a site has and the
//     repository does not: the four stores, the cluster, the dashboard server, the receiver of the notices, the
//     issuer of the people, and the model, which is a recording.
//   - live_test.go is where a maintainer runs it by hand, on a site that is up: a real cluster, a real model
//     and people.
//   - leg_b_test.go, leg_c_test.go and leg_d_test.go are those of own stores, of a contributor and of the index
//     and the gate, and leg_f_test.go has the steps of leg A that an optional provider serves, with the map of
//     that provider. Leg E is in lab/eval/accept, since nothing outside lab/ imports it.
//
// make leg-a to make leg-f run them, make acceptance all of them, and make leg-a-live and make leg-e-live what
// needs a site, models and people.
package acceptance

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"
)

// Role is what a script calls a part of a site.
type Role string

// The roles. OnCall and Chat may have no row: nobody is paged then, and nobody talks in a thread.
const (
	People      Role = "people"      // lets the people of the site in
	Alerts      Role = "alerts"      // reads what the alert router posts
	Deployments Role = "deployments" // reads what a pipeline says that it changed
	Findings    Role = "findings"    // reads what the scanners found
	Model       Role = "model"       // reaches the model
	Harness     Role = "harness"     // does the investigations of the pillar incident
	Logs        Role = "logs"        // the tool with which a run reads the logs
	Runbooks    Role = "runbooks"    // the tool with which a run reads a runbook
	Cluster     Role = "cluster"     // the tool with which a run reads the cluster
	Executor    Role = "executor"    // writes to the cluster
	Leases      Role = "leases"      // gets the credential for one write
	Notices     Role = "notices"     // sends a notice out
	Annotations Role = "annotations" // marks the graphs of the dashboards
	OnCall      Role = "onCall"      // pages the person on call
	Chat        Role = "chat"        // carries a thread
)

// Roles returns every role.
func Roles() []Role {
	return []Role{People, Alerts, Deployments, Findings, Model, Harness, Logs, Runbooks, Cluster, Executor, Leases, Notices, Annotations, OnCall, Chat}
}

// ProviderMap is a file of providers/.
type ProviderMap struct {
	Name string `yaml:"name"`
	// Rows has the id of the row of each role, "" where none is bound.
	Rows map[Role]string `yaml:"rows"`
	// Bundles are the optional ones that the operator appends to the profile, none in the default map.
	Bundles []string `yaml:"bundles"`
	// Layer is what the operator writes behind the layer of the installation, a template of the addresses
	// of the site, and Secrets what the operator puts once the site is up.
	Layer   string   `yaml:"layer"`
	Secrets []Secret `yaml:"secrets"`
	// Scanners are the two families of what a cluster is scanned with.
	Scanners []Scanner `yaml:"scanners"`
	// Recordings is the directory with what the model says to this map, from where the file is.
	Recordings string `yaml:"recordings"`
	// Live is a site that is up, nil for a map that a replay runs with.
	Live *Live `yaml:"live"`

	dir string
}

// Secret is one of the tenant, in the scope of a plugin. Its text is Value, a template as Layer is, or a new
// service token with Scope.
type Secret struct {
	Scope string `yaml:"scope"`
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
	Token string `yaml:"token"`
}

// Scanner is one family. File is what it found, from where the map is: the reports that it keeps in the
// cluster, or the file that it writes.
type Scanner struct {
	Name   string `yaml:"name"`
	Format string `yaml:"format"`
	File   string `yaml:"file"`
	// Reports says that the file is a list of objects of the cluster, by their paths there.
	Reports bool `yaml:"reports"`
}

// Read reads a provider map and refuses one that leaves a role out or has another one.
func Read(file string) (*ProviderMap, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	m := &ProviderMap{dir: filepath.Dir(file)}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(m); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	var bad []error
	if m.Name == "" {
		bad = append(bad, errors.New("it has no name"))
	}
	for _, r := range Roles() {
		if row, there := m.Rows[r]; !there {
			bad = append(bad, fmt.Errorf("it does not say which row has the role %s", r))
		} else if row == "" && r != OnCall && r != Chat {
			bad = append(bad, fmt.Errorf("no row has the role %s", r))
		}
	}
	for _, r := range slices.Sorted(maps.Keys(m.Rows)) {
		if !slices.Contains(Roles(), r) {
			bad = append(bad, fmt.Errorf("%s is no role", r))
		}
	}
	if m.Live != nil {
		bad = append(bad, m.Live.check())
	}
	if err := errors.Join(bad...); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

// Live is a site that is up, for a run that a maintainer starts (live_test.go). A file is named from where the
// map is.
type Live struct {
	// API is the address of the public listener.
	API string `yaml:"api"`
	// Ctl is the aiopsctl of the release, and Home its home, whose profile cli lists aiops-stack-cli.
	Ctl  string `yaml:"aiopsctl"`
	Home string `yaml:"home"`
	// Tokens has the file with the token of each person, by the part that it has: admin, operator, approver.
	Tokens map[string]string `yaml:"tokens"`
	// Agents are the ids of the host and of the cluster in the fleet, "" for the one that joins in the run.
	Agents struct {
		Host    string `yaml:"host"`
		Cluster string `yaml:"cluster"`
	} `yaml:"agents"`
	// Workload is the entity that breaks, such as workload:prod/shop/Deployment/web.
	Workload string `yaml:"workload"`
	// Commands are what is run for a step on the machine of the maintainer: one for each of Steps. A step with
	// none is for a person, whom the run tells when it is time.
	Commands map[string][]string `yaml:"commands"`
	// Signals says how to see each signal of the host where the dashboards read it.
	Signals map[string]Look `yaml:"signals"`
	// Latencies says where the metrics store answers a query, written as {{.Query}}, about the series that the
	// kernel writes of itself. With no url a person reads the latencies there.
	Latencies Look `yaml:"latencies"`
	// Reader is a file with the connection string of the login of the dashboards, "" for a site whose
	// dashboards a person looks at.
	Reader string `yaml:"reader"`
	// Weights is the model that answers, as "<repository>@<revision> <licence>", or its name for one that is
	// not served locally. It is in the record, and no answer of a model has a threshold here.
	Weights string `yaml:"weights"`
	// Patience is the least that each wait lasts: the shortest alert of the release holds for minutes.
	Patience time.Duration `yaml:"patience"`
}

// Look is a request whose answer has to match Finds. {{.Host}} in each of them is the id of the agent, and
// {{.From}} and {{.To}} are the last hour in milliseconds.
type Look struct {
	URL   string `yaml:"url"`
	Body  string `yaml:"body"`  // JSON for a route that takes a POST, "" for a GET
	Token string `yaml:"token"` // a file, "" for none
	CA    string `yaml:"ca"`    // a file, "" for the authorities of the system
	Finds string `yaml:"finds"`
}

// Steps are what happens on the estate in a run, in the order of the script.
func Steps() []string {
	return []string{"join-host", "join-cluster", "deploy", "break-workload", "heal-workload", "scan", "break-host", "heal-host"}
}

func (l *Live) check() error {
	var bad []error
	for name, is := range map[string]string{"api": l.API, "aiopsctl": l.Ctl, "home": l.Home, "workload": l.Workload, "weights": l.Weights} {
		if is == "" {
			bad = append(bad, fmt.Errorf("live.%s is empty", name))
		}
	}
	for _, who := range []string{"admin", "operator", "approver"} {
		if l.Tokens[who] == "" {
			bad = append(bad, fmt.Errorf("live.tokens has no file of the %s", who))
		}
	}
	for step := range l.Commands {
		if !slices.Contains(Steps(), step) {
			bad = append(bad, fmt.Errorf("live.commands: %s is no step", step))
		}
	}
	for _, signal := range Signals() {
		if l.Signals[signal].URL == "" || l.Signals[signal].Finds == "" {
			bad = append(bad, fmt.Errorf("live.signals does not say how to see the %s", signal))
		}
	}
	return errors.Join(bad...)
}

// Signals are the four of a host.
func Signals() []string { return []string{"metrics", "logs", "traces", "profiles"} }

// At is the path of a file that the map names.
func (m *ProviderMap) At(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(m.dir, name)
}
