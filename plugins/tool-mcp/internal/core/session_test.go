// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

// The library hands out errors that it shares with every session of the process, so a credential is taken out of
// what the row says and not out of the error itself.
func TestTheErrorOfTheLibraryStaysAsItIs(t *testing.T) {
	l := &session{}
	l.carries("Bearer 4711-made-up")
	shared := &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "no luck with 4711-made-up"}
	err := l.quiet(fmt.Errorf("call: %w", shared))
	var said *jsonrpc.Error
	if !errors.As(err, &said) || said.Code != shared.Code || strings.Contains(said.Message, "4711") || strings.Contains(err.Error(), "4711") || !errors.Is(err, shared) {
		t.Errorf("the row says %q and %+v", err, said)
	}
	if shared.Message != "no luck with 4711-made-up" {
		t.Errorf("the error of the library now says %q", shared.Message)
	}
}
