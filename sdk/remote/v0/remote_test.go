package remotev0

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// field renders a field as its name, its number and its type, with its label, and the
// oneof that holds it.
func field(fd protoreflect.FieldDescriptor) string {
	t := fd.Kind().String()
	if fd.Message() != nil {
		t = string(fd.Message().Name())
	}
	switch {
	case fd.IsList():
		t = "repeated " + t
	case fd.HasOptionalKeyword():
		t = "optional " + t
	}
	s := fmt.Sprintf("%s %d %s", fd.Name(), fd.Number(), t)
	if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
		s += " in " + string(o.Name())
	}
	return s
}

// The messages of aiops.remote.v0 are those of ADR-041 decision 8, as decisions 59 and 63
// revise UpdateConfig, in the file sdk/remote/v0/remote.proto of the Go package remotev0
// (ADR-041 decision 35, addition of 2026-11-30): each message with its fields, numbers,
// types and labels; the frames with the kinds of their oneof at 10 to 16 and 10 to 18;
// the two kinds of a Register as the nested messages Contribution and Listener; and the
// service Remote with the one bidirectional stream Session. The file imports nothing, and
// no field names a row or a tenant (ADR-041 decision 6).
func TestMessages(t *testing.T) {
	expectfail.Run(t, "the messages of aiops.remote.v0 are not declared (ADR-041 decision 8)", func(t testing.TB) {
		f, err := protoregistry.GlobalFiles.FindFileByPath("sdk/remote/v0/remote.proto")
		if err != nil {
			t.Fatal(err)
		}
		if f.Package() != "aiops.remote.v0" || f.Imports().Len() != 0 || f.Enums().Len() != 0 {
			t.Errorf("remote.proto: package %s, %d imports, %d enums", f.Package(), f.Imports().Len(), f.Enums().Len())
		}
		activation := "activation 1 ActivationId"
		want := map[string][]string{
			"Status":       {"code 1 uint32", "reason 2 string", "message 3 string"},
			"ActivationId": {"replica 1 bytes", "epoch 2 uint64"},
			"KernelFrame": {"id 1 uint64", "re 2 uint64", "open 10 Open in message", "activate 11 Activate in message",
				"update_config 12 UpdateConfig in message", "deactivate 13 Deactivate in message", "ping 14 Ping in message",
				"result 15 Result in message", "bye 16 Bye in message"},
			"PluginFrame": {"id 1 uint64", "re 2 uint64", "identify 10 Identify in message", "register 11 Register in message",
				"unregister 12 Unregister in message", "activated 13 Activated in message", "config_updated 14 ConfigUpdated in message",
				"callback 15 Callback in message", "deactivated 16 Deactivated in message", "pong 17 Pong in message", "result 18 Result in message"},
			"Open":                  {activation, "features 2 repeated string", "record 3 optional bytes"},
			"Identify":              {"plugin 1 string", "version 2 string", "manifest_digest 3 string", "definitions 4 repeated string", "features 5 repeated string"},
			"Activate":              {activation, "generation 2 string", "config 3 bytes"},
			"Register":              {activation, "effect_id 2 uint64", "definition 3 string", "contribution 4 Contribution in kind", "listener 5 Listener in kind"},
			"Register.Contribution": {"name 1 string", "spec 2 bytes"},
			"Register.Listener":     {"hook 1 string", "stage 2 string"},
			"Unregister":            {activation, "effect_id 2 uint64"},
			"Activated":             {activation, "status 2 Status"},
			"UpdateConfig":          {activation, "config 2 bytes"},
			"ConfigUpdated":         {activation, "status 2 Status"},
			"Callback": {activation, "definition 2 string", "method 3 string", "payload 4 bytes", "timeout_ms 5 uint64",
				"handle 6 optional bytes"},
			"Deactivate":  {activation},
			"Deactivated": {activation},
			"Ping":        nil,
			"Pong":        nil,
			"Result":      {"status 1 Status", "payload 2 bytes"},
			"Bye":         {"status 1 Status"},
		}
		got := map[string][]string{}
		var walk func(prefix string, ms protoreflect.MessageDescriptors)
		walk = func(prefix string, ms protoreflect.MessageDescriptors) {
			for i := range ms.Len() {
				m := ms.Get(i)
				name := prefix + string(m.Name())
				got[name] = []string{}
				for j := range m.Fields().Len() {
					fd := m.Fields().Get(j)
					got[name] = append(got[name], field(fd))
					for _, w := range strings.Split(string(fd.Name()), "_") {
						if w == "row" || w == "tenant" {
							t.Errorf("%s.%s names a row or a tenant", name, fd.Name())
						}
					}
				}
				walk(name+".", m.Messages())
			}
		}
		walk("", f.Messages())
		for _, name := range sortedKeys(want, got) {
			if !slices.Equal(got[name], want[name]) {
				t.Errorf("%s: %q, want %q", name, got[name], want[name])
			}
			if _, ok := got[name]; !ok {
				t.Errorf("no message %s", name)
			}
			if _, ok := want[name]; !ok {
				t.Errorf("a message %s that decision 8 does not hold", name)
			}
		}
		if f.Services().Len() != 1 {
			t.Fatalf("remote.proto declares %d services", f.Services().Len())
		}
		svc := f.Services().Get(0)
		if svc.FullName() != "aiops.remote.v0.Remote" || svc.Methods().Len() != 1 {
			t.Fatalf("the service %s with %d calls", svc.FullName(), svc.Methods().Len())
		}
		m := svc.Methods().Get(0)
		if m.Name() != "Session" || m.Input().Name() != "KernelFrame" || m.Output().Name() != "PluginFrame" || !m.IsStreamingClient() || !m.IsStreamingServer() {
			t.Errorf("Remote.%s from %s to %s, client stream %v, server stream %v", m.Name(), m.Input().Name(), m.Output().Name(), m.IsStreamingClient(), m.IsStreamingServer())
		}
	})
}

// sortedKeys returns the keys of both maps, sorted.
func sortedKeys(a, b map[string][]string) []string {
	var keys []string
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}
