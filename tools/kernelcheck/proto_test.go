package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// U2 over the imports of .proto files (ADR-054 decisions 39 and 44): a .proto file under
// sdk/def and the frozen handshake file import nothing; a file of the repository is
// imported where the table of 07 §1.1 lets the directory of the importing file import
// the directory of the imported one; any other import names a file that an upstream
// publishes and passes only under a prefix of imports.proto of an entry that lists the
// importing directory, matched on whole path segments. Imports resolve against the
// roots of tools/proto-roots.txt, which the adapter generator gives the compiler: a root
// outside the repository fails, and so does an import that resolves under no root and
// has no prefix of an entry. A file under testdata and a commented import are not read.
func TestProtoImports(t *testing.T) {
	marks := expectfail.Set{
		"an import in a proto under sdk/def":                  "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
		"an import in the handshake file":                     "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
		"an upstream file outside the importers of its entry": "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
		"a root outside the repository":                       "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
		"an import that resolves under no root":               "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
		"a prefix matched on part of a segment":               "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
		"a repository file that the table refuses":            "the import boundary reads no .proto file before the first one after the handshake file (ADR-054 decision 44)",
	}
	const reg = "entries:\n  - id: up\n    names: [up]\n    form: library\n    modules: [example.org/up]\n" +
		"    imports: {proto: [up/api]}\n    importers:\n      - {dir: sdk/remote, decision: a decision}\nexceptions: []\n"
	base := map[string]string{
		"tools/proto-roots.txt":                "# the roots of the compiler\n.\n",
		"sdk/remote/handshake/handshake.proto": "syntax = \"proto3\";\npackage aiops.remote.handshake;\n",
		"sdk/remote/v0/remote.proto":           "syntax = \"proto3\";\npackage aiops.remote.v0;\n",
		"sdk/def/y/v0/y.proto":                 "syntax = \"proto3\";\npackage aiops.def.y.v0;\n",
	}
	imp := func(path string) string { return "syntax = \"proto3\";\n\nimport \"" + path + "\";\n" }
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string // a part of the error, or "" for none
	}{
		{"a proto under sdk/remote imports the handshake file", map[string]string{"sdk/remote/x/x.proto": imp("sdk/remote/handshake/handshake.proto")}, ""},
		{"an upstream file inside the importers of its entry", map[string]string{"sdk/remote/x/x.proto": imp("up/api/a.proto")}, ""},
		{"a commented import and a testdata file", map[string]string{"sdk/remote/x/x.proto": "// import \"nowhere/a.proto\";\n/* import \"nowhere/b.proto\"; */\n",
			"plugins/x/testdata/x.proto": imp("nowhere/a.proto")}, ""},
		{"an import in a proto under sdk/def", map[string]string{"sdk/def/x/v0/x.proto": imp("sdk/def/y/v0/y.proto")},
			`sdk/def/x/v0/x.proto:3: imports "sdk/def/y/v0/y.proto": a .proto file under sdk/def imports nothing`},
		{"an import in the handshake file", map[string]string{"sdk/remote/handshake/handshake.proto": imp("sdk/remote/v0/remote.proto")},
			`sdk/remote/handshake/handshake.proto:3: imports "sdk/remote/v0/remote.proto": the handshake file imports nothing`},
		{"an upstream file outside the importers of its entry", map[string]string{"plugins/x/x.proto": imp("up/api/a.proto")},
			`plugins/x/x.proto:3: imports "up/api/a.proto": outside the importers of its register entry up`},
		{"a root outside the repository", map[string]string{"tools/proto-roots.txt": ".\n../outside\n"}, `the root "../outside" is outside the repository`},
		{"an import that resolves under no root", map[string]string{"sdk/remote/x/x.proto": imp("nowhere/a.proto")},
			`sdk/remote/x/x.proto:3: imports "nowhere/a.proto": it resolves under no root and has no prefix of imports.proto of an entry`},
		{"a prefix matched on part of a segment", map[string]string{"sdk/remote/x/x.proto": imp("up/apix/a.proto")}, "resolves under no root"},
		{"a repository file that the table refuses", map[string]string{"plugins/x/x.proto": imp("sdk/remote/v0/remote.proto")},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marks.Run(t, tc.name, func(t testing.TB) {
				d, r := t.TempDir(), t.TempDir()
				for name, content := range base {
					write(t, d, name, content)
				}
				for name, content := range tc.files {
					write(t, d, name, content)
				}
				write(t, r, "register.yaml", reg)
				err := run([]string{"imports", d, filepath.Join(r, "register.yaml")})
				if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
					t.Errorf("err %v, want %q", err, tc.want)
				}
			})
		})
	}
}
