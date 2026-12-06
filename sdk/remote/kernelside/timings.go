// SPDX-License-Identifier: Apache-2.0

// Package kernelside is the kernel side of the remote protocol (ADR-063 decision 9), in
// the directory that the addition of 2026-11-30 under ADR-041 decision 35 names. Its seam,
// Over, and its TLS dial, Dial, take its construction data, Timings. Dial takes also the
// Files of the owner answers of 2026-12-05 on group 2, a later addition under decision
// 35: the plugin id and the paths of the kernel's pair and of the pin, which it reads at
// each dial; and a connection that it makes reads the pin again as its handshake passes
// and every liveness interval, Timings.Ping, after, so that a pin that is deleted or
// replaced ends the session with revoked (decision 26).
//
// Where decisions 1 to 34 are silent or leave a choice, it follows the readings of the
// protocol and the rule on effect ids of the addition of 2026-12-01 under decision 35, and
// the second owner answers of 2026-12-01 on group 1, a later addition under that decision: a
// panic of a hook of its caller, Peer.Register, Peer.Unregister or Peer.Callback, or of
// the methods of the error that it returns, is recovered on the goroutine of the kernel
// side that runs it, logged with its value and its stack, and ends the session as a
// refusal that fails the proxy, with INTERNAL and no Bye, as a panic of the gate's
// verdict does; and an Identify that no Open waits for, one whose re is not the id of
// Open or a second Identify of the session, is a broken rule that ends the session with
// Bye with protocol (reading 3 of that set). It follows also the owner answers of
// 2026-12-02 on group 1, the addition of that date under decision 35: a panic of
// Peer.ValidID, which runs inside the handshake bound as the verdict does, follows the rule
// of a panic of the verdict, so the session ends and the connection closes before the same
// panic is raised again to the caller of Handshake; a Result that the caller's answer to
// a callback would make pass 4 MiB is sent with bound and no payload, and the session
// stays; and, a known ceiling kept as built, the reader of the session sends its own
// answers under the lock of the stream's sends, so a plugin that stops reading stalls it
// until the cut of a frame write at Timings.Pong ends the session as lost (reading 9 of
// the addition of 2026-12-01), while a step, Handshake, Activate, UpdateConfig or
// Deactivate, waits for that lock no longer than its own deadline, by that reading, and
// the end of a session closes its side by its deadline, since a frame that takes that
// lock once the stream's context has ended is not sent. It follows also the second owner
// answers of 2026-12-02 on group 1, a later addition under decision 35: the text of each
// status that it writes into a frame of the session, the Result of a refusal of a hook of
// its caller or of the caller's answer to a callback and the Bye of a denial of the gate
// among them, crosses as the message of that status, with U+FFFD for each byte of the text
// or of the reason that is not valid UTF-8, as grpc-go writes the message of the status of
// a call, since a string field of the message Status cannot hold such a byte. The code is
// kept, and so is each reason of the closed list of decision 10, all valid UTF-8, so the
// frame is answered, and the session stays or ends, as for the same frame with a text that
// is valid UTF-8. It follows also the owner answers of 2026-12-03 on group 1, a later
// addition under decision 35: Deactivate sends a Deactivate only on a session on which an
// Activate was sent, and on any other ends the session at once with its Bye, OK with the
// message deactivated, with no wait for a Deactivated that cannot come; and a field of type
// string of its own that is not valid UTF-8 is refused before the send, with an error that
// names the field, and the message that would carry it is not sent: Handshake refuses a
// release or a feature name so and closes the connection, and Activate refuses a
// generation so, with the activation not ACTIVE on the wire and the session kept. The text
// of a status is not refused: it crosses with U+FFFD, as above. It follows also the owner
// answers of 2026-12-04 on group 1, a later addition under decision 35: a function of its
// caller that calls runtime.Goexit takes the form of a panic of that function, so a
// verdict or a ValidID that calls it is never an admission and a hook that calls it ends
// the session with INTERNAL; ValidID runs inside the handshake bound; a frame of the plugin
// that the decoder of its transport cannot read, or, by the second owner answers of that
// date, whose form its transport refuses on receipt, ends the session with protocol, a
// reading of texts of grpc-go that are not an API; and Peer.Register and Peer.Unregister
// must each return well within Timings.Pong, since the reader of the session runs them,
// with no bound of its own, and the Pong and the answers wait behind them.
package kernelside

import "time"

// Timings is the construction data of the kernel side (ADR-041 decision 16, its last
// bullet): the values of the table of decision 16 that the ADR gives and the reconnect
// values of decision 18, in one value whose zero value is the values written there, since
// a field left zero takes its written value (Resolve). The waits after which a provider of
// sidecars offers an endpoint again are values of that provider, sidecars-static, and not
// of the kernel side (the owner answers of 2026-12-05 on group 2, answer G2-QB, under
// decision 35). The proxy of a release passes the zero value; the proxy of the test
// distribution and the tests pass shorter values. No file, row config or key sets them.
type Timings struct {
	// Decision 16.
	Handshake    time.Duration // the dial, the TLS handshake, Hello, Open, Identify and the gate's verdict
	UpdateConfig time.Duration // UpdateConfig to ConfigUpdated
	Ping         time.Duration // the interval of the liveness check
	Pong         time.Duration // the wait for the Pong of a Ping
	Deactivate   time.Duration // Deactivate to Deactivated, at most half the kernel's dispose deadline
	// Decision 18.
	Budget     time.Duration // the reconnect budget, from a loss
	FirstWait  time.Duration // the wait before the second dial after a loss, doubling
	LastWait   time.Duration // the longest wait
	Jitter     float64       // the part of each wait that is changed at random, at most
	Held       time.Duration // the time ACTIVE on the wire after which a session is held
	Losses     int           // the sessions lost, none of them held, that fail the proxy with flapping
	LossWindow time.Duration // within which those sessions are lost
}

// Resolve returns t with each field that is zero, or below zero, set to the value that
// ADR-041 writes.
func (t Timings) Resolve() Timings {
	for _, f := range []struct {
		v *time.Duration
		d time.Duration
	}{
		{&t.Handshake, 2 * time.Second}, {&t.UpdateConfig, 2 * time.Second}, {&t.Ping, 10 * time.Second},
		{&t.Pong, 5 * time.Second}, {&t.Deactivate, 2 * time.Second},
		{&t.Budget, 30 * time.Second}, {&t.FirstWait, 250 * time.Millisecond}, {&t.LastWait, 5 * time.Second},
		{&t.Held, 60 * time.Second}, {&t.LossWindow, 10 * time.Minute},
	} {
		if *f.v <= 0 {
			*f.v = f.d
		}
	}
	if t.Jitter <= 0 {
		t.Jitter = 0.2
	}
	if t.Losses <= 0 {
		t.Losses = 8
	}
	return t
}
