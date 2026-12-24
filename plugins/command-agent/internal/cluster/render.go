// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Render is agent render for a cluster: it asks q, which has the tier as its one host, prints the
// values, and says on stderr what the cluster does not get. ca is the file of the authorities, "" for
// those of the system.
func Render(ctx context.Context, ops operations.Operations, q operations.AgentRequest, inv commands.Invocation, ca string) error {
	in := Input{Edge: strings.TrimSuffix(inv.Value("edge-url"), "/"), Cluster: inv.Value("cluster"), Tier: q.Points[0].Tier}
	if ca != "" {
		b, err := os.ReadFile(ca)
		if err != nil {
			return err
		}
		in.CA = string(b)
	}
	q.Features = Keys()
	cs, err := ops.Agent(ctx, q)
	if err != nil {
		return err
	}
	in.Host = cs[0].Content
	if err := json.Unmarshal([]byte(cs[0].Features), &in.Features); err != nil {
		return err
	}
	text, left, err := Values(in)
	if errors.Is(err, ErrInput) {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	if err != nil {
		return err
	}
	for _, l := range left {
		fmt.Fprintln(inv.Err, "left out: "+l)
	}
	_, err = fmt.Fprint(inv.Out, text)
	return err
}
