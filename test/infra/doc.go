// SPDX-License-Identifier: Apache-2.0

// Package infra holds the cases of the S3 exit that need its real infrastructure providers.
//
// # The restart case
//
// TestRestart/<provider> restarts one provider in place, again and again, under the load of
// ADR-064 decision 40, and holds what it reads to the bounds of that decision
// (test/internal/restartgate). It runs only where AIOPS_RESTART_HOST names a host:
//
//   - binary: aiops-test on the profile self-host-full-shape, with the role all, the limits
//     of dist/limits.yaml and a fresh home and database for each provider, on the stores of
//     AIOPS_TEST_DSN and AIOPS_TEST_S3. It has the ledger of the kernel, so the report tells
//     the drain of a fiber from its disposal. After the last cycle the process is stopped: it
//     must exit 0 and leave no session, and this process owns what it owned before the start.
//   - site: a process that runs already on that profile, whose home AIOPS_RESTART_HOME names.
//     It has no such ledger, so the report has the whole unload of each fiber alone. The case
//     neither starts nor stops it: who does compares its container and the start of it too,
//     since the process id of a container says nothing.
//
// make s3-restart-full is the full run, 30 cycles for each of the 13 providers in turn or
// for one, PROVIDER=<id>; restart-full.yml runs it on hosted runners as a rehearsal. The
// variables of restartgate.FromEnv make a run smaller, AIOPS_RESTART_PROVIDER names one
// provider, and AIOPS_RESTART_FAULT plants a fault that a bound has to catch: drop-ack,
// stop-later, leak-conn or slow-dispose.
//
// AIOPS_RESTART_HOST_NOTE is a text on the host that the report of each provider repeats: no
// file says that others share a host, or what its disk is. Providers may run at the same time,
// each in a process of its own on stores of its own, with their reports in one directory.
//
// AIOPS_RESTART_REPORT names a new file for the report, one JSON value on each line: the
// baseline, each cycle with the time that each fiber took to drain and to dispose, and at the
// end the verdict with the bounds, those times and the cost of a lease. Beside it
// invocation.json says what ran, on which commit and host, and what each provider gave. They
// hold no address and no path, since they are committed.
package infra
