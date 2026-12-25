// SPDX-License-Identifier: Apache-2.0

package pii_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

type scrubber func(string) (string, error)

func (s scrubber) Scrub(_ context.Context, text string) (string, error) { return s(text) }

// ScrubAll puts what the scrub returns in the place of each text (ADR-066 decision 7). An entity
// reference has its parts escaped, so an identifier in it does not look like one: each part goes
// through the scrub as it is, and the reference stays one of its kind. The whole text goes through
// after it. The first error leaves nothing to send.
func TestScrubAll(t *testing.T) {
	scrub := scrubber(func(s string) (string, error) {
		if strings.Contains(s, "broken") {
			return "", errors.New("the scrub does not answer")
		}
		return strings.NewReplacer("+1 (202) 555", "phone-abc", "bob@example.org", "email-def", "a/b", "token-ghi").Replace(s), nil
	})
	ref := func(parts ...string) string {
		r, err := entity.New(entity.Workload, parts...)
		if err != nil {
			t.Fatal(err)
		}
		return r.String()
	}
	for in, want := range map[string]string{
		"":                                      "",
		"rollout-restart":                       "rollout-restart",
		"page bob@example.org at 9":             "page email-def at 9",
		ref("eu", "ops", "pod", "+1 (202) 555"): ref("eu", "ops", "pod", "phone-abc"),
		ref("a/b", "bob@example.org", "x", "%2F"): ref("token-ghi", "email-def", "x", "%2F"),
		"service://bob@example.org":               "service://email-def",
		"workload:not a reference a/b":            "workload:not a reference token-ghi",
	} {
		other := in
		if err := pii.ScrubAll(t.Context(), scrub, &in, &other); err != nil || in != want || other != want {
			t.Errorf("ScrubAll gives %q and %q, %v; want %q", in, other, err, want)
		}
	}
	for _, bad := range []string{"broken", ref("eu", "ops", "pod", "broken one")} {
		if err := pii.ScrubAll(t.Context(), scrub, &bad); err == nil {
			t.Errorf("a scrub that fails gives %q and no error", bad)
		}
	}
}
