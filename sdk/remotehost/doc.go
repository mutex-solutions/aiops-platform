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
// 2026-12-01 under decision 35). A callback whose context ends while it waits for the
// lock, or while its own Send waits for the window of the transport, which a kernel
// that reads nothing never opens, returns then with the error of its context: its frame
// stays queued in the transport, and a Result for it is dropped. The disposer of a
// registration waits for the lock and the Send of its Unregister in the same way, no
// longer than its dispose deadline, so the fiber that disposes it ends, which the
// kernel of the process marks leaked, as it marks any disposer that runs to that
// deadline; Register waits with no limit but the end of the session. The reader keeps
// at most one Pong and one Result unknown pending, from
// the frame it answers until the send returns: a Ping, or a frame of an unknown kind, that
// arrives while the answer of its kind is pending adds nothing and gets no answer of its
// own (decision 19, its second note of 2026-12-02). A callback whose context has ended
// once it holds the lock, cancelled or past its deadline, is not sent and returns the
// error of its context, CANCELLED or DEADLINE_EXCEEDED (decision 10, its note of
// 2026-12-02). The text of each status that a session sends, in a Result, an Activated or
// a ConfigUpdated, the error of Apply or Commit among them, crosses as the message of that
// status, with U+FFFD for each byte of its reason or its message that is not valid UTF-8,
// as grpc-go writes the message of the status of a call, since a string field of the
// message Status cannot hold such a byte, and its code kept (decision 10, its second note
// of 2026-12-02); the plugin sends no Bye, and Deactivated carries no status. The error of
// Apply, of Commit or of the Provide of an adapter crosses in Activated or ConfigUpdated as
// the plugin's own error, UNKNOWN with its whole text, whatever it wraps, so that none
// crosses as OK or as a refusal of the proxy, and only the error of the context of its
// step, which has ended, keeps the row of that context (decisions 9 and 10). An error of
// Apply, of Commit or of the Provide of an adapter whose Error, As, Is or Unwrap panics, as
// the Error of a typed nil pointer may, is read inside a recover: its value and its stack
// go to the log, Activated or ConfigUpdated carries INTERNAL with no reason, the row of
// decision 10 for a panic, and the process goes on. A name that the code of a plugin gives
// a Register, its definition, name, hook or stage, or a Callback, its definition or
// method, and that is not valid UTF-8 is refused with an error that names its field,
// before an effect id is taken, and nothing is sent (decision 10, its second note of
// 2026-12-02). The owner answers of 2026-12-03 on group 1 give every other field of type
// string that the plugin sends the same rule: Serve refuses at start, with an error that
// names the field, a version, a plugin id or a definition of an adapter that is not valid
// UTF-8, the fields of Identify (decision 10, its note of 2026-12-03). A plugin listens on a remote hook through the key of the definition that
// owns the hook, whose value in this process sends a Register of kind listener; the
// process never calls the kernel's On for a remote hook, so the host sets no
// kernel.Config.Listeners (the addition of 2026-12-01 under decision 35). A call that the
// plugin does not serve, of a method that the service of a definition does not have or of
// a service that is not registered, is answered UNIMPLEMENTED with the reason unknown, and
// the activation and the session stay (decisions 8 and 10).
//
// The owner answers of 2026-12-04 on group 1, a seventh dated addition under ADR-041
// decision 35, give the host these rules. An Activated or a ConfigUpdated that would pass
// 4 MiB with the id it is sent with, which only the text of its status can make it do, is
// sent with RESOURCE_EXHAUSTED, the reason bound and its text cut (decision 19). A panic of
// the plugin's Apply or Decode, or of an adapter's Provide, is recovered, its value and its
// stack go to the log, and the Activated or the ConfigUpdated of its step carries INTERNAL
// with no reason (decision 10). The known ceiling of that set, by which a panic of the
// plugin's hand-off, which the kernel of the process calls and contains as an error,
// crossed as UNKNOWN, is withdrawn by the second owner answers of that date, below. An
// Activate whose id an activation of another session holds
// is refused protocol, and that activation stays. The host builds on every platform on
// which grpc-go, which it links, builds, as the second owner answers of that date read
// that answer, below, and serves the Unix socket form of decision 23 only on the platforms
// that the build constraint unix names. A second Hello on a
// connection is refused protocol before it is read, as built. An error that wraps a status
// that a side read crosses with the text of the whole error (remote.StatusOf).
//
// The second owner answers of 2026-12-04, an eighth dated addition under ADR-041 decision
// 35, give the host these rules. Code of the plugin that calls runtime.Goexit, the
// plugin's Apply and Decode, an adapter's Provide and the handler of a contribution, is
// read as a panic of that code (answer 1), and so is the plugin's hand-off: the code runs
// on a goroutine of its own, the runtime.Goexit is logged with its stack, naming the code,
// and the Activated, the ConfigUpdated or the call of its step is answered with INTERNAL
// and no reason, while the goroutine that waits for the code, the kernel's worker, one of
// the session or that of a call, goes on, so the activation ends with its session. A panic
// of the plugin's hand-off, which the kernel of the process recovers and Fiber.Commit
// returns as a *kernel.PanicError, is logged with its value, since the kernel keeps no
// stack of it, and the ConfigUpdated of its step carries INTERNAL with no reason (answer
// 2). The host builds on every platform on which grpc-go builds, in place of every
// platform of the Go modules of the SDK: grpc-go v1.82.1, the version that the register
// pins, does not build for plan9, whose package syscall does not declare the errors that
// its clientconn.go names, so neither does the host, a limit of grpc-go at that version
// (answer 4).
//
// The owner answers of 2026-12-05, a ninth dated addition under ADR-041 decision 35, read
// the methods of the error that the plugin's Apply or Decode or an adapter's Provide
// returns as part of that code (answer 1). The code runs on the goroutine of guard, which
// reads there the text of the error and what the status of the step reads of it, whether
// it holds a panic that a guard recovered and whether it is context.Canceled or
// context.DeadlineExceeded, and hands on an error that carries those results and calls no
// method of the plugin's error, so neither the goroutine of the session's changes nor the
// kernel of the process calls one. A method that panics or calls runtime.Goexit is read as
// a panic of the code that returned the error: it is logged, naming the code, and the
// Activated or the ConfigUpdated of its step carries INTERNAL with no reason. The goroutine
// of the session's changes disposes of the activation from a deferred call, so the
// activation ends with its session whatever ends that goroutine.
//
// The addition of 2026-12-23 under ADR-041 decision 35 gives the telemetry of the process
// its way. While the process holds an activation, the lines of its log, those of the host and
// of its kernel, the logger of the plugin among them, go to the newest activation as Logs, at
// the level Info and above, as the kernel process logs. A logging call never waits: the lines
// wait in a buffer of 1,000, which drops the oldest and says how many, and cross once a
// second, before the answer of a step and before Deactivated. With no activation they go to
// the standard error stream, and so do the lines that a lost session left. The kernel drops a
// line with an attribute past its bounds, as a stack is, so an attribute that the defaults of
// those bounds refuse stands in the text of the line. The metrics and the spans cross through
// the adapters of the package telemetry, which a main passes to Serve.
package remotehost
