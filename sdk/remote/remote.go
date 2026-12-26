// SPDX-License-Identifier: Apache-2.0

// Package remote is the root package of the module of the remote protocol (ADR-063 decisions 5 and
// 43): the one declaration of the majors that the module speaks, the statuses of ADR-041 decision
// 10 in both directions, the names of the call metadata, the form of the activation id and the
// bounds of ADR-041 decision 19, which the kernel side, sdk/remotehost and the generated adapters
// share, and the contract of a generated adapter.
package remote

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Majors returns the majors of the remote protocol that this version of the module
// speaks, ascending, with no major twice, in the type of Hello.majors, as a new slice on
// each call, so that no importer changes it for another (ADR-048 decision 37). It is the
// one list: sdk/remotehost and the kernel side send it in Hello, plugingen writes it as
// requires.remoteProtocol and the builder as serves.remoteProtocol. Its body is one
// return of a literal, which a reader of the source reads (ADR-044 decision 35).
func Majors() []uint32 { return []uint32{0} }

// The names of the call metadata (ADR-041 decisions 9 and 10): on each call of a
// definition's service the activation id and the effect_id, in decimal, of the
// registration that the call is for; the trailer that carries the reason of a status; and
// that of the name of an error that the enum Error of the definition's proto declares.
const (
	MetadataActivation = "aiops-activation"
	MetadataEffect     = "aiops-effect"
	MetadataReason     = "aiops-reason"
	MetadataError      = "aiops-error"
)

// The reasons of the closed list of ADR-041 decision 10. The list grows by addition, and a
// receiver that does not know a reason, or gets none, acts on the code alone.
const (
	ReasonInactiveEffect = "inactive-effect"
	ReasonInactive       = "inactive"
	ReasonGateCheck9     = "gate-check-9"
	ReasonGateCheck3     = "gate-check-3"
	ReasonBound          = "bound"
	ReasonUnknown        = "unknown"
	ReasonProtocol       = "protocol"
	ReasonRevoked        = "revoked"
)

// Status is a status of ADR-041 decision 10: the code of the transport, a reason of the closed list
// or none, and the text, which a receiver logs as data and never as a format. On a call of a
// definition's service the code is the transport's status code and the reason the trailer
// MetadataReason; in a session message the three are the fields of the message Status.
type Status struct {
	Code    codes.Code
	Reason  string
	Message string
}

// StatusOf returns the status that err crosses the boundary as: a status that was read keeps its code
// and reason; an error that matches kernel.ErrInactiveEffect, as a registration on an inactive context
// does, is inactive-effect; one that matches kernel.ErrInactive is inactive; the errors of a context are
// CANCELLED and DEADLINE_EXCEEDED; any other error, a contribution's own and an *Error whose code is OK,
// which no status that was read is, among them, is UNKNOWN, so that no error crosses as OK (ADR-041
// decision 10). The text is the error's: an error that wraps an *Error crosses with the text of the
// whole error, and an *Error itself keeps its own (the owner answers of 2026-12-04 on group 1, under
// decision 35). A panic is INTERNAL, which the side that recovers it writes.
func StatusOf(err error) Status {
	var e *Error
	switch {
	case err == nil:
		return Status{Code: codes.OK}
	case errors.As(err, &e) && e.Code != codes.OK:
		s := e.Status
		if err != error(e) {
			s.Message = err.Error()
		}
		return s
	case errors.Is(err, kernel.ErrInactiveEffect):
		return Status{codes.FailedPrecondition, ReasonInactiveEffect, err.Error()}
	case errors.Is(err, kernel.ErrInactive):
		return Status{codes.FailedPrecondition, ReasonInactive, err.Error()}
	case errors.Is(err, context.Canceled):
		return Status{codes.Canceled, "", err.Error()}
	case errors.Is(err, context.DeadlineExceeded):
		return Status{codes.DeadlineExceeded, "", err.Error()}
	}
	return Status{codes.Unknown, "", err.Error()}
}

// ContributionStatus returns the status that err, not nil, crosses as when a contribution returns
// it on a call of its definition's service whose context is ctx (ADR-041 decision 10). It is the
// contribution's own error, UNKNOWN with the error's text, whatever err is: a status that it read
// from a callback or a call of its own, an *Error, kernel.ErrInactive and kernel.ErrInactiveEffect
// included, so that none crosses as a refusal of the proxy or of the host. Only the rows of the
// caller's context keep their code: an error that is the error of ctx, which has ended, is
// CANCELLED or DEADLINE_EXCEEDED, with its text.
func ContributionStatus(ctx context.Context, err error) Status {
	s := Status{Code: codes.Unknown, Message: err.Error()}
	if done := ctx.Err(); done != nil && errors.Is(err, done) {
		s.Code = StatusOf(done).Code
	}
	return s
}

// ValidUTF8 returns an error that names the first field of type string of m that does not hold
// valid UTF-8, or nil: a plain field, a list whose element, or a map whose key or value, is not; it
// does not read the messages that m holds. The code that the adapter generator writes checks each
// message of a definition with it before it sends, since the encoder of the transport refuses such
// a string with INTERNAL: the kernel half returns the error and makes no call, and the handler
// returns it as the contribution's own error (ADR-041 decision 10, its note of 2026-12-02). The
// fields of a definition's messages are plain strings.
func ValidUTF8(m protoreflect.ProtoMessage) error {
	r := m.ProtoReflect()
	fields := r.Descriptor().Fields()
	for i := range fields.Len() {
		f, valid := fields.Get(i), true
		switch v := r.Get(f); {
		case f.IsMap():
			v.Map().Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
				valid = (f.MapKey().Kind() != protoreflect.StringKind || utf8.ValidString(k.String())) &&
					(f.MapValue().Kind() != protoreflect.StringKind || utf8.ValidString(v.String()))
				return valid
			})
		case f.Kind() != protoreflect.StringKind:
		case f.IsList():
			for j := range v.List().Len() {
				valid = valid && utf8.ValidString(v.List().Get(j).String())
			}
		default:
			valid = utf8.ValidString(v.String())
		}
		if !valid {
			return errors.New("the field " + string(f.FullName()) + " is not valid UTF-8")
		}
	}
	return nil
}

// Err returns the Go value that a receiver reads from s, or nil for OK. inactive-effect matches
// kernel.ErrInactiveEffect and kernel.ErrInactive, as the kernel's own refusal of an inactive
// context does; inactive matches kernel.ErrInactive; CANCELLED and DEADLINE_EXCEEDED match the
// errors of a context. Each is an *Error that keeps the status, as is every other status that has
// no Go value of its own: a refusal that names its rule, UNAVAILABLE, which a dispatcher's breaker
// counts as any error, and a code with a reason that the receiver does not know, or none. UNKNOWN
// and INTERNAL, a contribution's error and a panic, are a plain error with the text.
func (s Status) Err() error {
	var is []error
	switch {
	case s.Code == codes.OK:
		return nil
	case s.Code == codes.Unknown || s.Code == codes.Internal:
		return errors.New(s.Message)
	case s.Code == codes.FailedPrecondition && s.Reason == ReasonInactiveEffect:
		is = []error{kernel.ErrInactiveEffect, kernel.ErrInactive}
	case s.Code == codes.FailedPrecondition && s.Reason == ReasonInactive:
		is = []error{kernel.ErrInactive}
	case s.Code == codes.Canceled:
		is = []error{context.Canceled}
	case s.Code == codes.DeadlineExceeded:
		is = []error{context.DeadlineExceeded}
	}
	return &Error{Status: s, is: is}
}

// Error is a status that a side read: it keeps the status, so that it crosses again
// unchanged, and matches the Go values of its row.
type Error struct {
	Status
	is []error
}

// Error writes the code, the reason and the text.
func (e *Error) Error() string {
	s := e.Code.String()
	if e.Reason != "" {
		s += " (" + e.Reason + ")"
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// Unwrap returns the Go values that the status matches.
func (e *Error) Unwrap() []error { return e.is }

// ID is the activation id of ADR-041 decision 12: the replica, 16 bytes that the kernel
// process draws from the system's random source when it boots, and the epoch, the
// proxy's count of its activations in that process, from 1.
type ID struct {
	Replica [16]byte
	Epoch   uint64
}

// String writes the id as a log and the metadata MetadataActivation write it: the replica
// in hexadecimal, a "/" and the epoch in decimal.
func (id ID) String() string {
	return hex.EncodeToString(id.Replica[:]) + "/" + strconv.FormatUint(id.Epoch, 10)
}

// The bounds of ADR-041 decision 19 on what a peer may send, which the receiver checks
// before it uses the content, the kernel side and each SDK alike. The bound on the
// sessions that a proxy row loses is a value of decision 18, which the kernel side holds.
const (
	HelloBytes        = 4096    // a Hello, as encoded
	HelloMajors       = 16      // the majors of a Hello
	HelloDiagnostics  = 8       // the entries of Hello.diagnostics
	DiagnosticKey     = 64      // the bytes of a key of Hello.diagnostics
	DiagnosticValue   = 256     // the bytes of a value of Hello.diagnostics
	MessageBytes      = 4 << 20 // any other message, as encoded, in either direction
	VersionBytes      = 64      // the bytes of Identify.version
	IdentifyNames     = 64      // the definitions of Identify, and its feature names
	NameBytes         = 128     // the bytes of each of those names
	Registrations     = 256     // the registrations that one activation holds
	CallbacksInFlight = 64      // the callbacks in flight on one activation
)

// HelloBound returns the bound of ADR-041 decision 19 that raw, the bytes of a Hello as they were
// received, passes, with the size that passes it, or "" when it passes none. The Hello is measured as
// encoded and not as decoded: a field that the decoder keeps once, as a kind sent again or an entry of
// diagnostics whose key is sent again, counts each time it was sent. It reads fields 1, majors, and 3,
// diagnostics, whose entries have the key 1 and the value 2, the numbers of the frozen message (ADR-060
// decision 42). A record that does not parse ends the reading, and the decoder refuses the bytes.
func HelloBound(raw []byte) (string, int) {
	if len(raw) > HelloBytes {
		return strconv.Itoa(HelloBytes) + " bytes", len(raw)
	}
	var majors, entries, key, value int
	records(raw, func(num protowire.Number, typ protowire.Type, v []byte) {
		switch {
		case num == 1 && typ == protowire.VarintType:
			majors++
		case num == 1 && typ == protowire.BytesType: // packed
			for n := 0; len(v) > 0 && n >= 0; v, majors = v[n:], majors+1 {
				if _, n = protowire.ConsumeVarint(v); n < 0 {
					return
				}
			}
		case num == 3 && typ == protowire.BytesType:
			entries++
			records(v, func(num protowire.Number, typ protowire.Type, v []byte) {
				switch {
				case num == 1 && typ == protowire.BytesType:
					key = max(key, len(v))
				case num == 2 && typ == protowire.BytesType:
					value = max(value, len(v))
				}
			})
		}
	})
	switch {
	case majors > HelloMajors:
		return strconv.Itoa(HelloMajors) + " majors", majors
	case entries > HelloDiagnostics:
		return strconv.Itoa(HelloDiagnostics) + " diagnostics", entries
	case key > DiagnosticKey:
		return "a key of " + strconv.Itoa(DiagnosticKey) + " bytes", key
	case value > DiagnosticValue:
		return "a value of " + strconv.Itoa(DiagnosticValue) + " bytes", value
	}
	return "", 0
}

// records calls f with the number, the type and the value of each record of b, the bytes of a message,
// the value of a record of type bytes without its length, until b ends or a record does not parse.
func records(b []byte, f func(protowire.Number, protowire.Type, []byte)) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return
		}
		m := protowire.ConsumeFieldValue(num, typ, b[n:])
		if m < 0 {
			return
		}
		v := b[n : n+m]
		if typ == protowire.BytesType {
			v, _ = protowire.ConsumeBytes(v)
		}
		f(num, typ, v)
		b = b[n+m:]
	}
}

// Adapter is the contract of a generated adapter of a definition, which the main of a remote Go
// plugin passes to sdk/remotehost (ADR-041 decision 35, addition of 2026-11-30). In the plugin
// process its plugin half provides the key of its definition, whose registrations and callbacks
// cross the session of the activation, and serves the service of the definition, whose calls name a
// registration (ADR-063 decision 8; ADR-041 decisions 4, 8, 9 and 13).
type Adapter interface {
	// Definition returns the name@major.minor of the definition, which
	// Identify.definitions carries (ADR-041 decision 6).
	Definition() string
	// Key returns the key that the adapter provides in the plugin process.
	Key() kernel.AnyKey
	// Provide provides Key on c, the context of a fiber that sdk/remotehost mounts for
	// one activation, with a value whose registrations and callbacks go through s.
	Provide(c *kernel.Context, s Session) error
	// Serve registers the service of the definition on r. A handler finds the target of the
	// registration of its definition that the metadata of its call names with target, whose error
	// it returns as it is, and returns an error of the target, or a reply that ValidUTF8 refuses,
	// as the status that ContributionStatus gives it, through Status.Err: sdk/remotehost turns an
	// error that is not a status of the transport into its status (StatusOf), a reply over
	// MessageBytes into bound, and a panic into INTERNAL.
	Serve(r grpc.ServiceRegistrar, target func(ctx context.Context, definition string) (any, error))
}

// HookAdapter is the Adapter of a definition that owns hooks marked remote, which Hooks lists. The
// listeners of the plugin on them cross as a Register of its definition whose target is the func
// that the plugin gave to On of the gate. One that provides no key returns nil from Key.
type HookAdapter interface {
	Adapter
	Hooks() []string
}

// Session is what sdk/remotehost gives an adapter for one activation.
type Session interface {
	// Register sends a Register of the activation and holds target as that registration, as an
	// effect of c's fiber labelled r.Label whose disposal sends Unregister. The target is served
	// from the send, since the kernel may call a registration that it has accepted before its
	// Result is read, and is dropped when the Result refuses. It returns the error that a refusing
	// Result reads as, and one that matches kernel.ErrInactiveEffect once the activation is not
	// ACTIVE on the wire or c's fiber is unloading.
	Register(c *kernel.Context, r Registration, target any) error
	// Callback sends a Callback of the activation whose timeout is what is left of the deadline of ctx,
	// and returns the payload of the Result that answers it, or the error that its status reads as.
	Callback(ctx context.Context, definition, method string, payload, handle []byte) ([]byte, error)
	// Names lists, sorted, the names of the contributions of definition that the
	// activation holds: those registered and not yet disposed.
	Names(definition string) []string
}

// Invoker is the call path of the kernel side (ADR-063 decision 9), through which the
// kernel half of a generated adapter calls the service of its definition: a unary call
// of method, its full name, for the registration effect of the activation.
type Invoker interface {
	Invoke(ctx context.Context, effect uint64, method string, in, out any) error
}

// ErrNotOffered is what a dispatch method of the registry of a contrib definition answers in a
// plugin process, where it makes no call (ADR-041 decision 35, addition of 2026-11-30, answer 11).
var ErrNotOffered = errors.New("not offered to a remote plugin")

// Registration is what a Register carries besides the activation and the effect id (ADR-041
// decision 8), and the label of its effect.
type Registration struct {
	Definition  string // name@major.minor
	Label       string // the ledger label of the effect on the registering fiber
	Name        string // a contribution: its name
	Spec        []byte // and its spec, as the definition's proto has it
	Hook, Stage string // a listener, where Hook is set: its hook and its stage
}

// CallbackServer and ListenServer are the wire forms through which the proxy serves a
// callback, and a listener on a hook marked remote (the owner answers of 2026-12-05 on group
// 2, answer G2-Q7, under ADR-041 decision 35). Their types are those of the standard library
// and sdk/kernel, so a provider implements them with no import of this module. The proxy
// asserts them after the checks of decision 13, on what its table answers for the key, and
// answers unknown where that has none. The generated Callbacks of a definition of sdk/def is
// a CallbackServer over the value of its key, since no provider of such a key has a method
// beside its interface (ADR-064 decision 39); the test definition probe has both by hand.

// CallbackServer is the value of a key marked callback that answers a Callback: the
// payload of its Result for its method, payload and handle. An error that matches
// errors.ErrUnsupported names a method that the definition does not have: unknown.
type CallbackServer interface {
	ServeCallback(ctx context.Context, method string, payload, handle []byte) ([]byte, error)
}

// ListenServer is the value of the key that owns a hook marked remote: for a listener
// Register it puts on the chain of hook at stage, as an effect of c's fiber, a listener
// that calls the plugin through call with the full name of a call of the definition's
// service, its request and its reply (decision 14).
type ListenServer interface {
	ServeListen(c *kernel.Context, hook, stage string, call func(ctx context.Context, method string, in, out any) error) error
}
