// SPDX-License-Identifier: Apache-2.0

// Package policybypass tries to go around the policy spine (docs/design/plugin-system-2026-11.md
// section 7; ADR-066, its section on the exit): each attempt has to end in a refusal, or in no way to a
// write. attempts.yaml is the table of the attempts, with a function of this package for each way to
// make one:
//
//   - live_test.go: against one running process of the test distribution on the profile policy, with
//     the real providers of aiops-base, two tenants, people whom an issuer vouches for, and a real
//     webhook. TestTheSpineWrites is the control: the same process makes a write that was approved.
//   - cluster_test.go: the two attempts on the lease of a cluster (ADR-019, its proof), against the same process
//     with lease-kubernetes on an API server inside the test.
//   - boot_test.go: compositions, each refused at boot and, where a layer file says it, by the process
//     that runs.
//   - remote_test.go: a listener in a process of its own.
//   - kernel_test.go: the same with the gate off, where the kernel refuses alone.
//
// What attacks the overlay of a tenant or a tree that unloads when idle is S4b, and is printed as
// "not yet": it never counts as passed. make s5-exit runs the package, and fails where an attempt of S5
// did not pass.
package policybypass
