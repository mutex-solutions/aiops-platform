package handshake

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// frozenCall records call.proto with its comments left out: the call that carries Hello
// (ADR-041 decision 1). It is frozen-additive from the commit that adds it (ADR-041
// decision 41): the package, the one import of the frozen file, the service name, the
// call Hello and its two message types never change, no option is added, and the file
// may differ from it only by calls added to Handshake, each with a new name.
const frozenCall = `
syntax = "proto3";
package aiops.remote.handshake;
import "sdk/remote/handshake/handshake.proto";
service Handshake {
  rpc Hello(.aiops.remote.handshake.Hello) returns (.aiops.remote.handshake.Hello);
}
`

// rpc matches a call statement with no options.
var rpc = regexp.MustCompile(`^rpc (` + ident + `) \( (?:stream )?` + typ + ` \) returns \( (?:stream )?` + typ + ` \) ;$`)

// checkCall returns an error for every way src differs from frozenCall other than a
// call added to Handshake.
func checkCall(src string) error {
	want := statements(frozenCall)
	names := map[string]bool{"Hello": true}
	var errs []error
	var kept []string
	service := false
	for _, s := range statements(src) {
		switch {
		case s == "service Handshake {":
			service = true
		case s == "}":
			service = false
		case service && !slices.Contains(want, s):
			m := rpc.FindStringSubmatch(s)
			switch {
			case m == nil:
				errs = append(errs, fmt.Errorf("Handshake: %q is not a call declaration", s))
			case names[m[1]]:
				errs = append(errs, fmt.Errorf("Handshake: %q reuses the name %s", s, m[1]))
			}
			if m != nil {
				names[m[1]] = true
			}
			continue
		}
		kept = append(kept, s)
	}
	if !slices.Equal(kept, want) {
		errs = append(errs, fmt.Errorf("without its added calls the file reads\n\t%s\nand the frozen call reads\n\t%s",
			strings.Join(kept, "\n\t"), strings.Join(want, "\n\t")))
	}
	return errors.Join(errs...)
}

func TestFrozenCall(t *testing.T) {
	expectfail.Run(t, "call.proto is not written: the handshake call lands with the import clause over proto files (ADR-054 decision 44)", func(t testing.TB) {
		src, err := os.ReadFile("call.proto")
		if err != nil {
			t.Fatal(err)
		}
		if err := checkCall(string(src)); err != nil {
			t.Fatalf("call.proto changed other than by an added call:\n%v", err)
		}
	})
}

func TestCheckCall(t *testing.T) {
	const call = "  rpc Hello(.aiops.remote.handshake.Hello) returns (.aiops.remote.handshake.Hello);\n"
	for _, tc := range []struct {
		name, old, new string
		ok             bool
	}{
		{"unchanged", "", "", true},
		{"comments and layout", "service Handshake {\n", "// The call that carries Hello.\nservice Handshake\n{ /* one call */\n", true},
		{"added call", call, call + "  rpc Other(Hello) returns (Hello);\n", true},
		{"added streaming call", call, call + "  rpc Watch(Hello) returns (stream Hello);\n", true},
		{"added call first", call, "  rpc Other(Hello) returns (Hello);\n" + call, true},
		{"removed call", call, "", false},
		{"renamed call", "rpc Hello(", "rpc Greet(", false},
		{"changed request", "Hello(.aiops", "Hello(stream .aiops", false},
		{"changed answer", "returns (.aiops", "returns (stream .aiops", false},
		{"changed type", "returns (.aiops.remote.handshake.Hello)", "returns (.aiops.remote.v0.Hello)", false},
		{"renamed service", "service Handshake", "service Handshakes", false},
		{"changed package", "aiops.remote.handshake;", "aiops.remote.v0;", false},
		{"added option", "package aiops.remote.handshake;\n", "package aiops.remote.handshake;\noption go_package = \"x\";\n", false},
		{"added import", "import \"sdk/remote/handshake/handshake.proto\";\n", "import \"sdk/remote/handshake/handshake.proto\";\nimport \"other.proto\";\n", false},
		{"removed import", "import \"sdk/remote/handshake/handshake.proto\";\n", "", false},
		{"added call reuses the name", call, call + "  rpc Hello(Hello) returns (stream Hello);\n", false},
		{"added calls share a name", call, call + "  rpc A(Hello) returns (Hello);\n  rpc A(Hello) returns (Hello);\n", false},
		{"added call with options", call, call + "  rpc Other(Hello) returns (Hello) {}\n", false},
		{"added message", "service Handshake {", "message Other {\n}\nservice Handshake {", false},
		{"added service", "service Handshake {", "service Other {\n}\nservice Handshake {", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := frozenCall
			if tc.old != "" {
				if !strings.Contains(src, tc.old) {
					t.Fatalf("frozenCall holds no %q", tc.old)
				}
				src = strings.Replace(src, tc.old, tc.new, 1)
			}
			if err := checkCall(src); (err == nil) != tc.ok {
				t.Fatalf("ok=%v, err=%v", tc.ok, err)
			}
		})
	}
}
