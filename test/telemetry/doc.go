// SPDX-License-Identifier: Apache-2.0

// Package telemetry is the exit of S7 (ADR-068, "Exit, made checkable"; 08-profiles-roadmap-adrs.md
// section 2.2), in three parts, each run by a target of the Makefile and a job of CI:
//
//   - make s7-exit-host, on processes of one host. TestTheFirstTenantBehindTheGateway is X1 without
//     its containers: a site starts as the dev compose starts it and makes its first tenant once
//     the gateway serves the first signing keys. TestAHostBehindTheGateway takes a host through X2,
//     X3, X4 and X6: install.sh, four signals under the tenant with their stamps, and no write lost
//     while the signing key turns and while the secret of the agent is another one, with no restart.
//   - make s7-exit-compose, on containers and a virtual machine. TestS7Exit is X1 to X4 on the dev
//     compose, whose stores are read back through the query routes, and X7, the pages of the
//     dashboards against the closed list of ADR-053.
//   - make token-load. TestTokenLoad is X5: 300 tokens a second for five minutes (ADR-002).
//
// The site of the first and the third part is the release on the profile dev, over PostgreSQL and an
// S3 store, with the files of prepare.sh and the patch of the compose file, behind the pinned gateway
// proxy. The agent is the pinned one, out of the package that an enrolment names. Recording servers
// stand in for the four stores, and see what no real store shows: the headers of each request.
// Without the programs that the targets name, each test skips, and a target fails on a skip.
package telemetry
