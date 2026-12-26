// SPDX-License-Identifier: Apache-2.0

package oncallproviders

import (
	"fmt"
	"net/url"
	"strings"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// Binding says which provider pages for the incidents of a tenant, by which policy and from which
// priority on (06-c3-chatops-oncall.md section 8.2). A tenant has one for each Match.
type Binding struct {
	// Match is Every, or the correlation key of a service, "service:prod/shop/cart", which may end in
	// "*" for every key that begins so. The longest that fits an incident counts, and one that is on
	// no service has Every alone.
	Match    string `json:"match"`
	Provider string `json:"provider"` // the name that it registered under
	Policy   string `json:"policy"`   // the provider's own reference
	// MinPriority is the threshold, P1 to P4, DefaultPriority where none is given.
	MinPriority string `json:"pageMinPriority"`
}

const (
	// Every is the Match of each incident.
	Every = "*"
	// DefaultPriority is the threshold where a binding says none, and that of the line which says that
	// nobody is paged.
	DefaultPriority = "P2"

	service = string(entity.Service) + ":"
	// maxMatch leaves room for a match in a key of kv, which has 512 bytes.
	maxMatch = 400
)

// Check returns b as it is written, or an error that matches ErrBinding.
func (b Binding) Check() (Binding, error) {
	if b.Match == "" {
		b.Match = Every
	}
	if b.MinPriority == "" {
		b.MinPriority = DefaultPriority
	}
	bad := func(what string) (Binding, error) { return Binding{}, fmt.Errorf("%w: %s", ErrBinding, what) }
	name, on := strings.CutPrefix(b.Match, service)
	switch {
	case b.Match != Every && !on, on && name == "", strings.Contains(strings.TrimSuffix(b.Match, Every), Every), !text(b.Match, false), len(b.Match) > maxMatch:
		return bad(`match is "*", or the key of a service, which may end in "*"`)
	case !text(b.Provider, false):
		return bad("it names no provider")
	case !text(b.Policy, false):
		return bad("it names no policy of the provider")
	case b.MinPriority < "P1" || b.MinPriority > "P4" || len(b.MinPriority) != 2:
		return bad("pageMinPriority is P1, P2, P3 or P4")
	}
	return b, nil
}

// Fits reports whether b is for an incident on key.
func (b Binding) Fits(key entity.Ref) bool {
	if b.Match == Every {
		return true
	}
	if key.Kind() != entity.Service {
		return false
	}
	if prefix, open := strings.CutSuffix(b.Match, Every); open {
		return strings.HasPrefix(key.String(), prefix)
	}
	return key.String() == b.Match
}

// For returns the binding of list for an incident on key, and false for none. The longest Match
// counts, and a whole key before the same one with "*".
func For(list []Binding, key entity.Ref) (out Binding, ok bool) {
	weight := func(b Binding) int { // the letters that it fixes, and one for a whole key
		if prefix, open := strings.CutSuffix(b.Match, Every); open {
			return 2 * len(prefix)
		}
		return 2*len(b.Match) + 1
	}
	for _, b := range list {
		if b.Fits(key) && (!ok || weight(b) > weight(out)) {
			out, ok = b, true
		}
	}
	return out, ok
}

// overflow is the key of the incident that has the alerts which no key of their own is left for.
const overflow = string(entity.Storm) + ":unmapped"

// Wants reports whether an event asks for the page of its incident: one that opens at the threshold or
// over it, or that is raised there by a join, and the overflow incident as it opens, whatever its
// priority (06-c3-chatops-oncall.md section 8.1). An incident that was raised before a binding was there
// may ask twice, so the dispatcher holds that it has one page.
func Wants(topic string, e incidents.Event, threshold string) bool {
	opens := topic == incidents.TopicOpened
	if !opens && (topic != incidents.TopicJoined || !e.Raised()) {
		return false
	}
	return e.Priority != "" && e.Priority <= threshold || opens && e.Key.String() == overflow
}

// Check returns an error that matches ErrProvider for a target that the alert router cannot post to.
// It is no part of the platform, so nothing goes there but https.
func (t *HeartbeatTarget) Check() error {
	if t == nil || t.URL == "" {
		return nil
	}
	u, err := url.Parse(t.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Fragment != "" || !text(t.URL, false) {
		return bad("the heartbeat target is no https address")
	}
	return nil
}
