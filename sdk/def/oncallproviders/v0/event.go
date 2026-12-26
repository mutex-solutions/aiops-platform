// SPDX-License-Identifier: Apache-2.0

package oncallproviders

import (
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The topics of the outbox events that the dispatcher writes in the transaction that they tell of. The
// payload of the first three is a PageEvent, of the next two a WatchEvent, each as JSON.
const (
	TopicAcked          = "paging.acked"
	TopicUnacknowledged = "paging.unacknowledged"
	TopicFailed         = "paging.failed"

	// TopicMissed tells that no beat came in the timeout where no provider keeps a monitor, and
	// TopicRecovered of the first beat after that (ADR-021 decision 4).
	TopicMissed    = "paging.watchdog_missed"
	TopicRecovered = "paging.watchdog_recovered"
)

// Notices returns the topics that a person is told of.
func Notices() []string {
	return []string{TopicAcked, TopicUnacknowledged, TopicFailed, TopicMissed, TopicRecovered}
}

// PageEvent is what is told of a page. It holds no text of a sender.
type PageEvent struct {
	Incident string     `json:"incident"`
	Key      entity.Ref `json:"key"`
	Pillar   string     `json:"pillar"`
	Priority string     `json:"priority"`
	Provider string     `json:"provider"`
	By       string     `json:"by,omitempty"`
	Via      Via        `json:"via,omitempty"`
}

// WatchEvent is what is told of the dead-man watch.
type WatchEvent struct {
	Beat time.Time `json:"beat,omitzero"` // the last one before, zero for none
	// Since is when the silence began: at Beat, or at the start of the dispatcher where that is later.
	Since time.Time `json:"since"`
}

// What the timeline of an incident says where nobody is paged (ADR-055 part 2, decision 3).
const (
	SaysNoProvider = "Nobody is paged: no provider is bound"
	SaysNoPolicy   = "Nobody is paged: no policy is bound"
)

// Who returns the subject of by, or an error that matches ErrCaller where by is not a caller of the
// tenant.
func Who(tenant string, by identities.Caller) (string, error) {
	if by.Subject() == "" || by.Tenant() != tenant {
		return "", ErrCaller
	}
	return by.Subject(), nil
}

// Timeout returns how long no beat may come at least where the route of the alert router has these
// intervals, three of the longest gaps, and the floor below which it never is (ADR-021 decision 2). The
// longest gap between two beats is the repeat interval and twice the group interval.
func Timeout(group, repeat time.Duration) (least, floor time.Duration) {
	floor = 10 * time.Minute
	return max(floor, 3*(repeat+2*group)), floor
}
