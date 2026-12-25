// SPDX-License-Identifier: Apache-2.0

package commandplugin_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
)

// Purge answers pg after the rule of a request that every provider keeps.
func (s *stub) Purge(ctx context.Context, r operations.PurgeRequest) (operations.Purged, error) {
	return s.pg, errors.Join(s.record(ctx, r), operations.PurgeForm(r))
}

// --external-cleared is written once for each namespace that the operator cleared by hand, and
// the request holds the names in that order (ADR-042 decision 11).
func TestPurgeNamesWhatTheOperatorCleared(t *testing.T) {
	s := &stub{pg: operations.Purged{Scope: "acme/ledger", Namespaces: []wire.Namespace{{Kind: "external", Name: "metrics"}}}}
	rec := world(t, s)
	code, _, errOut := dispatch(t, rec, "plugin", "purge", "acme/ledger", "--confirm", "--external-cleared", "metrics", "--external-cleared", "logs")
	if code != 0 || errOut != "purged external metrics\n" {
		t.Fatalf("plugin purge: exit %d, stderr %q", code, errOut)
	}
	if q, _ := s.last().(operations.PurgeRequest); !slices.Equal(q.ExternalCleared, []string{"metrics", "logs"}) {
		t.Errorf("the request names %q, want metrics and logs", q.ExternalCleared)
	}
}

// plugin purge calls Purge with the home, the profile, the scope and the two waits, and
// prints a line for each namespace that was dropped, on stderr as plugin remove prints. With
// no --confirm it exits 2 and says what it would drop, and any other error exits 1 (ADR-061
// decision 86).
func TestPurgePrintsWhatWasDropped(t *testing.T) {
	s := &stub{pg: operations.Purged{Scope: "acme/ledger", Namespaces: []wire.Namespace{{Kind: "schema", Name: "acme__ledger"}, {Kind: "kv", Name: "acme/ledger\x1b[2K"}}}}
	rec := world(t, s)
	code, out, errOut := dispatch(t, rec, "plugin", "purge", "acme/ledger", "--confirm", "--profile", "dev", "--connect-wait", "5s", "--wait", "1m")
	if want := "purged schema acme__ledger\npurged kv \"acme/ledger\\x1b[2K\"\n"; code != 0 || out != "" || errOut != want {
		t.Errorf("plugin purge: exit %d, stdout %q, stderr %q; want stderr %q", code, out, errOut, want)
	}
	q, _ := s.last().(operations.PurgeRequest)
	if q.Env == nil || q.Progress == nil {
		t.Errorf("the request holds no caller: %+v", q)
	}
	q.Caller = operations.Caller{}
	if want := (operations.PurgeRequest{Home: "/site", Profile: "dev", Scope: "acme/ledger", Confirm: true, ConnectWait: 5 * time.Second, Wait: time.Minute}); fmt.Sprintf("%+v", q) != fmt.Sprintf("%+v", want) {
		t.Errorf("request %+v, want %+v", q, want)
	}

	for _, c := range []struct {
		argv []string
		says string
	}{
		{[]string{"plugin", "purge", "acme/ledger"}, "plugin purge drops the durable data of acme/ledger, which cannot be recovered"},
		{[]string{"plugin", "purge", "--confirm"}, "takes 1 arguments, not 0"},
		{[]string{"plugin", "purge", "acme/ledger", "--confirm", "--wait", "soon"}, "take a duration"},
		{[]string{"plugin", "purge", "acme/ledger", "--confirm", "--tenant", "default"}, "tenant"}, // from S4b
	} {
		code, out, errOut := dispatch(t, rec, c.argv...)
		if code != 2 || out != "" || !strings.Contains(errOut, c.says) || !strings.Contains(errOut, "usage: aiopsctl plugin purge <id> [--confirm]") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want the usage error %q", c.argv, code, out, errOut, c.says)
		}
	}

	s.pg = operations.Purged{}
	for _, err := range []error{fmt.Errorf("%w: nothing is recorded for acme/ledger", operations.ErrRefused), operations.NotPurged("acme/ledger", operations.VerdictUnknown)} {
		s.err = err
		if code, out, errOut := dispatch(t, rec, "plugin", "purge", "acme/ledger", "--confirm"); code != 1 || out != "" || errOut != "aiopsctl: plugin purge: "+err.Error()+"\n" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit 1 with it", err, code, out, errOut)
		}
	}
}
