// SPDX-License-Identifier: Apache-2.0

package fleet_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
)

// TestARestoredRevisionIsANewOne: an older revision is checked again and published as the next
// one, an agent that runs its content does not reload, and the chain says what was restored.
func TestARestoredRevisionIsANewOne(t *testing.T) {
	p := &templates{}
	s := newSite(t, p.rows("1"))
	p.set(func(v fleettemplates.Values) (string, error) {
		if v.Fields["text"] == `"bad"` {
			return "}", nil
		}
		return "text = " + v.Fields["text"], nil
	})
	put := func(text string) {
		t.Helper()
		if _, err := s.fleet.PutPipeline(s.as(acme), fleet.Pipeline{Document: features("all", nil, map[string]any{"pipe": map[string]any{"text": text}})}, false); err != nil {
			t.Fatal(err)
		}
	}
	id := s.enrol("one")
	put("first")
	first := s.poll(id, "")
	put("second")
	if s.poll(id, first.Hash).NotModified {
		t.Fatal("the second revision did not reach the agent")
	}
	if r, err := s.fleet.Restore(s.as(acme), "all", 1, true); err != nil || r.Number != 3 || r.Parsed < 1 {
		t.Errorf("the validation of a restore = %+v, %v; want revision 3 composed", r, err)
	}
	if n := s.held(acme, "SELECT count(*)::text FROM pipeline_revision"); !slices.Equal(n, []string{"2"}) {
		t.Errorf("the validation left %s revisions", n)
	}
	r, err := s.fleet.Restore(s.as(acme), "all", 1, false)
	if err != nil || r.Number != 3 || r.Document.Features["pipe"]["text"] != "first" {
		t.Fatalf("Restore = %+v, %v; want the first document as revision 3", r, err)
	}
	if got := s.poll(id, first.Hash); !got.NotModified {
		t.Errorf("the agent that runs the restored content gets %+v, want no reload", got)
	}
	if got := s.held(acme, "SELECT concat_ws(' ', revision, operation) FROM pipeline_revision ORDER BY revision"); !slices.Equal(got, []string{"1 create", "2 update", "3 restore"}) {
		t.Errorf("the revisions are %q", got)
	}
	page, err := s.chain.Export(s.as(acme), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	if last := page.Events[len(page.Events)-1]; last.Action != fleet.RevisionMade || last.Detail["revision"] != "3" || last.Detail["restored"] != "1" {
		t.Errorf("the chain ends with %+v, want the restore and what it restored", last)
	}

	// What composed once may compose no more.
	p.set(func(fleettemplates.Values) (string, error) { return "}", nil })
	if _, err := s.fleet.Restore(s.as(acme), "all", 2, false); !errors.Is(err, fleet.ErrRefused) {
		t.Errorf("a restore of a document that composes no more = %v, want ErrRefused", err)
	}
	all, err := s.fleet.Revisions(s.as(acme), "all", 0, 10)
	var got []string
	for _, r := range all {
		text, _ := r.Document.Features["pipe"]["text"].(string)
		got = append(got, text)
	}
	if err != nil || strings.Join(got, " ") != "first second first" || all[0].Number != 3 {
		t.Errorf("the history is %q, %v; want three revisions, the newest first", got, err)
	}
	if older, err := s.fleet.Revisions(s.as(acme), "all", 3, 1); err != nil || len(older) != 1 || older[0].Number != 2 {
		t.Errorf("the page before revision 3 = %+v, %v", older, err)
	}
}
