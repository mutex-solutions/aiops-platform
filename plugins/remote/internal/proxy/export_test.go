// SPDX-License-Identifier: Apache-2.0

package proxy

import "time"

// NextID is nextID, for the case of the epochs of an id that no other case activates.
var NextID = nextID

// SetReconnectEnd sets hook, which New calls with the end of each reconnect budget of the
// value that o builds.
func SetReconnectEnd(o *Options, hook func(time.Time)) { o.reconnectEnd = hook }
