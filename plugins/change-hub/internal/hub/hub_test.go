// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
)

// The table is the one of 03-c3-kernel.md section 8.4, written here once more: step is the one place
// that sets a state, and it takes these moves and no other one of all pairs.
func TestEveryMoveOutsideTheTableIsRefused(t *testing.T) {
	table := map[changes.State]string{
		changes.Planned: "pending_approval", changes.PendingApproval: "approved denied expired", changes.Approved: "applying pending_approval",
		changes.Applying: "applied pending_approval failed uncertain", changes.Applied: "verifying", changes.Verifying: "completed failed uncertain",
		changes.Failed: "rolling_back", changes.RollingBack: "rolled_back failed",
	}
	states := changes.States()
	if len(states) != 13 {
		t.Fatalf("there are %d states, and the table is of 13", len(states))
	}
	now := time.Now()
	for _, from := range states {
		for _, to := range states {
			c := held{token: "open", Change: changes.Change{State: from, Reason: "before"}}
			err := c.step(to, "after", now)
			if in := strings.Contains(" "+table[from]+" ", " "+string(to)+" "); in != (err == nil) {
				t.Errorf("from %s to %s: %v, and the table has it: %v", from, to, err, in)
			}
			if err != nil && (!errors.Is(err, changes.ErrState) || c.State != from || c.Reason != "before" || c.token != "open") {
				t.Errorf("a refused move from %s to %s = %v leaves %+v", from, to, err, c)
			}
			if err == nil && (c.State != to || c.Reason != "after" || !c.Updated.Equal(now) || (c.token != "") != (to == changes.Applying)) {
				t.Errorf("the move from %s to %s leaves %+v", from, to, c)
			}
		}
	}
}

func signed(t *testing.T, k *ring, nonce string) changes.ChangeToken {
	t.Helper()
	token, err := k.sign(claims{Tenant: "acme", ID: "c-1", Digest: []byte{1, 2}, Ends: time.Now().Add(time.Minute), Nonce: nonce})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// A token says what was signed and has one spelling: of what differs in any byte, nothing is read.
func TestATokenIsReadAsItWasSigned(t *testing.T) {
	var k ring
	if err := k.rotate(time.Now(), time.Hour); err != nil {
		t.Fatal(err)
	}
	token := signed(t, &k, "n")
	if c, ok := k.read(token); !ok || c.Tenant != "acme" || c.ID != "c-1" || string(c.Digest) != "\x01\x02" || c.Nonce != "n" {
		t.Fatalf("read = %+v, %v", c, ok)
	}
	head, tail, _ := strings.Cut(string(token), ".")
	body, _ := json.Marshal(claims{Tenant: "acme", ID: "c-1", Digest: []byte{9, 9}, Ends: time.Now().Add(time.Hour), Nonce: "n"})
	forged := map[string]string{"another digest and end": text(body) + "." + tail, "no signature": head + ".", "no point": head, "nothing": "", "a line break": string(token) + "\n",
		"a line break inside": head + "\r\n." + tail, "one more part": string(token) + "." + tail, "itself twice": string(token) + string(token)}
	for i := range len(token) {
		forged["another byte"+string(rune('0'+i%10))+string(token[:i])] = string(token[:i]) + string(token[i]^1) + string(token[i+1:])
	}
	for what, x := range forged {
		if c, ok := k.read(changes.ChangeToken(x)); ok {
			t.Errorf("a token with %s is read as %+v", what, c)
		}
	}
	var other ring
	if err := other.rotate(time.Now(), time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, ok := other.read(token); ok {
		t.Error("a ring reads the token of another process")
	}
}

// The key before the last rotation still reads its tokens, and the one before that does not.
func TestRotationKeepsOneKeyBefore(t *testing.T) {
	var k ring
	at := time.Now()
	rotate := func(after time.Duration) {
		t.Helper()
		at = at.Add(after)
		if err := k.rotate(at, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	reads := func(token changes.ChangeToken) bool { _, ok := k.read(token); return ok }
	rotate(0)
	first := signed(t, &k, "first")
	rotate(time.Hour - time.Second)
	if k.last != nil {
		t.Error("a key is rotated before its time")
	}
	rotate(time.Second)
	second := signed(t, &k, "second")
	if !reads(first) || !reads(second) {
		t.Error("after a rotation the ring does not read the token of before, or its own")
	}
	rotate(time.Hour)
	if reads(first) || !reads(second) {
		t.Error("after two rotations the ring reads the first token, or not the second")
	}
}
