// SPDX-License-Identifier: Apache-2.0

// Package llmproviders is the registry of the upstreams that serve a model
// (00-decisions.md:229 and section 2.1 row 13; 07-c4-plugin-sdk.md section 4.3). A provider is a
// contribution: one row, one upstream. The provider of Key is the dispatcher, the model gateway,
// and the only caller of a provider: it scrubs each request, meters each call under its run and
// holds the caps and the budget (03-c3-kernel.md section 8.7). So Registry has no method that
// calls a provider, since any plugin may resolve Key and such a method would be a way to a model
// around all of that: a consumer asks the dispatcher through the key that it serves for it.
//
// The dispatcher guards each call per tenant and row, with a deadline, a cap on the calls in
// flight and a breaker (07-c4-plugin-sdk.md:520). An *Overloaded and an ErrRequest are answers of
// an upstream that works, so neither counts as a failure to the breaker, and the dispatcher
// passes each on unchanged: the job that asked snoozes on the first (03-c3-kernel.md:510).
//
// The package also fixes the file form of a cassette, a recording of the calls of a provider
// (ADR-054 decision 15), with the Recorder that makes one and the Replay that answers from it.
//
// The package imports the standard library and sdk/kernel only.
package llmproviders
