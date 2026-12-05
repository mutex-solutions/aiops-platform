package boot

import "errors"

// Handshake is the handshake entry of the gate on one remote row (ADR-063 decisions 15,
// 16 and 57; ADR-041 decision 7). A stand-in: it is not built yet, and it admits nothing.
type Handshake struct{}

// NewHandshake returns the handshake entry of the row whose plugin.yaml install kept.
func NewHandshake(d Distribution, kept []byte) (*Handshake, error) { return &Handshake{}, nil }

// ValidID checks Identify.plugin.
func (*Handshake) ValidID(id string) error { return notBuilt() }

// Verdict judges the two Hello lists and the first message.
func (*Handshake) Verdict(kernel, plugin []uint32, digest string, definitions []string) error {
	return notBuilt()
}

// Register judges a Register.
func (*Handshake) Register(definition, hook, stage string) error { return notBuilt() }

// Callback judges a Callback.
func (*Handshake) Callback(definition string) error { return notBuilt() }

func notBuilt() error { return errors.New("the handshake entry of the gate is not built") }
