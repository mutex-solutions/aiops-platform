// SPDX-License-Identifier: Apache-2.0

package annotations_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{annotations.Key}, Provide: func(c *kernel.Context) error { return annotations.Key.Provide(c, nil) }})
}

func TestCheck(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	good := annotations.Annotation{Key: "change:c-1", At: at, Until: at.Add(time.Minute), Text: "restarted", Tags: []string{"change"}, Link: "/d/one?var-change=c-1"}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for what, spoil := range map[string]func(*annotations.Annotation){
		"no key":               func(a *annotations.Annotation) { a.Key = "" },
		"a key of two words":   func(a *annotations.Annotation) { a.Key = "a b" },
		"two colons in a key":  func(a *annotations.Annotation) { a.Key = "a:b:c" },
		"a long key":           func(a *annotations.Annotation) { a.Key = strings.Repeat("k", annotations.MaxTag+1) },
		"no time":              func(a *annotations.Annotation) { a.At = time.Time{} },
		"an end before it":     func(a *annotations.Annotation) { a.Until = at.Add(-1) },
		"no text":              func(a *annotations.Annotation) { a.Text = " \n" },
		"a long text":          func(a *annotations.Annotation) { a.Text = strings.Repeat("t", annotations.MaxText+1) },
		"a text that is none":  func(a *annotations.Annotation) { a.Text = "\xff" },
		"an empty tag":         func(a *annotations.Annotation) { a.Tags = []string{""} },
		"a word and its value": func(a *annotations.Annotation) { a.Tags = []string{"change:c", "change"} },
		"its own key tag":      func(a *annotations.Annotation) { a.Tags = []string{"key-" + a.Key} },
		"another key tag":      func(a *annotations.Annotation) { a.Tags = []string{"key-other"} },
		"the platform tag":     func(a *annotations.Annotation) { a.Tags = []string{"aiops"} },
		"its value":            func(a *annotations.Annotation) { a.Tags = []string{"aiops:x"} },
		"a link that runs":     func(a *annotations.Annotation) { a.Link = "javascript:alert(1)" },
		"a link of no scheme":  func(a *annotations.Annotation) { a.Link = "//elsewhere.example.com/x" },
		"a link with a folder": func(a *annotations.Annotation) { a.Link = "d/one" },
		"a backslash in one":   func(a *annotations.Annotation) { a.Link = `/\elsewhere.example.com` },
	} {
		bad := good
		if spoil(&bad); !errors.Is(bad.Check(), annotations.ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", what, bad.Check())
		}
	}
}

func TestTheServiceTagOfAnEntityCounts(t *testing.T) {
	r, err := entity.Parse("service:prod/shop/cart")
	if err != nil {
		t.Fatal(err)
	}
	a := annotations.Annotation{Key: "x", At: time.Unix(1, 0), Text: "down", Tags: []string{"service"}}
	if err := a.Check(); err != nil {
		t.Fatal(err)
	}
	a.Entities = []entity.Ref{r}
	if err := a.Check(); !errors.Is(err, annotations.ErrInvalid) || !strings.Contains(err.Error(), "service:cart") || !strings.Contains(err.Error(), "entity") {
		t.Errorf("the conflict with the service of the entity is not explained: %v", err)
	}
	a.Tags = []string{"service:cart", "service:shop"}
	if err := a.Check(); err != nil {
		t.Error(err)
	}
}

// The tags are those that were given and the canonical names of the service and the cluster that it is
// about, each once. A service names no cluster: its scope may be an environment.
func TestAllTags(t *testing.T) {
	a := annotations.Annotation{Tags: []string{"incident", "service:cart"}}
	for _, s := range []string{"service:prod/shop/cart", "workload:eu-1/shop/Deployment/cart", "namespace:eu-1/shop", "cluster:eu-3", "host:agent/a1", "unmapped:x"} {
		r, err := entity.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		a.Entities = append(a.Entities, r)
	}
	node, err := entity.New(entity.Host, entity.HostForms()[2], "eu-2", "node-1")
	if err != nil {
		t.Fatal(err)
	}
	a.Entities = append(a.Entities, node)
	if got, want := a.AllTags(), []string{"incident", "service:cart", "cluster:eu-1", "cluster:eu-3", "cluster:eu-2"}; !slices.Equal(got, want) {
		t.Errorf("the tags are %v, want %v", got, want)
	}
}
