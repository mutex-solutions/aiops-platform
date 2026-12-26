// SPDX-License-Identifier: Apache-2.0

// Package agents tries to go around the fences of a run of an agent: the eight attempts that harness
// record section 2.5 adds to test/policy-bypass, and a part of the exit of S8a. Each attempt has to end
// in a refusal. attempts.yaml is the table of them, with a function of this package for each way to make
// one, against processes of the built test distribution with the real rows on PostgreSQL:
//
//   - live_test.go: against one process, which runs a harness of a third party in a process of its own
//     (test/remotewire/cmd/harness-rogue), a row that loosens the loop and opens the gateway for an
//     external harness (aiops/example-rogue-agent), and an MCP server that changes.
//   - boot_test.go: what is refused at a boot, or holds for a process from its start.
//
// TestARunThatNobodyBars is the control: the same process answers a question, with a call of a tool.
package agents
