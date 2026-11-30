// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// open opens the session of major, the one major that remote.Majors holds (ADR-041
// decision 4). A frame over remote.MessageBytes either way ends the session (decision
// 19).
func (c *Conn) open(major uint32) error {
	if major != 0 {
		return fmt.Errorf("kernelside: no session of major %d", major)
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	stream, err := remotev0.NewRemoteClient(c.cc).Session(c.ctx,
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	if err != nil {
		c.cancel()
		return statusErr(err, nil)
	}
	c.stream = stream
	return nil
}

// errSession is the error of the stubs of the session.
var errSession = errors.New("kernelside: the session is not written")

// Activate sends Activate with the row's config and waits for Activated within the
// deadline of ctx, the load deadline it is given (ADR-041 decisions 9 and 16). It is a
// stub.
func (c *Conn) Activate(ctx context.Context, generation string, config []byte) error {
	return errSession
}

// UpdateConfig sends the committed config whole and waits Timings.UpdateConfig for
// ConfigUpdated (decisions 16 and 59). It is a stub.
func (c *Conn) UpdateConfig(ctx context.Context, config []byte) error { return errSession }

// Deactivate ends the activation (decisions 16 and 17). It is a stub.
func (c *Conn) Deactivate(ctx context.Context) error { return errSession }
