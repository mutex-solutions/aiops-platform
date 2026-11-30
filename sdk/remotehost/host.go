// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"

	"google.golang.org/grpc/credentials"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// host is the plugin side of the protocol for one plugin process: the plugin's value,
// the version and the bytes of the plugin.yaml it was built with, and the adapter of
// each definition it registers with.
type host struct {
	plugin   kernel.Plugin
	version  string
	manifest []byte
	adapters []remote.Adapter
	log      *slog.Logger
}

// getuid is the user of the process, which a test changes.
var getuid = os.Getuid

// listen opens the listener of one of the two forms of ADR-041 decision 23.
func (h *host) listen(getenv func(string) string) (net.Listener, credentials.TransportCredentials, error) {
	return nil, nil, errors.New("sdk/remotehost does not listen yet")
}

// run serves the protocol on lis until ctx ends.
func (h *host) run(ctx context.Context, lis net.Listener, creds credentials.TransportCredentials) error {
	return errors.New("sdk/remotehost does not serve yet")
}
