// SPDX-License-Identifier: Apache-2.0

// Package annotations defines the marks on a tenant's graphs (00-decisions.md section 4.1;
// 07-c4-plugin-sdk.md section 4.3). No profile needs a provider. The marks name no dashboard,
// organisation or panel, so another dashboard server can serve the same key.
package annotations

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the annotations key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Annotations]("annotations", 0)

// The refusals, beside tenants.ErrNoTenant for a call with no handle.
var (
	// ErrInvalid refuses an annotation that Check refuses.
	ErrInvalid = errors.New("annotations: the annotation is not valid")
	// ErrNowhere reports a tenant whose annotations have nowhere to go: nobody gave the provider the
	// credential for them. Trying again does not help before somebody does.
	ErrNowhere = errors.New("annotations: the tenant has no place for annotations")
)

// Annotations is what Key serves, for the tenant of the handle in ctx: with none a call returns
// tenants.ErrNoTenant, and kernel.ErrInactive once the provider is released.
type Annotations interface {
	// Write shows a and returns what the server calls it. A second one with the same Key takes the place
	// of the first, so a caller that does not know whether it wrote writes again. What leaves for the
	// server has been through the scrub.
	Write(ctx context.Context, a Annotation) (ref string, err error)
}

// Annotation is one mark at a time, or over a range of it.
type Annotation struct {
	// Key names it within the tenant: one word with at most one colon, such as change:<id>.
	Key string
	At  time.Time
	// Until is the end of a range, and the zero time for a mark at At alone.
	Until time.Time
	// Text is plain text, which a sender or a model may have written: a provider escapes it.
	Text string
	// Tags excludes the word PlatformTag and the prefix KeyTagPrefix. AllTags has no a beside a:b:
	// for instance, a service entity adds service:<name>, so Tags cannot also have service.
	Tags []string
	// Entities are what it is about. AllTags has the tags that come of them.
	Entities []entity.Ref
	// Link is the page of the incident or of the change: an http or https URL, or a path on the server
	// that shows the annotation. "" is none.
	Link string
}

// The reserved tags and the bounds in bytes.
const (
	PlatformTag  = "aiops"
	KeyTagPrefix = "key-"
	MaxTag       = 100 // of a tag, and of Key
	MaxText      = 16 << 10
)

// Check returns an error that matches ErrInvalid, or nil.
func (a Annotation) Check() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrInvalid, what) }
	switch {
	case !tag(a.Key) || strings.ContainsFunc(a.Key, unicode.IsSpace):
		return bad("its key is one word of 100 bytes at most")
	case strings.Count(a.Key, ":") > 1:
		return bad("its key has a second colon")
	case a.At.IsZero() || !a.Until.IsZero() && a.Until.Before(a.At):
		return bad("it has no time, or ends before it begins")
	case strings.TrimSpace(a.Text) == "" || len(a.Text) > MaxText || !utf8.ValidString(a.Text) || strings.ContainsRune(a.Text, 0):
		return bad("its text is from 1 byte to 16 KiB of UTF-8")
	case slices.ContainsFunc(a.Tags, func(s string) bool { return !tag(s) }):
		return bad("a tag is from 1 to 100 bytes of UTF-8 on one line")
	case !link(a.Link):
		return bad("its link is an http or https URL, or a path from the root of the server")
	}
	tags := a.AllTags()
	for _, s := range tags {
		word, _, paired := strings.Cut(s, ":")
		if word == PlatformTag || strings.HasPrefix(s, KeyTagPrefix) {
			return bad("the word " + PlatformTag + " and the prefix " + KeyTagPrefix + " are reserved")
		}
		if paired && slices.Contains(tags, word) {
			if !slices.Contains(a.Tags, s) {
				return bad(fmt.Sprintf("tag %q conflicts with the entity tag %q", word, s))
			}
			return bad(fmt.Sprintf("tag %q conflicts with %q", word, s))
		}
	}
	return nil
}

func tag(s string) bool {
	return s != "" && len(s) <= MaxTag && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func link(s string) bool {
	u, err := url.Parse(s)
	switch {
	case s == "":
		return true
	case err != nil || strings.Contains(s, `\`): // which a browser takes for a slash
		return false
	case u.Scheme == "":
		return u.Host == "" && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//")
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// AllTags adds service:<name> and cluster:<name> from Entities to Tags, cut to MaxTag, each once.
// A service alone gives no cluster: its scope may be an environment. A provider whose server bounds
// the tags shows the first ones and names the rest in the text.
func (a Annotation) AllTags() (out []string) {
	add := func(s string) {
		if len(s) > MaxTag {
			s = strings.ToValidUTF8(s[:MaxTag], "")
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, s := range a.Tags {
		add(s)
	}
	for _, r := range a.Entities {
		switch p := r.Parts(); r.Kind() {
		case entity.Service:
			add("service:" + p[2])
		case entity.Cluster, entity.Namespace, entity.Workload:
			add("cluster:" + p[0])
		case entity.Host:
			if p[0] == entity.HostForms()[2] { // <form>/<cluster>/<node>
				add("cluster:" + p[1])
			}
		}
	}
	return out
}
