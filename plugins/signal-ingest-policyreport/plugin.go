// SPDX-License-Identifier: Apache-2.0

// Package signalingestpolicyreport is the row signal-ingest-policyreport of the Compliance pillar:
// the contribution to signals that reads what the scanners of a cluster found (05-c3-pillars.md
// section 7; ADR-018). The payload is findings/1, which aiopsctl findings push sends for one scope
// at a time, with the reports of the scanner in it: PolicyReport and ClusterPolicyReport of the
// group wgpolicyk8s.io, Report and ClusterReport of openreports.io, and the results of Kubescape.
//
// Each result on each resource is one signal: a rule that passes is resolved, and so is one that a
// person excepted, which says so and is no pass. Whether a finding that a listing leaves out is gone
// is for compliance to say, by CompleteSnapshot, which is the word of the sender.
package signalingestpolicyreport

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the row registers under.
const (
	ID   = "aiops/signal-ingest-policyreport"
	Name = "policyreport"
)

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{signals.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return signals.Key.Of(c).Register(c, Name, signals.Reader(c, &signals.RouteList{Routes: []signals.Route{
			{Family: "findings", Auth: signals.Bearer(), DefaultLabelMap: signals.SameNames()}}}, parse))
	},
})

// push is findings/1 (ADR-018 decision 3).
type push struct {
	Schema   string            `json:"schema"`
	Cluster  string            `json:"cluster"`
	Scanner  string            `json:"scanner"`
	Scope    string            `json:"scope"`
	Complete bool              `json:"complete"`
	TakenAt  time.Time         `json:"takenAt"`
	Format   string            `json:"format"`
	Items    []json.RawMessage `json:"items"`
}

// found is one result on one resource.
type found struct {
	signals.FindingDetail
	kind, namespace, name string
}

func parse(raw *signals.RawGroup) (*signals.Parsed, error) {
	bad := func(what string) (*signals.Parsed, error) { return nil, fmt.Errorf("%w: %s", signals.ErrPayload, what) }
	var p push
	if err := signals.Decode(raw.Body, &p); err != nil {
		return nil, err
	}
	switch {
	case p.Schema != "findings/1":
		return bad("its schema is not findings/1")
	case p.Cluster == "" || p.Scanner == "" || p.Scope == "" || p.TakenAt.IsZero():
		return bad("it does not say of which cluster, scanner and scope it is, and when it was taken")
	}
	out := &signals.Parsed{CompleteSnapshot: p.Complete, Snapshot: &signals.Snapshot{Cluster: p.Cluster, Scanner: p.Scanner, Scope: p.Scope, TakenAt: p.TakenAt.UTC()}}
	if p.Scope == signals.IndexScope {
		for _, item := range p.Items {
			var scope string
			if err := signals.Decode(item, &scope); err != nil || scope == "" {
				return bad("an item of the index is no scope")
			}
			out.Snapshot.Scopes = append(out.Snapshot.Scopes, scope)
		}
		return out, nil
	}
	read := map[string]func([]byte) ([]found, error){"wgpolicy": report, "openreports": report, "kubescape": scan}[p.Format]
	if read == nil {
		return bad("its format is none of wgpolicy, openreports and kubescape")
	}
	at := map[string]int{}
	for i, item := range p.Items {
		list, err := read(item)
		if err != nil {
			return nil, fmt.Errorf("items[%d]: %w", i, err)
		}
		for _, f := range list {
			s := f.signal(p)
			// Two results of one rule on one resource are one finding, with the worse result.
			if j, twice := at[s.SourceID]; !twice {
				at[s.SourceID] = len(out.Signals)
				out.Signals = append(out.Signals, s)
			} else if rank(s.Finding.Result, s.Finding.Excepted) < rank(out.Signals[j].Finding.Result, out.Signals[j].Finding.Excepted) {
				out.Signals[j] = s
			}
		}
	}
	if err := out.Check(); err != nil {
		return nil, err
	}
	return out, nil
}

// rank orders the results of a rule, the worst first, and is -1 for no result. After an error
// nobody knows, so a finding that was open stays open. An exception is worse than a pass.
func rank(result string, excepted bool) int {
	if excepted {
		return 5 // behind warn
	}
	return 2 * slices.Index([]string{"fail", "error", "warn", "pass", "skip"}, result)
}

// signal gives a finding its fingerprint: the cluster, the scanner, the rule and the resource
// (ADR-018 decision 6).
func (f found) signal(p push) signals.Signal {
	f.Resource = f.namespace + "/" + f.kind + "/" + f.name
	sum := sha256.Sum256([]byte(strings.Join([]string{p.Cluster, p.Scanner, f.Rule, f.Resource}, "\x00")))
	id := hex.EncodeToString(sum[:16])
	state := signals.Firing
	if f.Result == "pass" || f.Result == "skip" {
		state = signals.Resolved
	}
	labels := map[string]string{"cluster": p.Cluster, "scanner": p.Scanner, "rule": f.Rule}
	if f.namespace != "" {
		labels["namespace"] = f.namespace
	}
	return signals.Signal{Kind: signals.Finding, State: state, SourceID: id, IdempotencyKey: id, Labels: labels, StartsAt: p.TakenAt.UTC(), Finding: &f.FindingDetail}
}

// object is a reference to a resource, as a report has it.
type object struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// report reads a report of either group. The kinds have other names in each, and a finding needs
// the same fields of both; the resources of a result are the subjects of the later form.
func report(item []byte) (out []found, err error) {
	var r struct {
		Metadata struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"metadata"`
		Scope   *object `json:"scope"`
		Results []struct {
			Policy     string   `json:"policy"`
			Rule       string   `json:"rule"`
			Result     string   `json:"result"`
			Severity   string   `json:"severity"`
			Message    string   `json:"message"`
			Resources  []object `json:"resources"`
			Subjects   []object `json:"subjects"`
			Properties struct {
				Exceptions any `json:"exceptions"` // the names of those that Kyverno skipped it for
			} `json:"properties"`
		} `json:"results"`
	}
	if err := signals.Decode(item, &r); err != nil {
		return nil, err
	}
	for i, x := range r.Results {
		on := append(x.Resources, x.Subjects...)
		if len(on) == 0 && r.Scope != nil {
			on = []object{*r.Scope}
		}
		rule := strings.Trim(x.Policy+"/"+x.Rule, "/")
		if rank(x.Result, false) < 0 || rule == "" || len(on) == 0 {
			return nil, fmt.Errorf("%w: results[%d] has no result of the list, no rule or no resource", signals.ErrPayload, i)
		}
		excepted := x.Result == "skip" && x.Properties.Exceptions != nil && x.Properties.Exceptions != ""
		for _, o := range on {
			// A resource of a cluster has no namespace, and one of a namespaced report that says none
			// is in that of the report.
			out = append(out, found{signals.FindingDetail{Rule: rule, Policy: x.Policy, Result: x.Result, Severity: x.Severity, Message: x.Message, Excepted: excepted}, o.Kind, cmp.Or(o.Namespace, r.Metadata.Namespace), o.Name})
		}
	}
	return out, nil
}

// scan reads the results of Kubescape for one resource, whose id is
// "<group>/<version>/<namespace>/<kind>/<name>". The name of a control stays out: it is that of the
// framework which the scan ran with, and some frameworks may not be quoted (ADR-018 decision 12).
func scan(item []byte) (out []found, err error) {
	var r struct {
		ResourceID string `json:"resourceID"`
		Controls   []struct {
			ID       string `json:"controlID"`
			Severity string `json:"severity"`
			Status   struct {
				Status string `json:"status"`
				Sub    string `json:"subStatus"`
				Info   string `json:"info"`
			} `json:"status"`
		} `json:"controls"`
	}
	if err := signals.Decode(item, &r); err != nil {
		return nil, err
	}
	id := strings.Split(r.ResourceID, "/")
	if len(id) < 3 {
		return nil, fmt.Errorf("%w: it has no id of a resource", signals.ErrPayload)
	}
	id = id[len(id)-3:]
	for i, x := range r.Controls {
		result := map[string]string{"passed": "pass", "failed": "fail", "skipped": "skip", "irrelevant": "skip"}[x.Status.Status]
		if result == "" || x.ID == "" {
			return nil, fmt.Errorf("%w: controls[%d] has no id, or no status of the list", signals.ErrPayload, i)
		}
		excepted := result == "pass" && x.Status.Sub == "w/exceptions" // it failed, and the scan calls that passed
		if excepted {
			result = "skip"
		}
		out = append(out, found{signals.FindingDetail{Rule: x.ID, Result: result, Severity: x.Severity, Message: x.Status.Info, Excepted: excepted}, id[1], id[0], id[2]})
	}
	return out, nil
}
