// SPDX-License-Identifier: Apache-2.0

// Package sidecars is the definition of the endpoint of the process of a remote plugin, or of an upstream that an optional plugin
// drives (03-c3-kernel.md section 3; ADR-041 decision 18; ADR-047 decisions 61 to 67). A provider reads the names that a consumer declares
// with kernel.Intercepts from the caller of its availability check and of its view, and admits the consumer while each is ready, so it is PENDING
// and never FAILED; one that names none is admitted and can look nothing up. A provider asks for the check again through sidecarsRecheck
// of launch, a test through Root.Notify of Key. A consumer whose Apply gets ErrNotReady holds that instance as not ready, calls it not, returns no error
// for it and waits: the check unloads it, where a returned error would be FAILED. The leader and an instance per tenant stay with their steps.
package sidecars

import (
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the sidecars key, class `-` (open), at major 0 (03-c3-kernel.md:113). Its
// intercept config is Instances (ADR-047 decision 64).
var Key = kernel.NewKey[Sidecars]("sidecars", 0, kernel.InterceptConfig[Instances]())

// Instances names the instances that a consumer waits for: for a remote plugin, its
// plugin id, or else the role name of an upstream process, whatever the table holds
// (ADR-047 decisions 29 and 64). A consumer declares kernel.NeedWith(Key,
// Instances{name}).
type Instances []string

// TableFile is the path under the home of the endpoint table of a self-host (ADR-047 decisions 29 and
// 65), and TableBefore where a home without it has it (ADR-067 decision 2).
const TableFile, TableBefore = "remote/sidecars.json", "sidecars.json"

// Sidecars is the endpoint lookup and the report of an instance that does not answer
// (ADR-041 decision 18; ADR-047 decision 61). A provider dials or probes nothing on
// either call.
type Sidecars interface {
	// Endpoint returns the address and the attempt value of the line of the instance
	// name. For a name that is not ready at that lookup it returns an error that
	// matches ErrNotReady, and the provider asks the kernel to run the availability
	// check again. It refuses a name that the consumer did not declare, and returns an
	// error that matches kernel.ErrInactive once the provider's activation is released.
	Endpoint(name string) (Endpoint, error)
	// Report says that the consumer got no answer at the endpoint of name that it was
	// given with attempt. The provider holds the instance as not ready against that
	// attempt value alone and asks the kernel to run the availability check again. A
	// report of a name that the consumer did not declare is refused.
	Report(name, attempt string)
}

// Endpoint is the line of an instance as a lookup read it.
type Endpoint struct {
	// Address is <host>:<port>, what a dialler takes; no provider reads it.
	Address string
	// Attempt is the attempt value of the line, which a reader compares for equality
	// and reads nothing else in (ADR-047 decision 53).
	Attempt string
}

// ErrNotReady reports a name that is not ready at a lookup.
var ErrNotReady = errors.New("sidecars: the instance is not ready")
