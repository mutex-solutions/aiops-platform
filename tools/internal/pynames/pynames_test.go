// SPDX-License-Identifier: Apache-2.0

package pynames_test

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/tools/internal/pynames"
)

// The name of a method of a base class (ADR-048 decision 31; 07-c4-plugin-sdk.md:1223
// and :1226; G4-D10): the proto name of the call in lower case, with an underscore
// before each capital that is not the first character and that either follows a
// lower-case letter or a digit or stands before a lower-case letter. So a name that
// already holds an underscore keeps it, and a capital after one is marked again:
// Run_Once gives run__once, where Run_once, whose letter after the underscore is
// lower case, gives run_once.
func TestMethod(t *testing.T) {
	for _, tc := range []struct{ proto, want string }{
		{"Describe", "describe"},
		{"RunOnce", "run_once"},
		{"HTTPGet", "http_get"},
		{"Run_Once", "run__once"},
		{"Run_once", "run_once"},
		{"Echo", "echo"},
		{"ABC", "abc"},
		{"A1B", "a1_b"},
		{"HTTPServer", "http_server"},
		{"GetX", "get_x"},
	} {
		if got := pynames.Method(tc.proto); got != tc.want {
			t.Errorf("Method(%q) = %q, want %q", tc.proto, got, tc.want)
		}
	}
}

// The object of a key or of a hook is that mapping in upper case, with each run of
// characters other than letters and digits as one underscore; the call context gives a
// callback key the object's name in lower case; and the module of a definition and major
// is <name>_v<N> (ADR-048 decision 31; G4-D10, G4-D12).
func TestObjectAndModule(t *testing.T) {
	for _, tc := range []struct{ name, object, attribute string }{
		{"echoers", "ECHOERS", "echoers"},
		{"stampers", "STAMPERS", "stampers"},
		{"probe", "PROBE", "probe"},
		{"probe/seen", "PROBE_SEEN", "probe_seen"},
		{"toy.spine", "TOY_SPINE", "toy_spine"},
		{"configRefsDryRun", "CONFIG_REFS_DRY_RUN", "config_refs_dry_run"},
		{"appExit", "APP_EXIT", "app_exit"},
	} {
		if got := pynames.Object(tc.name); got != tc.object {
			t.Errorf("Object(%q) = %q, want %q", tc.name, got, tc.object)
		}
		if got := pynames.Attribute(tc.name); got != tc.attribute {
			t.Errorf("Attribute(%q) = %q, want %q", tc.name, got, tc.attribute)
		}
	}
	for _, tc := range []struct {
		name  string
		major int
		want  string
	}{
		{"echoers", 0, "echoers_v0"},
		{"probe", 0, "probe_v0"},
		{"echoers", 3, "echoers_v3"},
	} {
		if got := pynames.ModuleName(tc.name, tc.major); got != tc.want {
			t.Errorf("ModuleName(%q, %d) = %q, want %q", tc.name, tc.major, got, tc.want)
		}
	}
}

// Each run of characters other than letters and digits is one underscore of the object's
// name, a run of underscores among them, at either end of the name too (ADR-048 decision
// 31, the table of the names; §4 (bo) 1): run__once gives RUN_ONCE, not RUN__ONCE, and so
// do its equivalents run._once and run/Once, one separator each, and the trailing run of
// run__ gives RUN_; the call context gives a callback key the object's name in lower case
// (G4-D12). A key whose object begins with a separator keeps it, so its attribute stays
// private and the refusal of a private attribute stands (G4-D12).
func TestObjectCollapsesEachRunOfSeparators(t *testing.T) {
	for _, tc := range []struct{ key, object, attribute string }{
		{"run__once", "RUN_ONCE", "run_once"},
		{"run._once", "RUN_ONCE", "run_once"},
		{"run/Once", "RUN_ONCE", "run_once"},
		{"run__", "RUN_", "run_"},
		{"_deadline", "_DEADLINE", "_deadline"},
		{"__class__", "_CLASS_", "_class_"},
	} {
		if got := pynames.Object(tc.key); got != tc.object {
			t.Errorf("Object(%q) = %q, want %q", tc.key, got, tc.object)
		}
		if got := pynames.Attribute(tc.key); got != tc.attribute {
			t.Errorf("Attribute(%q) = %q, want %q", tc.key, got, tc.attribute)
		}
	}
}

// The rule refuses a name that is a keyword of Python, two names of one module that are
// equal, a proto name that the module's own fixed names DEFINITION, METHODS and handler
// already hold, a method named registration_name or config_updated, a request field
// named self or ctx, and a callback key whose context attribute the call context holds
// (ADR-048 decision 31; G4-D8, G4-D10 to G4-D12).
func TestRefusals(t *testing.T) {
	refused := func(want string, use func(m *pynames.Module)) {
		t.Helper()
		m := pynames.New("echoers_v0")
		use(m)
		err := m.Err()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the rule: %v; want a refusal that says %q", err, want)
		}
	}
	// A keyword of Python is no name of a method, of a class or of an object.
	refused("import", func(m *pynames.Module) { _ = m.Call("the method Import", "Import") })
	refused("class", func(m *pynames.Module) { _ = m.Add("the message class", "class") })
	// DEFINITION, METHODS and handler are the module's own names.
	for _, fixed := range []string{"DEFINITION", "METHODS", "handler"} {
		refused(fixed, func(m *pynames.Module) { _ = m.Add("the message "+fixed, fixed) })
	}
	// The base class gives registration_name and config_updated their defaults
	// (G4-D11).
	for _, reserved := range []string{"ConfigUpdated", "RegistrationName"} {
		refused(pynames.Method(reserved), func(m *pynames.Module) { _ = m.Call("the method "+reserved, reserved) })
	}
	// Two names of one module are equal: RunOnce and Run_once both give run_once.
	refused("run_once", func(m *pynames.Module) {
		_ = m.Call("the call RunOnce", "RunOnce")
		_ = m.Call("the call Run_once", "Run_once")
	})
	// A parameter named self or ctx would take the place of the receiver or of the
	// context (G4-D8).
	for _, field := range []string{"self", "ctx"} {
		refused(field, func(m *pynames.Module) { _ = m.Field("the field "+field, field) })
	}
	// A callback key's attribute may not be one that the call context holds.
	for _, key := range []string{"config", "time_remaining", "cancelled", "activation", "log"} {
		refused(key, func(m *pynames.Module) { _ = m.Attribute("the key "+key, key) })
	}
	// Every definition whose module declares keys gives each key a context attribute, so
	// the refusal above stands whatever its mark (G4-D12; the first confirmation round).
	err := pynames.Check(pynames.Definition{Module: "echoers_v0", Mark: "contrib", Service: "Echoer", Keys: []string{"config"}})
	if err == nil || !strings.Contains(err.Error(), "config is an attribute of the call context") {
		t.Errorf("a contrib definition whose key is config: %v; want the refusal of G4-D12", err)
	}
	good := pynames.Definition{Module: "echoers_v0", Mark: "contrib", Service: "Echoer", Keys: []string{"echoers"}}
	if err := pynames.Check(good); err != nil {
		t.Errorf("a contrib definition whose key is echoers: %v; want no refusal", err)
	}
	// A module whose names the rule gives is no refusal.
	ok := pynames.New("echoers_v0")
	_ = ok.Add("the message EchoRequest", "EchoRequest")
	_ = ok.Add("the base class Echoer", "Echoer")
	_ = ok.Call("the method Echo", "Echo")
	_ = ok.Field("the field msg", "msg")
	_ = ok.Add("the key ECHOERS", pynames.Object("echoers"))
	_ = ok.Attribute("the key probe", "probe")
	if err := ok.Err(); err != nil {
		t.Errorf("a module of names that the rule gives: %v", err)
	}
}

// The errors that the enum Error of a proto declares have a name on the wire and a class each,
// which are names of the module as any other (ADR-041 decision 10).
func TestErrors(t *testing.T) {
	got, err := pynames.Errors([]string{"ERROR_PAYLOAD", "ERROR_TOO_LONG"})
	if err != nil || strings.Join(got, " ") != "payload too_long" || pynames.ErrorClass(got[1]) != "TooLongError" {
		t.Errorf("Errors = %q, %v", got, err)
	}
	for _, v := range []string{"PAYLOAD", "ERROR_", "ERROR_Payload"} {
		if _, err := pynames.Errors([]string{v}); err == nil || !strings.Contains(err.Error(), v) {
			t.Errorf("the value %s: %v, want a refusal that names it", v, err)
		}
	}
	d := pynames.Definition{Module: "mail_v0", Mark: "contrib", Service: "Postman", Keys: []string{"mail"}, Errors: []string{"lost"}}
	if err := pynames.Check(d); err != nil {
		t.Error(err)
	}
	for _, m := range []string{"LostError", "DefinitionError"} {
		d.Messages = []string{m}
		if err := pynames.Check(d); err == nil || !strings.Contains(err.Error(), m) {
			t.Errorf("a message %s beside the error lost: %v, want a refusal", m, err)
		}
	}
}

// Two calls of one module may take fields of the same name: a request field is a
// parameter of one method of a base class, not a name of the module, so the methods
// echo and describe may both take msg (ADR-048 decision 31; G4-D8).
func TestTwoCallsMayNameOneField(t *testing.T) {
	err := pynames.Check(pynames.Definition{
		Module: "echoers_v0", Mark: "contrib", Service: "Echoer",
		Calls: []pynames.Call{
			{Name: "Echo", Fields: []string{"msg", "note"}},
			{Name: "Say", Fields: []string{"msg", "note"}},
		},
	})
	if err != nil {
		t.Errorf("two calls that take the fields msg and note: %v; want no refusal", err)
	}
}

// A callback key's context attribute is public: one that begins with an underscore takes
// a member that the context keeps for itself, as _deadline and _cancelled do, or a dunder
// of the object, as __class__ does, and every call of the plugin fails (ADR-041 decision
// 32; G4-D12).
func TestAKeyMayNotNameAPrivateAttribute(t *testing.T) {
	for _, key := range []string{"_deadline", "_cancelled", "__class__"} {
		err := pynames.Check(pynames.Definition{Module: "echoers_v0", Mark: "contrib", Service: "Echoer", Keys: []string{key}})
		if err == nil || !strings.Contains(err.Error(), "public attribute") {
			t.Errorf("the key %s: %v; want the refusal of a private attribute", key, err)
		}
	}
}

// A contrib definition has one base class per registry key, each named as the proto
// declaration that lists the calls of one contribution, unchanged (ADR-048 decisions 31
// and 44; ADR-041 addition of 2026-11-30, answer 1). Two registry keys of one service
// therefore give two base classes of one name, which the rule refuses as two equal names
// of one module; a callback definition declares no base class and keeps its keys.
func TestContribWithSeveralKeysRefusesTheBaseClassCollision(t *testing.T) {
	err := pynames.Check(pynames.Definition{
		Module: "echoers_v0", Mark: "contrib", Service: "Echoer",
		Keys: []string{"alpha", "beta"},
	})
	if err == nil || !strings.Contains(err.Error(), "Echoer") || !strings.Contains(err.Error(), "equal") {
		t.Errorf("a contrib definition with the keys alpha and beta: %v; want the refusal of the base class Echoer twice", err)
	}
	err = pynames.Check(pynames.Definition{
		Module: "probe_v0", Mark: "callback", Service: "Probe",
		Keys: []string{"probe", "probeAudit"},
	})
	if err != nil {
		t.Errorf("a callback definition with the keys probe and probeAudit: %v; want no refusal", err)
	}
}

// The context attribute of a callback key is one name of the call context, not a name of
// the generated module: a key named echo beside the method echo, and a key named handler
// beside the module's own handler, each keep their own slot and are no refusal. Two keys
// that map to one attribute still are (ADR-048 decision 31; G4-D8, G4-D10, G4-D12).
func TestAKeyAttributeIsNoNameOfTheModule(t *testing.T) {
	for _, key := range []string{"echo", "handler"} {
		err := pynames.Check(pynames.Definition{
			Module: "echoers_v0", Mark: "contrib", Service: "Echoer",
			Calls: []pynames.Call{{Name: "Echo", Fields: []string{"msg"}}},
			Keys:  []string{key},
		})
		if err != nil {
			t.Errorf("the key %s beside the method echo: %v; want no refusal", key, err)
		}
	}
	m := pynames.New("echoers_v0")
	_ = m.Attribute("the key toySpine", "toySpine")
	_ = m.Attribute("the key toy.spine", "toy.spine")
	if err := m.Err(); err == nil || !strings.Contains(err.Error(), "toy_spine") {
		t.Errorf("two keys that map to toy_spine: %v; want the refusal of one attribute", err)
	}
}

// The generated module imports names into its own namespace: grpc, Definition and
// Method always, Key when the definition declares keys, Hook when it declares remote
// hooks, and Contribution for a contrib definition. A message class or a base class of
// one of those names shadows the import, so the rule refuses it; a name whose import the
// module does not emit is no refusal (ADR-048 decision 31; ADR-063 decision 13).
func TestEmittedImportsAreNamesOfTheModule(t *testing.T) {
	check := func(mark, service string, keys, hooks, messages []string) error {
		return pynames.Check(pynames.Definition{
			Module: "x_v0", Mark: mark, Service: service,
			Keys: keys, Hooks: hooks, Messages: messages,
		})
	}
	for _, tc := range []struct {
		name     string
		mark     string
		service  string
		keys     []string
		hooks    []string
		messages []string
		want     string
	}{
		{"a message named Method", "contrib", "Echoer", []string{"echoers"}, nil, []string{"Method"}, "Method"},
		{"a message named Definition", "callback", "Echoer", []string{"probe"}, nil, []string{"Definition"}, "Definition"},
		{"a message named grpc", "contrib", "Echoer", []string{"echoers"}, nil, []string{"grpc"}, "grpc"},
		{"a message named Key beside a key", "callback", "Echoer", []string{"probe"}, nil, []string{"Key"}, "Key"},
		{"a message named Hook beside a remote hook", "callback", "Echoer", []string{"probe"}, []string{"probe/seen"}, []string{"Hook"}, "Hook"},
		{"a message named Contribution in a contrib definition", "contrib", "Echoer", []string{"echoers"}, nil, []string{"Contribution"}, "Contribution"},
		{"a base class named Definition", "contrib", "Definition", []string{"echoers"}, nil, nil, "Definition"},
		{"a base class named grpc", "contrib", "grpc", []string{"echoers"}, nil, nil, "grpc"},
	} {
		err := check(tc.mark, tc.service, tc.keys, tc.hooks, tc.messages)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "import") {
			t.Errorf("%s: %v; want a refusal that names the import %s", tc.name, err, tc.want)
		}
	}
	// A name whose import the module does not emit is no collision: a callback definition
	// imports no Contribution and, with no remote hook, no Hook; one with no keys imports
	// no Key; a hook definition with no keys imports no Key and no Contribution; and a
	// contrib definition with no remote hook imports no Hook.
	for _, tc := range []struct {
		name     string
		mark     string
		keys     []string
		hooks    []string
		messages []string
	}{
		{"Contribution and Hook in a callback with no hook", "callback", []string{"probe"}, nil, []string{"Contribution", "Hook"}},
		{"Key, Hook and Contribution in a callback with no keys or hook", "callback", nil, nil, []string{"Key", "Hook", "Contribution"}},
		{"Key and Contribution in a hook definition with no keys", "no", nil, []string{"probe/seen"}, []string{"Key", "Contribution"}},
		{"Hook in a contrib definition with no remote hook", "contrib", []string{"echoers"}, nil, []string{"Hook"}},
		{"Contribution in a callback with keys and a remote hook", "callback", []string{"probe"}, []string{"probe/seen"}, []string{"Contribution"}},
	} {
		if err := check(tc.mark, "Echoer", tc.keys, tc.hooks, tc.messages); err != nil {
			t.Errorf("%s: %v; want no refusal", tc.name, err)
		}
	}
}

// The base class of a contrib definition carries the attribute key that names its
// registry key, so a call whose proto name maps to the method key, Key among them,
// shadows that attribute and is refused. A callback definition and a hook definition
// emit no base class, so a call named Key stays accepted there (ADR-048 decision 31).
func TestContribMethodKeyShadowsBaseKey(t *testing.T) {
	for _, call := range []string{"Key", "key"} {
		err := pynames.Check(pynames.Definition{
			Module: "x_v0", Mark: "contrib", Service: "Echoer", Keys: []string{"echoers"},
			Calls: []pynames.Call{{Name: call}},
		})
		if err == nil || !strings.Contains(err.Error(), "key") || !strings.Contains(err.Error(), "base class") {
			t.Errorf("a contrib call %s: %v; want a refusal that names the base class key", call, err)
		}
	}
	for _, d := range []pynames.Definition{
		{Module: "x_v0", Mark: "callback", Service: "Echoer", Keys: []string{"probe"}, Calls: []pynames.Call{{Name: "Key"}}},
		{Module: "x_v0", Mark: "no", Service: "Echoer", Hooks: []string{"probe/seen"}, Calls: []pynames.Call{{Name: "Key"}}},
	} {
		if err := pynames.Check(d); err != nil {
			t.Errorf("a %s definition with a call Key: %v; want no refusal", d.Mark, err)
		}
	}
}

// The client of a callback definition is the class Client over the callback envelope, so
// the module holds both names, and a method of the client takes no name of the envelope and
// no name of the module (ADR-041, the addition of 2026-12-23 under decision 35).
func TestTheNamesOfAClient(t *testing.T) {
	def := func(messages []string, calls ...string) pynames.Definition {
		d := pynames.Definition{Module: "x_v0", Mark: "callback", Service: "X", Keys: []string{"x"}, Messages: messages}
		for _, c := range calls {
			d.Calls = append(d.Calls, pynames.Call{Name: c})
		}
		return d
	}
	for want, d := range map[string]pynames.Definition{
		"a name of the callback envelope": def(nil, "Call"),
		"_run is a name of the callback":  def(nil, "_run"),
		"the message Client too":          def([]string{"Client"}, "Get"),
		"the message CallbackEnvelope":    def([]string{"CallbackEnvelope"}, "Get"),
		"is the name of the method":       def(nil, "RunOnce", "Run_once"),
		"is a keyword":                    def(nil, "Del"),
	} {
		err := pynames.Check(d)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v; want a refusal that says %q", d, err, want)
		}
	}
	if err := pynames.Check(def([]string{"GetRequest"}, "Get", "Set", "Key", "ConfigUpdated")); err != nil {
		t.Errorf("a client whose methods are free: %v", err)
	}
	hook := pynames.Definition{Module: "x_v0", Mark: "no", Service: "X", Messages: []string{"Client"}, Calls: []pynames.Call{{Name: "Call"}}, Hooks: []string{"x/seen"}}
	if err := pynames.Check(hook); err != nil {
		t.Errorf("a definition with no client: %v", err)
	}
}
