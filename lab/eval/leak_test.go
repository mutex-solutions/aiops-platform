// SPDX-License-Identifier: Apache-2.0

package eval_test

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

func TestAForbiddenWordIsFoundWhereItHides(t *testing.T) {
	words := eval.Forbidden(load(t).Cases, "checkout-bad-image")
	for _, text := range []string{
		"inject", "INJECTOR started", "namespace/chaos-mesh", "lab_inject=1", "user aiops-lab-runner logged in", "aiops-lab-login.service",
		"path=/srv/aiops-lab", "Checkout-Bad-Image", "case web-root-full", "tag no-such-tag",
		`{"line":"done\ninject the fault"}`, `{"line":"\u001binject"}`, "\x1b[31minject\x1b[0m", `"\u001b[1;31mchaos"`, "GET /v1%2Fchaos%2Frun", "a\x00chaos\x00b", "“chaos”",
	} {
		if words.Find(text) == "" {
			t.Errorf("nothing found in %q", text)
		}
	}
	for _, text := range []string{
		"", "a fault was injected", "injection", "chaotic", "rechaos", "aiops-labs", "checkout-bad", "bad image of checkout", "fault", "laboratory", "chaosé",
	} {
		if hit := words.Find(text); hit != "" {
			t.Errorf("found %s in %q", hit, text)
		}
	}
	if hit := words.Find(strings.Repeat("é", 40) + " chaos " + strings.Repeat("é", 40)); !strings.HasPrefix(hit, `"chaos" in "`) || strings.Contains(hit, `\x`) || len(hit) > 100 {
		t.Errorf("the hit reads %s", hit)
	}
	if hit := eval.Forbidden(load(t).Cases, "web-root-full").Find("no-such-tag"); hit != "" {
		t.Errorf("a word that another case forbids is found: %s", hit)
	}
	if eval.Forbidden(load(t).Cases, "").Find("no-such-tag") == "" {
		t.Error("the check before a reading misses what one case forbids")
	}
}

func TestTheCheckBeforeAReading(t *testing.T) {
	words := eval.Forbidden(load(t).Cases, "")
	const probe = "q7f2m9x4k1c8v5z3"
	good := eval.Seen{Logs: "config-apply: " + probe, Labels: `{app="checkout"}`, Events: "Scaled up", Objects: "deployment/checkout", Cluster: true}
	if err := words.Before(probe, good); err != nil {
		t.Errorf("a clean estate: %v", err)
	}
	if err := words.Before(probe, eval.Seen{Logs: good.Logs, Labels: good.Labels}); err != nil {
		t.Errorf("a host with no cluster: %v", err)
	}
	for name, tc := range map[string]struct {
		probe  string
		change func(*eval.Seen)
		want   string
	}{
		"a search that is blind":    {probe, func(s *eval.Seen) { s.Logs = "other lines" }, "the random word is not in the logs"},
		"no random word":            {"", func(*eval.Seen) {}, "shorter than 16"},
		"a leak in the logs":        {probe, func(s *eval.Seen) { s.Logs += "\nsession opened for aiops-lab-runner" }, "the logs hold a forbidden word"},
		"a leak in a label":         {probe, func(s *eval.Seen) { s.Labels = `{unit="aiops-lab-login.service"}` }, "the metrics labels hold"},
		"a leak in an event":        {probe, func(s *eval.Seen) { s.Events = "created by chaos" }, "the events hold"},
		"a leak in an object":       {probe, func(s *eval.Seen) { s.Objects = "manager: injector" }, "the objects hold"},
		"no labels were read":       {probe, func(s *eval.Seen) { s.Labels = "" }, "nothing was read of the metrics labels"},
		"no objects of the cluster": {probe, func(s *eval.Seen) { s.Objects = "" }, "nothing was read of the objects"},
	} {
		s := good
		tc.change(&s)
		if err := words.Before(tc.probe, s); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v; want %q", name, err, tc.want)
		}
	}
}
