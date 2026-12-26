// SPDX-License-Identifier: Apache-2.0

package compliance_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{compliance.Key}, Provide: func(c *kernel.Context) error { return compliance.Key.Provide(c, nil) }})
}

func TestRiskRequest(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	good := compliance.RiskRequest{Finding: "f", Risk: compliance.Accept, Reason: "the node is\nretired next week", Expires: now.Add(time.Hour)}
	if err := good.Check(now); err != nil {
		t.Errorf("a request: %v", err)
	}
	for what, change := range map[string]func(*compliance.RiskRequest){
		"no finding":     func(r *compliance.RiskRequest) { r.Finding = "" },
		"another risk":   func(r *compliance.RiskRequest) { r.Risk = "ignore" },
		"no reason":      func(r *compliance.RiskRequest) { r.Reason = " " },
		"a long reason":  func(r *compliance.RiskRequest) { r.Reason = strings.Repeat("x", 2001) },
		"a control":      func(r *compliance.RiskRequest) { r.Reason = "a\x00b" },
		"no end":         func(r *compliance.RiskRequest) { r.Expires = time.Time{} },
		"an end of old":  func(r *compliance.RiskRequest) { r.Expires = now },
		"an end too far": func(r *compliance.RiskRequest) { r.Expires = now.Add(367 * 24 * time.Hour) },
	} {
		r := good
		if change(&r); !errors.Is(r.Check(now), compliance.ErrRequest) {
			t.Errorf("%s is let through", what)
		}
	}
	d := compliance.Decision{RiskRequest: good, Standing: compliance.Signed}
	if !d.Holds(now) || d.Holds(good.Expires) {
		t.Error("a signed acceptance holds until it expires, and no longer")
	}
	d.Risk = compliance.Avoid
	if d.Holds(now) {
		t.Error("a risk that is avoided keeps its finding in the score")
	}
}

func TestIDs(t *testing.T) {
	for id, want := range map[string]bool{"workload-03": true, "supply-10": true, "Workload-03": false, "workload-3": false, "host-01": false, "": false, "workload-03 ": false} {
		if r, err := compliance.Ref(id); compliance.ValidID(id) != want || (err == nil) != want || want && r.String() != "control:"+id {
			t.Errorf("the id %q is one: %v, and its key %v, %v; want %v", id, !want, r, err, want)
		}
	}
	if (compliance.Filter{}).Page() != 100 || (compliance.Filter{Limit: 5000}).Page() != 1000 {
		t.Error("a page is 100 findings, and 1000 at most")
	}
}
