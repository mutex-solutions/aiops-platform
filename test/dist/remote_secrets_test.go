// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"net/url"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// The operator's write of a secret for remote plugins on the built binary (ADR-065 decision
// 14): a remote plugin writes none, so the route of admin-api is how one gets there.

// operatedSite is a remoteSite whose administrator ann writes secrets through admin-api.
type operatedSite struct {
	*remoteSite
	ann harness.Operator
}

func newOperatedSite(t *testing.T, ids ...string) *operatedSite {
	t.Helper()
	s := &operatedSite{remoteSite: newRemoteSite(t, ids...)}
	s.ann = s.people.At(s.p, "default", "ann")
	s.settles("the administrator of the tenant", func() (bool, error) {
		code, _ := s.ann.Ask("GET /v1/admin/bindings", "")
		return code == 200, nil
	})
	return s
}

// operates makes one request on the secrets of a scope.
func (s *operatedSite) operates(method, scope, name, body string, code int, answer string) {
	s.t.Helper()
	path := " /v1/admin/secrets/" + url.PathEscape(scope)
	if name != "" {
		path += "/" + url.PathEscape(name)
	}
	if got, text := s.ann.Ask(method+path, body); got != code || strings.TrimSpace(text) != answer {
		s.t.Errorf("%s%s = %d %q, want %d %q", method, path, got, text, code, answer)
	}
}

func (s *operatedSite) reads(id, name, want string) {
	s.t.Helper()
	s.wants(id, call{Op: "secrets.get", Key: name}, want)
}

// A remote plugin reads the secret that an operator wrote in the scope of its artifact, with no
// restart, and the one that is there now. Another plugin of the same code does not.
func TestARemotePluginReadsItsOwnSecret(t *testing.T) {
	s := newOperatedSite(t, callbacksA, callbacksB)
	s.reads(callbacksA, "token", "not found")
	s.operates("PUT", callbacksA, "token", "of a", 204, "")
	s.reads(callbacksA, "token", "of a")
	s.reads(callbacksB, "token", "not found")
	s.operates("PUT", callbacksB, "token", "of b", 204, "")
	s.operates("PUT", callbacksA, "token", "of a, again", 204, "")
	s.reads(callbacksA, "token", "of a, again")
	s.reads(callbacksB, "token", "of b")
	s.operates("GET", callbacksA, "", "", 200, `{"names":["token"]}`)
	s.operates("DELETE", callbacksA, "token", "", 204, "")
	s.reads(callbacksA, "token", "not found")
	s.reads(callbacksB, "token", "of b")
}

// The secret that an operator wrote for a remote plugin is of the scope of its artifact, so a
// removal of the plugin keeps it and the purge of the scope drops it, and no other.
func TestPurgeRemovesARemoteScopesSecret(t *testing.T) {
	s := newOperatedSite(t, callbacksA, callbacksB)
	for _, id := range []string{callbacksA, callbacksB} {
		s.operates("PUT", id, "token", "of "+id, 204, "")
	}
	s.reads(callbacksA, "token", "of "+callbacksA)
	other := s.data(callbacksB)
	s.row("disable", remoteRow(callbacksA))
	s.plugin("remove", callbacksA)
	s.presents("after the removal", callbacksA, residue.Secret)
	s.purges(callbacksA, "blob "+callbacksA, "kv "+callbacksA, "secrets "+callbacksA)
	s.leaves("after the purge", callbacksA)
	s.operates("GET", callbacksA, "", "", 200, `{"names":[]}`)
	s.ids = []string{callbacksB}
	if changed := residue.Changed(other, s.data(callbacksB)); len(changed) != 0 {
		t.Errorf("the purge of %s changed what %s holds:\n%s", callbacksA, callbacksB, strings.Join(changed, "\n"))
	}
	s.reads(callbacksB, "token", "of "+callbacksB)
}
