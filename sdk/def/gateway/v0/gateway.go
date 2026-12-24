// SPDX-License-Identifier: Apache-2.0

// Package gateway is the definition of the tenant gateway: render its configuration, and
// learn when every replica serves a render (00-decisions.md §2.1 row 7 and §4.1;
// 04-c3-agent-fleet-gateway.md §3.2 and §4). What the gateway does with a request is the
// suite conformance.Proxy, which a provider runs on the proxy that it configures.
package gateway

import (
	"context"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the gateway key: open to provide, signed to inject, because a render decides which
// tokens the gateway takes (00-decisions.md §4.1 and §4.2).
var Key = kernel.NewKey[Gateway]("gateway", 0, kernel.Signed())

// Gateway is the gateway view. Its calls read no tenant: one configuration serves the cell.
// Every method returns kernel.ErrInactive once the provider is released.
type Gateway interface {
	// Render asks for one render of the routes, the keys and the denylist as they are when
	// it runs. It returns when the render is asked for, not when it is made; requests that
	// come before the render share it, and an older snapshot never lands after a newer one.
	Render(ctx context.Context) error
	// Published says whether every ready replica of the gateway serves the render version,
	// or one that was made after it. It is false while no replica is ready and for a version
	// that the provider never made, so nobody signs with a key that a replica may lack.
	Published(ctx context.Context, version string) (bool, error)
	// Version returns the version of the render that first carried the signing key kid, and
	// false while none did.
	Version(ctx context.Context, kid string) (version string, ok bool, err error)
}
