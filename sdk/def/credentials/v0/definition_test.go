// SPDX-License-Identifier: Apache-2.0

package credentials_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{credentials.Key, credentials.MechanismKey}})
}

type client struct{ token string }

func (client) RoundTrip(*http.Request) (*http.Response, error) { return nil, nil }

// Nothing that prints, logs or encodes a lease, or a value that holds one, writes its credential.
func TestALeasePrintsNothing(t *testing.T) {
	end := time.Now().Add(time.Minute)
	for name, l := range map[string]credentials.Lease{"bare": credentials.Bare([]byte("SECRET"), end), "client": credentials.Through(client{"SECRET"}, end)} {
		type open struct{ L credentials.Lease }
		type closed struct{ l credentials.Lease }
		var b bytes.Buffer
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%t"} {
			for _, v := range []any{l, &l, open{l}, closed{l}, []credentials.Lease{l}} {
				fmt.Fprintf(&b, verb+"\n", v)
			}
		}
		slog.New(slog.NewTextHandler(&b, nil)).Info("x", "lease", l, "in", open{l}, "closed", closed{l})
		slog.New(slog.NewJSONHandler(&b, nil)).Info("x", "lease", l, "in", open{l})
		j, err := json.Marshal([]any{l, open{l}})
		b.Write(j)
		for _, s := range []string{"SECRET", fmt.Sprintf("%x", "SECRET"), fmt.Sprint([]byte("SECRET"))} {
			if err != nil || strings.Contains(b.String(), s) {
				t.Errorf("a %s lease prints %q: %v\n%s", name, s, err, b.String())
			}
		}
		if want := `["lease",{"L":"lease"}]`; string(j) != want {
			t.Errorf("a %s lease encodes as %s, want %s", name, j, want)
		}
	}
}

func TestLease(t *testing.T) {
	now := time.Now()
	end := now.Add(time.Minute)
	given := []byte("SECRET")
	bare, through := credentials.Bare(given, end), credentials.Through(client{"x"}, end)
	given[0] = 'x'
	if len(bare.Value()) != len(given) {
		t.Fatalf("a bare lease gives %d bytes of %d", len(bare.Value()), len(given))
	}
	bare.Value()[1] = 'x'
	if string(bare.Value()) != "SECRET" || bare.Client() != nil || through.Client() != (client{"x"}) || through.Value() != nil {
		t.Errorf("a bare lease has %q and %v, one with a client %v and %q", bare.Value(), bare.Client(), through.Client(), through.Value())
	}
	if !bare.Valid(now) || !through.Valid(now) || bare.Valid(end) || (credentials.Lease{Expires: end}).Valid(now) || credentials.Bare(nil, end).Valid(now) || credentials.Through(nil, end).Valid(now) {
		t.Error("Valid holds for a lease that ended or that has nothing, or not for a good one")
	}
	if got := bare.Until(now).Expires; !got.Equal(now) || !bare.Until(end.Add(time.Hour)).Expires.Equal(end) || string(bare.Until(now).Value()) != "SECRET" {
		t.Errorf("Until ends a lease at %v", got)
	}
	if zero := (credentials.Lease{}); zero.Client() != nil || zero.Value() != nil {
		t.Error("the zero lease has something")
	}
}
