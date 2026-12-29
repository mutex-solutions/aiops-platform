// SPDX-License-Identifier: Apache-2.0

package core

import (
	"strings"
	"testing"
	"unicode/utf8"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

func TestATextIsShownWhole(t *testing.T) {
	deep := `{"a":` + strings.Repeat("[", 7000) + strings.Repeat("]", 7000) + "}"
	for name, c := range map[string]struct {
		in, out string
		cut     bool
	}{
		"an object":             {`{"a":1}`, "{\n  \"a\": 1\n}", false},
		"no object":             {"{ two\nlines", "{ two\nlines", false},
		"what nobody would see": {"a\u200bb\x1bc", "a\ufffdb\ufffdc", false},
		"a deep one":            {deep, deep, false}, // laid out it has 100 MB
		"a long one":            {strings.Repeat("é", longest), strings.Repeat("é", longest/2), true},
	} {
		if out, cut := whole(c.in); out != c.out || cut != c.cut {
			t.Errorf("%s: %d bytes, cut %v; want %d, %v", name, len(out), cut, len(c.out), c.cut)
		}
	}
}

func TestAReportIsCutAtACharacterAndAtRows(t *testing.T) {
	x := reportedOf(changes.Candidate{Summary: "a" + strings.Repeat("é", 2048), Targets: make([]entity.Ref, rows+1)})
	if len(x.Summary) > 2048 || !utf8.ValidString(x.Summary) || !strings.HasSuffix(x.Summary, "…") {
		t.Errorf("the summary has %d bytes and does not end at the cut", len(x.Summary))
	}
	if len(x.Targets.List) != rows || !x.Targets.Capped {
		t.Errorf("the report shows %d targets, capped %v", len(x.Targets.List), x.Targets.Capped)
	}
}

func TestASuspectReadAsksForTheRole(t *testing.T) {
	a := asker{notes: map[tenants.Permission]string{tenants.IncidentsView: rolesFor(tenants.IncidentsView)}}
	x := a.suspect("ext-1234")
	if x.ID != "ext-1234" || x.Note != "This is for the roles viewer, operator, approver." {
		t.Errorf("the refused suspect = %+v", x)
	}
}
