package remote

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// ValidUTF8 names the first field of type string of a message that holds a string that is
// not valid UTF-8, which the encoder of the transport refuses with INTERNAL (ADR-041
// decision 10, its notes of 2026-12-02 and 2026-12-03): a plain field, an element of a
// list, and a key or a value of a map, as Identify.definitions, Open.features and
// Hello.diagnostics are. A message whose strings are valid UTF-8 passes.
func TestValidUTF8(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    protoreflect.ProtoMessage
		want string // the field named, or "" for none
	}{
		{"a plain field", &remotev0.Identify{Plugin: "p", Version: "1.0.\xff"}, "aiops.remote.v0.Identify.version"},
		{"an element of a list", &remotev0.Identify{Plugin: "p", Definitions: []string{"echoers@0.2", "stampers@0.\xff"}}, "aiops.remote.v0.Identify.definitions"},
		{"a value of a map", &handshake.Hello{Diagnostics: map[string]string{"sdk": "x", "release": "\xc3"}}, "aiops.remote.handshake.Hello.diagnostics"},
		{"a key of a map", &handshake.Hello{Diagnostics: map[string]string{"sdk\xff": "x"}}, "aiops.remote.handshake.Hello.diagnostics"},
		{"valid UTF-8", &remotev0.Identify{Plugin: "p", Version: "1.0.0", Definitions: []string{"échos@0.2"}, Features: []string{"ä"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidUTF8(tc.m)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != "the field "+tc.want+" is not valid UTF-8") {
				t.Errorf("ValidUTF8(%v) = %v, want the field %q named", tc.m, err, tc.want)
			}
		})
	}
}

// Majors is the one list of the majors that the module speaks (ADR-048 decision 37): [0]
// at S2b (ADR-063 decision 5), ascending, with no major twice, a new slice on each call,
// and a function whose body is a literal return, so that a reader of the source reads it
// (ADR-044 decision 35).
func TestMajors(t *testing.T) {
	got := Majors()
	if !slices.Equal(got, []uint32{0}) || !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Fatalf("Majors() = %v, want [0]", got)
	}
	got[0] = 7
	if again := Majors(); again[0] != 0 {
		t.Errorf("a caller changed the majors: %v", again)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "remote.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	literal := false
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "Majors" && fn.Recv == nil && len(fn.Body.List) == 1 {
			if r, ok := fn.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
				lit, ok := r.Results[0].(*ast.CompositeLit)
				literal = ok && !slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool { b, ok := e.(*ast.BasicLit); return !ok || b.Kind != token.INT })
			}
		}
	}
	if !literal {
		t.Error("Majors is not one return of a literal of integers")
	}
}

// Each row of the table of ADR-041 decision 10, sent by one side and read by the other:
// the status that a Go error crosses as, a code and a reason of the closed list with the
// text as the message, and the Go value that the status reads back as. A row with a Go
// value of its own reads as it; a refusal that names its rule, UNAVAILABLE, and a code
// whose reason the receiver does not know or that has none read as an *Error that keeps
// the status and acts on the code alone; a contribution's own error and a panic read as a
// plain error with the text. The text crosses as data, never as a format.
func TestStatuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error   // the Go error a side sends, or nil for a status only read
		status Status  // what it crosses as, and what is read
		is     []error // what the error read back matches
		isNot  []error // and does not
		plain  bool    // it reads back as a plain error with the text
	}{
		{"inactive-effect", fmt.Errorf("register: %w", kernel.ErrInactiveEffect), Status{codes.FailedPrecondition, "inactive-effect", "register: cannot create effect on inactive context"},
			[]error{kernel.ErrInactiveEffect, kernel.ErrInactive}, nil, false},
		{"the kernel's refusal of an inactive context", errors.Join(kernel.ErrInactiveEffect, kernel.ErrInactive),
			Status{codes.FailedPrecondition, "inactive-effect", "cannot create effect on inactive context\ninactive context"},
			[]error{kernel.ErrInactiveEffect, kernel.ErrInactive}, nil, false},
		{"inactive", fmt.Errorf("echo: %w", kernel.ErrInactive), Status{codes.FailedPrecondition, "inactive", "echo: inactive context"},
			[]error{kernel.ErrInactive}, []error{kernel.ErrInactiveEffect}, false},
		{"cancelled", context.Canceled, Status{codes.Canceled, "", "context canceled"}, []error{context.Canceled}, []error{context.DeadlineExceeded}, false},
		{"deadline", fmt.Errorf("stamp: %w", context.DeadlineExceeded), Status{codes.DeadlineExceeded, "", "stamp: context deadline exceeded"},
			[]error{context.DeadlineExceeded}, []error{context.Canceled}, false},
		{"gate-check-9", nil, Status{codes.PermissionDenied, "gate-check-9", "the manifest lists no such registry"}, nil, []error{kernel.ErrInactive}, false},
		{"gate-check-3", nil, Status{codes.FailedPrecondition, "gate-check-3", "echoers@0.3 is not served"}, nil, []error{kernel.ErrInactive, kernel.ErrInactiveEffect}, false},
		{"bound", nil, Status{codes.ResourceExhausted, "bound", "the 257th registration"}, nil, nil, false},
		{"unknown", nil, Status{codes.Unimplemented, "unknown", "a frame of kind 99"}, nil, nil, false},
		{"protocol", nil, Status{codes.InvalidArgument, "protocol", "a Hello of the kind KERNEL"}, nil, nil, false},
		{"revoked", nil, Status{codes.Unauthenticated, "revoked", "the pin is absent"}, nil, nil, false},
		{"unavailable", nil, Status{codes.Unavailable, "", "the session is lost"}, nil, nil, false},
		{"a contribution's error", errors.New("echo: %s %d %!"), Status{codes.Unknown, "", "echo: %s %d %!"}, nil, nil, true},
		// Error and its Status are exported, so the code of a plugin or a hook of the proxy
		// can return an *Error whose code is OK, which no status that was read is. It is an
		// error, so it crosses with a code that is not OK, as any other error does.
		{"an *Error whose code is OK", fmt.Errorf("apply: %w", &Error{Status: Status{Message: "the plugin refused the config"}}),
			Status{codes.Unknown, "", "apply: OK: the plugin refused the config"}, nil, nil, true},
		{"a panic", nil, Status{codes.Internal, "", "panic: %v of a nil map"}, nil, nil, true},
		{"a reason the reader lacks", nil, Status{codes.FailedPrecondition, "a-later-reason", "text"}, nil, []error{kernel.ErrInactive, kernel.ErrInactiveEffect}, false},
		{"no reason", nil, Status{codes.FailedPrecondition, "", "text"}, nil, []error{kernel.ErrInactive, kernel.ErrInactiveEffect}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err != nil {
				if got := StatusOf(tc.err); got != tc.status {
					t.Errorf("StatusOf(%v) = %+v, want %+v", tc.err, got, tc.status)
				}
			}
			back := tc.status.Err()
			if back == nil {
				t.Fatalf("%+v reads back as no error", tc.status)
			}
			for _, e := range tc.is {
				if !errors.Is(back, e) {
					t.Errorf("%v does not match %v", back, e)
				}
			}
			for _, e := range tc.isNot {
				if errors.Is(back, e) {
					t.Errorf("%v matches %v", back, e)
				}
			}
			var re *Error
			switch {
			case tc.plain && (errors.As(back, &re) || back.Error() != tc.status.Message):
				t.Errorf("%+v reads back as %#v, want a plain error with the text", tc.status, back)
			case !tc.plain && tc.is == nil && (!errors.As(back, &re) || re.Status != tc.status):
				t.Errorf("%+v reads back as %#v, want an *Error that keeps the status", tc.status, back)
			}
			if !tc.plain && !strings.Contains(back.Error(), tc.status.Message) {
				t.Errorf("%+v reads back with the text %q", tc.status, back.Error())
			}
			// What a side reads it sends on unchanged, the code and the reason with it,
			// but for a plain error, which is the reader's own.
			if again := StatusOf(back); !tc.plain && (again.Code != tc.status.Code || again.Reason != tc.status.Reason) {
				t.Errorf("%+v read back and sent again is %+v", tc.status, again)
			}
		})
	}
	// OK is no error either way.
	if err := (Status{Code: codes.OK}).Err(); err != nil || StatusOf(nil) != (Status{Code: codes.OK}) {
		t.Errorf("OK reads back as %v, and no error is sent as %+v", err, StatusOf(nil))
	}
}

// An error that wraps an *Error, a status that a side read, crosses with the code and the
// reason of that *Error and with the message err.Error(), the text of the whole error, as
// decision 10 has the text of an error cross; an *Error that is the error itself keeps its
// own message (the owner answers of 2026-12-04 on group 1, answer 8, under ADR-041
// decision 35).
func TestStatusOfAWrappedError(t *testing.T) {
	expectfail.Run(t, "an error that wraps an *Error crosses with the message of the *Error alone", func(t testing.TB) {
		read := Status{codes.PermissionDenied, ReasonGateCheck9, "the manifest lists no such registry"}.Err()
		wrapped := fmt.Errorf("register echoers: %w", read)
		want := Status{codes.PermissionDenied, ReasonGateCheck9, "register echoers: PermissionDenied (gate-check-9): the manifest lists no such registry"}
		if got := StatusOf(wrapped); got != want {
			t.Errorf("StatusOf(%v) = %+v, want %+v", wrapped, got, want)
		}
		if got := StatusOf(read); got != read.(*Error).Status {
			t.Errorf("StatusOf(%v) = %+v, want the status that it keeps", read, got)
		}
	})
}

// The names of the call metadata and of the reasons (ADR-041 decisions 9 and 10), the
// form of the activation id (decision 12) and the bounds of decision 19, as written.
func TestNamesAndBounds(t *testing.T) {
	for name, ok := range map[string]func() bool{
		"metadata": func() bool {
			return MetadataActivation == "aiops-activation" && MetadataEffect == "aiops-effect" && MetadataReason == "aiops-reason"
		},
		"reasons": func() bool {
			return slices.Equal([]string{ReasonInactiveEffect, ReasonInactive, ReasonGateCheck9, ReasonGateCheck3, ReasonBound, ReasonUnknown, ReasonProtocol, ReasonRevoked},
				[]string{"inactive-effect", "inactive", "gate-check-9", "gate-check-3", "bound", "unknown", "protocol", "revoked"})
		},
		"activation id": func() bool {
			id := ID{Replica: [16]byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0xff}, Epoch: 42}
			return id.String() == "000102030405060708090a0b0c0d0eff/42" && (ID{}).String() == "00000000000000000000000000000000/0"
		},
		"bounds": func() bool {
			return slices.Equal([]int{HelloBytes, HelloMajors, HelloDiagnostics, DiagnosticKey, DiagnosticValue, MessageBytes, VersionBytes, IdentifyNames,
				NameBytes, Registrations, CallbacksInFlight}, []int{4096, 16, 8, 64, 256, 4 << 20, 64, 64, 128, 256, 64})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if !ok() {
				t.Errorf("the %s differ from what ADR-041 writes", name)
			}
		})
	}
}
