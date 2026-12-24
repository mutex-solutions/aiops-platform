// SPDX-License-Identifier: Apache-2.0

package envelope

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestASealedValueOpensInItsRowAlone(t *testing.T) {
	id, key := NewKey()
	otherID, otherKey := NewKey()
	if len(key) != 32 || len(id) != 32 || id == otherID || bytes.Equal(key, otherKey) {
		t.Fatalf("a data key of %d bytes with an id of %d", len(key), len(id))
	}
	if b, err := hex.DecodeString(id); err != nil || bytes.Contains(key, b) {
		t.Fatal("the id shows a part of the key, or is no hex")
	}
	row := Row{"acme", "aiops/one", "k", id}
	value := []byte("a value of some length")
	sealed, err := Seal(key, row, value)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Seal(key, row, value); err != nil || bytes.Equal(again, sealed) {
		t.Errorf("two seals of one value are equal, or %v", err)
	}
	if bytes.Contains(sealed, value[:8]) {
		t.Error("the sealed bytes show the value")
	}
	if got, err := Open(key, row, sealed); err != nil || !bytes.Equal(got, value) {
		t.Errorf("Open = %d bytes, %v", len(got), err)
	}
	refused := func(what string, key []byte, r Row, sealed []byte) {
		t.Helper()
		if got, err := Open(key, r, sealed); err == nil || got != nil {
			t.Errorf("Open of %s = %d bytes, %v; want a refusal", what, len(got), err)
		}
	}
	for what, r := range map[string]Row{
		"another tenant":        {"acmf", row.Scope, row.Name, id},
		"another scope":         {row.Tenant, "aiops/two", row.Name, id},
		"another name":          {row.Tenant, row.Scope, "l", id},
		"another key id":        {row.Tenant, row.Scope, row.Name, otherID},
		"parts that moved":      {row.Tenant, row.Scope + "k", "", id},
		"parts that moved left": {row.Tenant + "a", "iops/one", row.Name, id},
	} {
		refused(what, key, r, sealed)
	}
	refused("another key", otherKey, row, sealed)
	refused("a key of another size", key[:7], row, sealed)
	for i := range sealed {
		bad := bytes.Clone(sealed)
		bad[i] ^= 1
		refused("a changed byte", key, row, bad)
		refused("a cut", key, row, sealed[:i])
	}
	refused("nothing", key, row, nil)
	empty, err := Seal(key, row, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Open(key, row, empty); err != nil || got == nil || len(got) != 0 {
		t.Errorf("Open of an empty value = %v, %v; want no byte and no nil", got, err)
	}
}
