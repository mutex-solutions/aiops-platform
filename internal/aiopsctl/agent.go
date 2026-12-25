// SPDX-License-Identifier: Apache-2.0

package aiopsctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// tools adds to the tools of the toolbox the part that runs the agent's own binary.
type tools struct{ launch.Tools }

// Agent runs the command validate of the agent's binary on each configuration, after the
// binary has reported the version asked for: what another version accepts says nothing of the
// one that hosts run. The binary is the operator's, runs with an empty environment, which
// holds what a command was given in confidence, and never fetches anything.
func (tools) Agent(ctx context.Context, q launch.AgentRequest) ([]string, error) {
	dir, err := os.MkdirTemp("", "aiopsctl-agent-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, q.Binary, args...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = dir, []string{}, time.Second
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return strings.TrimSpace(string(out)), err
	}
	said, err := run("--version")
	if err != nil {
		return nil, fmt.Errorf("the agent %s does not say its version: %w: %s", q.Binary, err, said)
	}
	if !regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(q.Version) + `\.[0-9]`).MatchString(said) {
		return nil, fmt.Errorf("the agent %s is not of the version %s, the one that a fleet serves: it says %q", q.Binary, q.Version, said)
	}
	out := make([]string, len(q.Configs))
	file := filepath.Join(dir, "config")
	for i, c := range q.Configs {
		if err := os.WriteFile(file, []byte(c), 0o600); err != nil {
			return nil, err
		}
		said, err := run("validate", file)
		var exit *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &exit) && exit.Exited():
			out[i] = said
			if said == "" {
				out[i] = exit.Error()
			}
		default:
			return nil, fmt.Errorf("the agent %s did not judge a configuration: %w: %s", q.Binary, err, said)
		}
	}
	return out, nil
}
