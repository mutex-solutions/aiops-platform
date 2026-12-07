// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The run directory of the binary that drives a remote process, whose names the binary
// fixes (ADR-044 decision 33).
const (
	runManifest = "plugin.yaml"
	runSigned   = "distribution.yaml"
	runSocket   = "socket/plugin.sock"
)

// listenBound is the bound within which the entrypoint opens its socket, fixed with the
// code (ADR-044 decision 33).
var listenBound = 10 * time.Second

// remote is Suite in the runtime remote on a local process, plugin check (ADR-044
// decision 33). A stand-in: the remote form is not built yet, nor are its parts below.
func (t Tools) remote(context.Context, launch.SuiteRequest) (launch.SuiteReport, error) {
	return launch.SuiteReport{}, errNotBuilt
}

func (t Tools) remoteBinary(context.Context, string, []byte, string) error { return errNotBuilt }

func entry(context.Context, string, string, []string) error { return errNotBuilt }

func start(context.Context, string, string, []string) (func(), error) { return nil, errNotBuilt }

func runBinary(context.Context, string, string, string) (launch.SuiteReport, error) {
	return launch.SuiteReport{}, errNotBuilt
}
