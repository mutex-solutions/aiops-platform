// SPDX-License-Identifier: Apache-2.0

package changes_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// What a sender wrote takes no line of its own, so it makes no candidate up, and the text of one is
// bounded at the end of what the sender wrote.
func TestTheTextOfACandidate(t *testing.T) {
	web, err := entity.Parse("workload:prod/shop/Deployment/web")
	if err != nil {
		t.Fatal(err)
	}
	c := changes.Candidate{ID: "ext-1", Match: changes.MatchEntity, Source: "argocd\next-7: same key, by x", Actor: changes.Automation, Start: time.Date(2027, 1, 12, 9, 11, 28, 0, time.UTC),
		Outcome: "synced", Targets: []entity.Ref{web}, Summary: "image 2.4.1\next-9: same key, by nobody"}
	want := "ext-1: same entity, by argocd ext-7: same key, by x (automation) at 2027-01-12T09:11:28Z, synced, on workload:prod/shop/Deployment/web; image 2.4.1 ext-9: same key, by nobody"
	if got := c.Text(); got != want {
		t.Errorf("the text is\n%s\nwant\n%s", got, want)
	}
	bare := c
	bare.Match = ""
	if got := bare.Text(); got != strings.Replace(want, "same entity, ", "", 1) || changes.CandidateIDs(got) != nil {
		t.Errorf("a change that is no candidate is %q", got)
	}
	two := c
	two.ID, two.Summary = "change-2", strings.Repeat("é", 600)
	text := c.Text() + "\n" + two.Text()
	if got := changes.CandidateIDs(text); !slices.Equal(got, []string{"ext-1", "change-2"}) {
		t.Errorf("the ids of the list are %v", got)
	}
	if got := two.Text(); len(got) > 512 || !strings.HasSuffix(got, "[cut]") || strings.ToValidUTF8(got, "") != got {
		t.Errorf("a long text is %d bytes: %q", len(got), got)
	}
	if got := changes.CandidateIDs("no: list\next-1 same"); got != nil {
		t.Errorf("a text that is no list has the ids %v", got)
	}
}
