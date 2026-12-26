// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
)

// exported is a page of the chain of acme with two events and a seal, as GET /v1/audit writes one.
func exported(t *testing.T) string {
	t.Helper()
	var at [32]byte
	var events []map[string]any
	seal := map[string]any{}
	for i, r := range []audit.Record{{Actor: "i#ann", Action: "secret.changed", Object: "token"}, {Actor: "i#bob", Action: "secret.deleted", Object: "token"}, {}} {
		if i == 2 {
			seal = map[string]any{"seq": 2, "hash": hex.EncodeToString(at[:])}
			r = audit.Checkpoint{Seq: 2, Hash: at}.Record()
		}
		e := audit.Event{Seq: int64(i + 1), At: time.Date(2026, 1, 2, 3, 4, i, 0, time.UTC), Plugin: "aiops/secrets", Row: "secrets", Record: r, Digest: audit.Digest(r.Detail)}
		at = audit.Link(at, "acme", e)
		events = append(events, map[string]any{"seq": e.Seq, "at": e.At, "plugin": e.Plugin, "row": e.Row, "actor": e.Actor, "action": e.Action, "object": e.Object,
			"detail": e.Detail, "digest": hex.EncodeToString(e.Digest[:])})
	}
	b, err := json.Marshal(map[string]any{"tenant": "acme", "after": 0, "prev": strings.Repeat("0", 64), "events": events, "checkpoints": []any{seal}, "head": seal})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// aiopsctl audit verify computes a chain again from its export, with no site and no home, and finds
// a word that was changed in it (ADR-066 decision 17; 03-c3-kernel.md section 8.5).
func TestAuditVerifyComputesAnExportAgain(t *testing.T) {
	page := exported(t)
	for text, want := range map[string]result{
		page:                                     {0, "acme: 3 events, sealed up to 2\n", ""},
		strings.Replace(page, "bob", "ann", 1):   {1, "", "the seal of the event 2 holds another hash"},
		strings.Replace(page, "acme", "ucme", 1): {1, "", "the seal of the event 2 holds another hash"},
	} {
		file := filepath.Join(t.TempDir(), "chain.jsonl")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := do(t, os.DirFS("/"), nil, "audit", "verify", file); r.code != want.code || r.out != want.out || !strings.Contains(r.errOut, want.errOut) {
			t.Errorf("audit verify = %+v; want %+v", r, want)
		}
	}
}
