// SPDX-License-Identifier: Apache-2.0

// Package remote is the root package of the module of the remote protocol (ADR-063
// decisions 5 and 43): the one declaration of the majors that the module speaks, the
// statuses of ADR-041 decision 10 in both directions, the names of the call metadata, the
// form of the activation id and the bounds of ADR-041 decision 19, which the kernel
// side, sdk/remotehost and the generated adapters share, and the contract of a generated
// adapter.
//
// This commit states it in its tests: what follows is a stub.
package remote

import "google.golang.org/grpc/codes"

// Majors returns the majors of the remote protocol that this version of the module speaks.
func Majors() []uint32 { return nil }

// The names of the call metadata.
const (
	MetadataActivation = ""
	MetadataEffect     = ""
	MetadataReason     = ""
)

// The reasons of the closed list of ADR-041 decision 10.
const (
	ReasonInactiveEffect = ""
	ReasonInactive       = ""
	ReasonGateCheck9     = ""
	ReasonGateCheck3     = ""
	ReasonBound          = ""
	ReasonUnknown        = ""
	ReasonProtocol       = ""
	ReasonRevoked        = ""
)

// Status is a status of ADR-041 decision 10.
type Status struct {
	Code    codes.Code
	Reason  string
	Message string
}

// StatusOf returns the status that err crosses the boundary as.
func StatusOf(err error) Status { return Status{} }

// Err returns the Go value that a receiver reads from s.
func (s Status) Err() error { return nil }

// Error is a status read back that has no Go value of its own.
type Error struct{ Status }

func (e *Error) Error() string { return "" }

// ID is the activation id of ADR-041 decision 12.
type ID struct {
	Replica [16]byte
	Epoch   uint64
}

func (id ID) String() string { return "" }

// The bounds of ADR-041 decision 19.
const (
	HelloBytes        = 0
	HelloMajors       = 0
	HelloDiagnostics  = 0
	DiagnosticKey     = 0
	DiagnosticValue   = 0
	MessageBytes      = 0
	VersionBytes      = 0
	IdentifyNames     = 0
	NameBytes         = 0
	Registrations     = 0
	CallbacksInFlight = 0
)

// Adapter is the contract of a generated adapter of a contrib definition.
type Adapter interface {
	// Definition returns the name@major.minor of the definition.
	Definition() string
}
