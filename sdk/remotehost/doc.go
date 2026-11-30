// SPDX-License-Identifier: Apache-2.0

// Package remotehost is the plugin-side host of the remote protocol: the kernel module
// inside a Go plugin process, with the definitions it injects provided by callback
// clients. It runs one fiber per activation with that activation's config, and the
// plugin process is the server of the protocol: the kernel dials it and never the
// reverse (07-c4-plugin-sdk.md section 5; ADR-063 decision 8).
//
// It is the module github.com/mutex-solutions/aiops-platform/sdk/remotehost, nested at
// sdk/remotehost beside the module sdk/remote, with a closed require list of its own,
// and a release serves it at the release version with the other five release modules
// (ADR-063 decision 43; ADR-044 decision 28). Its importer is the main package of a
// remote Go plugin, and no binary of a release links it (ADR-044 decision 30).
//
// The host listens in one of the two forms of ADR-041 decision 23, which
// AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give. The entry that a main calls,
// Serve of the addition of 2026-11-30 under ADR-041 decision 35, is written once the
// owner answers question Q28 of that ADR, how the version reaches it.
package remotehost
