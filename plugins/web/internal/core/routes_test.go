// SPDX-License-Identifier: Apache-2.0

package core

import (
	nethttp "net/http"
	"slices"
	"strings"
	"testing"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The routes that ask for no identity are six and no other: the consumer binding of tenantMint would let the
// row have more (ADR-072 decision 9). Every other one names a permission and lands.
func TestTheRoutesThatAskForNoIdentity(t *testing.T) {
	want := []string{"GET /{$}", "GET /ui/{$}", "GET /ui/sign-in", "GET /ui/sign-in/back", "POST /ui/sign-out", "GET /ui/assets/{file}"}
	for _, on := range []bool{false, true} {
		var open []string
		for _, r := range (&row{cfg: Config{Administration: on}}).routes() {
			switch {
			case r.Permission == "":
				open = append(open, r.Pattern)
			case r.Landing != root || r.Mint != nil:
				t.Errorf("%s: a page lands at %s and brings no mint", r.Pattern, root)
			}
			p := tenants.ManagePlugins
			if strings.Contains(r.Pattern, adminSecretsPath) {
				p = tenants.SecretsWrite
			}
			if strings.Contains(r.Pattern, "/ui/admin/") && (!on || r.Listener != httpdef.Public || r.Permission != p) {
				t.Errorf("%s: an administration page is public, off by default, and asks for %s", r.Pattern, p)
			}
		}
		if !slices.Equal(open, want) {
			t.Errorf("with administration = %t, the open routes are %q, want %q", on, open, want)
		}
	}
}

func TestASignInSendsNobodyAway(t *testing.T) {
	for to, ok := range map[string]bool{
		"/ui/now": true, "/ui/incidents/a-1?after=3": true, "/ui/": true,
		"": false, "/": false, "/v1/incidents": false, "//example.com/ui/": false, "https://example.com/ui/now": false,
		"/ui/../v1/incidents": false, "/ui/%2e%2e/v1": false, "/ui/..%2f..%2fv1": false, `/ui/\example.com`: false, "/ui/a\r\nb": false,
	} {
		if got := below(to); (got == to && to != "") != ok || !ok && got != "" {
			t.Errorf("below(%q) = %q", to, got)
		}
	}
}

// A run that gave no answer takes the place of none, and the page says how it ended.
func TestWhichInvestigationIsShown(t *testing.T) {
	const state = "the model is down"
	good := incidents.Run{State: incidents.RunComplete, StoppedBy: "done", Text: "good"}
	failed := incidents.Run{State: incidents.RunFailed, Failure: state}
	denied := incidents.Run{State: incidents.RunDenied, Failure: "storm-mode denies it"}
	digest := incidents.Run{State: incidents.RunIncomplete, StoppedBy: "deadline", Steps: 7, Flags: []string{incidents.Incomplete}, Digest: "digest"}
	half := digest
	half.State, half.Failure = incidents.RunFailed, state
	for name, c := range map[string]struct {
		runs       []incidents.Run
		text, says string
		marks      []string
	}{
		"none":                       {},
		"an answer":                  {[]incidents.Run{good, failed}, "good", "", nil},
		"denied after an answer":     {[]incidents.Run{denied, good}, "good", "The last investigation was denied: storm-mode denies it. What stands here is of an earlier one.", nil},
		"a digest after an answer":   {[]incidents.Run{digest, good}, "good", "The last investigation gave no answer. What stands here is of an earlier one.", nil},
		"failed alone":               {[]incidents.Run{failed}, "", "The last investigation failed: the model is down.", nil},
		"the newest of two failures": {[]incidents.Run{failed, denied}, "", "The last investigation failed: the model is down.", nil},
		"failed with a digest":       {[]incidents.Run{half}, "digest", "The last investigation failed: the model is down.", []string{"stopped by deadline after 7 steps"}},
		"a digest alone":             {[]incidents.Run{digest}, "digest", "", []string{"stopped by deadline after 7 steps"}},
	} {
		got, says := found(c.runs)
		if says != c.says || (got != nil) != (c.text != "") {
			t.Errorf("%s: %+v, %q; want %q, %q", name, got, says, c.text, c.says)
			continue
		}
		if got != nil && (got.Text != c.text || len(got.Marks) != len(c.marks) || len(c.marks) > 0 && !strings.Contains(got.Marks[0], c.marks[0])) {
			t.Errorf("%s: %q with the marks %q; want %q with %q", name, got.Text, got.Marks, c.text, c.marks)
		}
	}
}

func TestOnlyTheShownAnswerNamesASuspect(t *testing.T) {
	old := incidents.Run{State: incidents.RunComplete, RCA: []byte(`{"summary":"older","suspectChangeId":"ext-old","suspectListed":true}`)}
	newer := incidents.Run{State: incidents.RunComplete, RCA: []byte(`{"summary":"newer","suspectChangeId":"ext-new"}`)}
	if got, _ := found([]incidents.Run{newer, old}); got == nil || got.SuspectID != "" {
		t.Errorf("the newer answer = %+v; want no suspect", got)
	}
	if got, _ := found([]incidents.Run{{State: incidents.RunFailed}, old}); got == nil || got.SuspectID != "ext-old" {
		t.Errorf("the older answer = %+v; want ext-old", got)
	}
}

func TestALinkOfAToolSaysWhereItGoes(t *testing.T) {
	for link, want := range map[string]string{
		"https://grafana.example.com/explore?left=1": "grafana.example.com", "http://git.example.com:3000/x": "git.example.com:3000",
		"": "", "javascript:alert(1)": "", "data:text/html,x": "", "/ui/sign-out": "", "//example.com/x": "", "https://grafana.example.com@example.net/": "", "https:///x": "",
	} {
		if to, host := away(link); host != want || (to == "") != (want == "") {
			t.Errorf("away(%q) = %q, %q; want the host %q", link, to, host, want)
		}
	}
}

func TestAWriteComesFromThisSite(t *testing.T) {
	r := &row{origin: "https://aiops.example.com"}
	for _, c := range []struct {
		origin, site string
		ok           bool
	}{
		{"https://aiops.example.com", "same-origin", true}, {"https://aiops.example.com", "", true},
		{"", "", false}, {"", "same-origin", false}, {"null", "", false}, {"https://example.com", "", false},
		{"https://aiops.example.com", "same-site", false}, {"https://aiops.example.com", "cross-site", false},
	} {
		q, _ := nethttp.NewRequest("POST", "/ui/sign-out", nil)
		if c.origin != "" {
			q.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			q.Header.Set("Sec-Fetch-Site", c.site)
		}
		if got := r.ownWrite(q); got != c.ok {
			t.Errorf("Origin %q, Sec-Fetch-Site %q = %v", c.origin, c.site, got)
		}
	}
}

func TestConfig(t *testing.T) {
	good := Config{PublicURL: "https://aiops.example.com", Issuer: "https://idp.example.com", ClientID: "a", ClientSecret: "b", Token: "id_token", Session: maxSession, Pillar: "incident"}
	if err := Validate(&good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"a path":             func(c *Config) { c.PublicURL += "/x" },
		"http elsewhere":     func(c *Config) { c.PublicURL = "http://aiops.example.com" },
		"no issuer":          func(c *Config) { c.Issuer = "" },
		"no secret":          func(c *Config) { c.ClientSecret = "" },
		"another token":      func(c *Config) { c.Token = "refresh_token" },
		"a session too long": func(c *Config) { c.Session = maxSession + 1 },
		"no session":         func(c *Config) { c.Session = 0 },
		"no pillar":          func(c *Config) { c.Pillar = "" },
	} {
		c := good
		change(&c)
		if Validate(&c) == nil {
			t.Errorf("%s is taken", name)
		}
	}
}
