// SPDX-License-Identifier: Apache-2.0

package plugin_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// derivationInner is the nested class of the dataclass case: one string field, named as
// the config class of the SDK names it.
type derivationInner struct{ Note string }

// derivationDataclass is the config class of the dataclass case.
type derivationDataclass struct{ Value derivationInner }

// derivation is the class of each case of testdata/derivation.json, by the name the file
// gives it: one field named Value, whose schema stands under properties (ADR-048
// decision 35). The file holds the type map of that decision, and the tests of aiops-sdk read it
// with the same class per case, so the Go derivation and the SDK one cannot drift on a
// type that both have (G4-D33).
var derivation = map[string]func() (plugin.ConfigInfo, error){
	"bool":      plugin.Describe[struct{ Value bool }],
	"dataclass": plugin.Describe[derivationDataclass],
	"float":     plugin.Describe[struct{ Value float64 }],
	"int":       plugin.Describe[struct{ Value int }],
	"list":      plugin.Describe[struct{ Value []string }],
	"map":       plugin.Describe[struct{ Value map[string]string }],
	"str":       plugin.Describe[struct{ Value string }],
	"tenant": plugin.Describe[struct {
		Value plugin.Volatile[string] `aiops:"tenant"`
	}],
	"volatile": plugin.Describe[struct{ Value plugin.Volatile[string] }],
}

// derivationCase is one case of the file: the name of the type, what it is in each
// language, and the schema expected of the class that holds one field of it.
type derivationCase struct {
	Name   string          `json:"name"`
	About  string          `json:"about"`
	Schema json.RawMessage `json:"schema"`
}

// The derivation of every type of the shared map gives the schema that the file holds,
// compiled by the validator, and the file names a case for each type the test knows, so
// a type joins the map only with its case (ADR-048 decision 35; G4-D33).
func TestTheDerivationOfTheSharedCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/derivation.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Version int              `json:"version"`
		Cases   []derivationCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("testdata/derivation.json: %v", err)
	}
	if file.Version != 1 {
		t.Fatalf("testdata/derivation.json holds version %d, and this test reads 1", file.Version)
	}
	read := map[string]bool{}
	for _, c := range file.Cases {
		if read[c.Name] {
			t.Errorf("testdata/derivation.json holds the case %q twice", c.Name)
			continue
		}
		read[c.Name] = true
		derive, ok := derivation[c.Name]
		if !ok {
			t.Errorf("testdata/derivation.json holds the case %q, which names no class of this test", c.Name)
			continue
		}
		info, err := derive()
		if err != nil {
			t.Errorf("%s: the derivation refuses the class: %v", c.Name, err)
			continue
		}
		var want, got any
		if err := json.Unmarshal(c.Schema, &want); err != nil {
			t.Errorf("%s: the expected schema does not read: %v", c.Name, err)
			continue
		}
		if err := json.Unmarshal(info.Schema, &got); err != nil {
			t.Errorf("%s: the schema of the derivation does not read: %v", c.Name, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the schema the Go derivation gives is not the one the file expects:\n got %s\nwant %s", c.Name, info.Schema, c.Schema)
			continue
		}
		if _, err := plugin.NewValidator(info.Schema); err != nil {
			t.Errorf("%s: the validator refuses the schema of the derivation: %v", c.Name, err)
		}
	}
	for name := range derivation {
		if !read[name] {
			t.Errorf("testdata/derivation.json holds no case for %q, which this test derives", name)
		}
	}
}
