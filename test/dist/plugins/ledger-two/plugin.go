// SPDX-License-Identifier: Apache-2.0

// Package ledgertwo is aiops-test/ledger under a second id: the plugin that a purge of the
// first one leaves as it is (ADR-064 decision 33).
package ledgertwo

import (
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
)

// ID is the plugin id.
const ID = "aiops-test/ledger-two"

// Plugin is the row.
var Plugin = plugin.Define(ledger.Spec(ID))
