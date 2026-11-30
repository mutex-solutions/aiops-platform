// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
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
