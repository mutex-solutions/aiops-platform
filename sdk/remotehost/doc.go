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
// (ADR-063 decision 43; ADR-044 decision 28). Its importers are the main package of a
// remote Go plugin and the tests of the kernel side, and no binary of a release links it
// (ADR-054 decision 57; ADR-044 decision 30).
//
// A main calls Serve with the plugin's value, the version of its plugin.yaml, the bytes
// of that file and the generated adapter of each registry that the plugin contributes
// to (ADR-041 decision 35, the additions of 2026-11-30 and 2026-12-01). The main keeps
// the version in step with the file: plugin check, and the kernel at Identify, refuse a
// drift. Serve listens in one of the two forms of ADR-041 decision 23, which
// AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give.
//
// The effect ids of an activation increase on the wire: a Register takes its id and is
// sent under the lock of the stream's sends, whichever goroutines register at once
// (ADR-041 decision 8, its note of 2026-12-01). The reader of a session never waits for
// that lock, which a Send holds while it waits for the window of the transport: its own
// frames, Pong and Result, go out on goroutines of their own, so it reads on and the
// kernel's sends never wait on a plugin that does not read (reading 9 of the addition of
// 2026-12-01 under decision 35), and a callback whose context ends while it waits for the
// lock returns then. A callback whose context has ended once it holds the lock, cancelled
// or past its deadline, is not sent and returns the error of its context, CANCELLED or
// DEADLINE_EXCEEDED (decision 10, its note of 2026-12-02). The text of each status that a
// session sends, the error of Apply or Commit among them, crosses as the message of that
// status, with U+FFFD for each run of bytes that is not valid UTF-8, which a string field
// of the message Status cannot hold (decision 10). A plugin listens on a remote
// hook through the key of the definition that owns the hook, whose value in this process
// sends a Register of kind listener; the process never calls the kernel's On for a
// remote hook, so the host sets no kernel.Config.Listeners (the addition of 2026-12-01
// under decision 35).
package remotehost
