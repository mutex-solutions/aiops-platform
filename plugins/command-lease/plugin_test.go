// SPDX-License-Identifier: Apache-2.0

package commandlease_test

import (
	"flag"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-lease"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of plugin
// check does. TestTheLeaseAccountsWithoutTheChart of test/deploy holds what it prints to the chart.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(row.Plugin, nil), "fixtures"), root
}

func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }
