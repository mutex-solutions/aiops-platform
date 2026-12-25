// SPDX-License-Identifier: Apache-2.0

// Package pluginindex is the definition of the reader of the signed indexes of plugins that a
// site trusts for discovery (00-decisions.md:222; 02-c2-containers.md:199; ADR-067 decision 14).
// An index says where the artifact of <id>@<version> is and gives it no trust: install verifies
// the artifact by its own signature. A read contacts the index, so a caller reads one on an
// operator's command and at no other time.
package pluginindex

import (
	"context"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the pluginIndex key, class -: open provider and consumer (00-decisions.md:222).
var Key = kernel.NewKey[Index]("pluginIndex", 0)

// ErrNoIndex is the answer where trust.yaml of the site names no index: none is configured by
// default. It matches operations.ErrUsage too.
var ErrNoIndex = operations.ErrNoIndex

// Index is what Key serves. Each method reads the document of an index as plugin search does: its
// signature first, then its name, its serial and its expiry, and an index lists no id beyond its
// patterns in trust.yaml. An error matches operations.ErrUsage for a request that cannot run as
// asked, operations.ErrRefused for what the rules refuse, and operations.ErrLocked where another
// command writes the home; it is kernel.ErrInactive once the provider is released.
type Index interface {
	// Resolve returns the version of the plugin id that an index lists, and for version "" the
	// newest one that was not taken down. index names the index. With it "" exactly one may have a
	// pattern of the id, since none is looked in after another. A rename is followed once, and
	// RenamedFrom says so.
	Resolve(ctx context.Context, id, version, index string) (operations.Found, error)
	// Search returns the newest version of each plugin of every index that query finds, "" for
	// all, and beside them the error of an index that did not read.
	Search(ctx context.Context, query string) ([]operations.Found, error)
}
