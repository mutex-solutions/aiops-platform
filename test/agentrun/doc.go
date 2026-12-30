// SPDX-License-Identifier: Apache-2.0

// Package agentrun is the exit of S8a, the runtime of the agents (docs/architecture/
// 08-profiles-roadmap-adrs.md section 2.2). Its eight attempts to go around the fences of a run are in
// test/policy-bypass/agents, and its cells of the failure matrix in test/failure-matrix.
//
//   - suite_test.go: the suite of harnesses passes for the fake, for harness-native and for
//     example/harness-remote in a process of its own behind the proxy.
//   - question_test.go: a person asks one question of the built binary on the route of ask-api, and the
//     answer comes from a metrics store and a logs store through the read tools, over PostgreSQL and every
//     real row in between. The model is a replay of testdata/question.cassette.jsonl.
//   - stores_test.go: those stores. Without a container runtime a server of the test answers the calls of
//     the two corpora, which were recorded from such stores, and no other. With AIOPS_ASK_COMPOSE set,
//     the services of deploy/compose/ask-exit.yaml do, holding the seeds of the same corpora, so
//     the same cassette has to fit both.
//   - traces_test.go: the traces tool on the store of that file, which no corpus holds yet.
//   - release_test.go and incident_test.go: the server profiles of the release as they are shipped, on
//     cmd/aiops itself and with no plugin of a test. Every row is ACTIVE, and an alert becomes an incident, an
//     investigation, a change that another person approves, a write to a cluster and the end of it all.
//   - change_test.go: a GitOps sync is cited in an investigation and shown in the CLI and dashboard views.
//   - external_test.go: the optional bundle of the external harness on the built binary, whose process is the
//     one in memory of internal/harnessreplay: its key, its two ways to the tools, and what the key opens once
//     its run is over.
//   - model_test.go: the same question on a model that a maintainer names, by hand. CI has none.
//
// make s8a-exit runs what needs no container runtime, make s8a-exit-compose the rest, and make
// s8a-exit-model the last one.
package agentrun
