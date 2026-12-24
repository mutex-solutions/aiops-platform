// SPDX-License-Identifier: Apache-2.0

// Command callbacks-b is the remote test plugin of test/remotewire/internal/callbacks under
// the id aiops-test/callbacks-b: one of the two that share no data (ADR-064 decision 3).
package main

import (
	remoteaudit "github.com/mutex-solutions/aiops-platform/sdk/remote/def/audit/v0"
	remoteblob "github.com/mutex-solutions/aiops-platform/sdk/remote/def/blob/v0"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	remotesecrets "github.com/mutex-solutions/aiops-platform/sdk/remote/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost/telemetry"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/internal/callbacks"
)

func main() {
	callbacks.Main("aiops-test/callbacks-b", remotehost.Serve, remotesecrets.Adapter,
		remoteechoers.Adapter, remoteaudit.Adapter, remotekv.Adapter, remoteblob.Adapter, telemetry.Metrics, telemetry.Tracer)
}
