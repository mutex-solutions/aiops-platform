// SPDX-License-Identifier: Apache-2.0

package aiopsctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The agent's binary has a verdict only where it says its version, runs and exits: what it did
// not judge is an error, and never a configuration that it refuses or accepts.
func TestAgentJudges(t *testing.T) {
	t.Setenv("AIOPS_KEY_PASSWORD", "in confidence")
	version := `[ "$1" = --version ] && { echo "agent, version v1.21.3 (branch: HEAD)"; exit; }; `
	for name, c := range map[string]struct {
		script string
		want   []string
		err    string
	}{
		"it accepts":            {version + `[ "$1" = validate ] && [ $# = 2 ] && [ -r "$2" ]`, []string{"", ""}, ""},
		"it refuses one":        {version + `grep -q good "$2" || { echo "bad: $(cat "$2")" >&2; exit 1; }`, []string{"", "bad: evil"}, ""},
		"it refuses in silence": {version + `grep -q good "$2"`, []string{"", "exit status 1"}, ""},
		"no environment":        {version + `[ -z "$AIOPS_KEY_PASSWORD$HOME" ]`, []string{"", ""}, ""},
		"another version":       {`echo "agent, version v1.210.3"`, nil, "is not of the version 1.21"},
		"no version":            {`exit 3`, nil, "does not say its version"},
		"it dies":               {version + `kill -9 $$`, nil, "did not judge"},
	} {
		bin := filepath.Join(t.TempDir(), "agent")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+c.script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		got, err := tools{}.Agent(t.Context(), launch.AgentRequest{Binary: bin, Version: "1.21", Configs: []string{"good", "evil"}})
		if !slices.Equal(got, c.want) || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: %q, %v; want %q, %q", name, got, err, c.want, c.err)
		}
	}
	if got, err := (tools{}).Agent(t.Context(), launch.AgentRequest{Binary: "/nonexistent/agent", Version: "1.21"}); err == nil || got != nil {
		t.Errorf("no binary: %q, %v", got, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	bin := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+version+"exec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := (tools{}).Agent(ctx, launch.AgentRequest{Binary: bin, Version: "1.21", Configs: []string{"x"}}); !errors.Is(err, context.DeadlineExceeded) || got != nil {
		t.Errorf("the end of the context: %q, %v", got, err)
	}
}
