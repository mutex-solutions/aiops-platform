// SPDX-License-Identifier: Apache-2.0

// Package kernelside is the kernel side of the remote protocol (ADR-063 decision 9), in
// the directory that the addition of 2026-11-30 under ADR-041 decision 35 names. Its seam,
// Over, and the TLS dial of group 2, Dial, take its construction data, Timings.
//
// This commit states Timings in its test: Resolve is a stub.
package kernelside

import "time"

// Timings is the construction data of the kernel side (ADR-041 decision 16, its last
// bullet): the values of the table of decision 16 that the ADR gives and those of
// decision 18, in one value whose zero value is the values written there.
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
	FirstOffer time.Duration // the wait before the provider offers a reported endpoint again, doubling
	LastOffer  time.Duration // the longest wait before an offer
	OfferReset time.Duration // a report that follows an offer by this or more starts from FirstOffer
}

// Resolve returns t with each zero field set to the value that ADR-041 writes.
func (t Timings) Resolve() Timings { return t }
