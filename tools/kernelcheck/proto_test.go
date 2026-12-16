package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The compiler roots describe a namespace of relative slash paths. A file
// beside one of those roots is not an import within it (ADR-054 decision 39).
func TestProtoImportsStayUnderTheirDeclaredRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, rootsFile, "definitions\n")
	write(t, root, "register.yaml", "entries: []\n")
	write(t, root, "definitions/local.proto", `syntax = "proto3";`)
	write(t, root, "shared.proto", `syntax = "proto3";`)
	write(t, root, "test/use.proto", `import "../shared.proto"; import "local.proto";`)
	err := run([]string{"imports", root, filepath.Join(root, "register.yaml")})
	if err != nil && strings.Contains(err.Error(), `imports "local.proto"`) {
		t.Fatalf("a valid local import was refused: %v", err)
	}
	expectfail.Run(t, "proto imports may name a file beside a declared root", func(t testing.TB) {
		if err == nil || !strings.Contains(err.Error(), `test/use.proto:1: imports "../shared.proto"`) {
			t.Errorf("import outside the declared root: %v; want an import diagnostic", err)
		}
	})
}

// U2 over the imports of .proto files (ADR-054 decisions 39 and 44): a .proto file under
// sdk/def and the frozen handshake file import nothing; a file of the repository is
// imported where the table of 07 §1.1 lets the directory of the importing file import
// the directory of the imported one; any other import names a file that an upstream
// publishes and passes only under a prefix of imports.proto of an entry that lists the
// importing directory, matched on whole path segments. Imports resolve against the
// roots of tools/proto-roots.txt, which the adapter generator gives the compiler: a root
// outside the repository fails, and so does an import that resolves under no root and
// has no prefix of an entry. A file under testdata and a commented import are not read;
// an import in single quotes, one with no blank after its keyword, one whose path is
// adjacent string literals, with comments between them or escapes in them, one after a
// string that holds the marks of a comment, an option import of edition 2024, and one
// whose tokens a vertical tab separates, are read as the compiler reads them.
func TestProtoImports(t *testing.T) {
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
		// The compiler reads an import in single quotes, and one with no blank after the
		// keyword, as it reads the double-quoted form.
		{"a single-quoted import", map[string]string{"sdk/def/x/v0/x.proto": "syntax = \"proto3\";\n\nimport 'sdk/def/y/v0/y.proto';\n"},
			`sdk/def/x/v0/x.proto:3: imports "sdk/def/y/v0/y.proto": a .proto file under sdk/def imports nothing`},
		{"an import with no blank after the keyword", map[string]string{"sdk/def/x/v0/x.proto": "syntax = \"proto3\";\n\nimport\"sdk/def/y/v0/y.proto\";\n"},
			`sdk/def/x/v0/x.proto:3: imports "sdk/def/y/v0/y.proto": a .proto file under sdk/def imports nothing`},
		{"a public import with no blank after its keyword", map[string]string{"sdk/def/x/v0/x.proto": "syntax = \"proto3\";\n\nimport public\"sdk/def/y/v0/y.proto\";\n"},
			`sdk/def/x/v0/x.proto:3: imports "sdk/def/y/v0/y.proto": a .proto file under sdk/def imports nothing`},
		// The compiler joins adjacent string literals, skips a comment between two tokens,
		// decodes the escapes of a literal and reads the marks of a comment inside a
		// string as part of the string.
		{"adjacent literals in a proto under sdk/def", map[string]string{"sdk/def/x/v0/x.proto": "syntax = \"proto3\";\n\nimport \"sdk/def/y/v0/\" \"y.proto\";\n"},
			`sdk/def/x/v0/x.proto:3: imports "sdk/def/y/v0/y.proto": a .proto file under sdk/def imports nothing`},
		{"adjacent literals in a plugin", map[string]string{"plugins/x/x.proto": "syntax = \"proto3\";\n\nimport \"sdk/remote/v0/\"\n  'remote.proto';\n"},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		{"a comment between the literals", map[string]string{"plugins/x/x.proto": "syntax = \"proto3\";\n\nimport /* a */ \"sdk/remote/\" // b\n \"v0/remote.proto\" /* c */ ;\n"},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		{"escapes in the path", map[string]string{"plugins/x/x.proto": "syntax = \"proto3\";\n\nimport \"sdk\\x2fremote/v0/remote\\056pr\\u006fto\";\n"},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		// The compiler of edition 2024 resolves the file of an option import as it does any
		// other import.
		{"an option import", map[string]string{"plugins/x/x.proto": "edition = \"2024\";\n\nimport option \"sdk/remote/v0/remote.proto\";\n"},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		// The compiler reads a vertical tab as a blank, as it reads a space, a tab, a form
		// feed, a carriage return and a newline.
		{"a vertical tab after the keyword", map[string]string{"plugins/x/x.proto": "syntax = \"proto3\";\n\nimport\v\"sdk/remote/v0/remote.proto\";\n"},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		{"vertical tabs between the literals and before the semicolon", map[string]string{"plugins/x/x.proto": "syntax = \"proto3\";\n\nimport \"sdk/remote/v0/\"\v\"remote.proto\"\v;\n"},
			`plugins/x/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		{"the marks of a comment inside string literals", map[string]string{"plugins/x/x.proto": "syntax = \"proto3\";\n\noption java_package = \"a/*\";\nimport \"sdk/remote/v0/remote.proto\";\noption java_outer_classname = \"*/\";\n"},
			`plugins/x/x.proto:4: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		// A directory named node_modules is read as any other.
		{"a file under node_modules", map[string]string{"plugins/x/node_modules/x.proto": imp("sdk/remote/v0/remote.proto")},
			`plugins/x/node_modules/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		// So is a directory named .claude, but at the root of the repository, which may hold
		// other working copies of the repository.
		{"a file under a nested .claude", map[string]string{"plugins/x/.claude/x.proto": imp("sdk/remote/v0/remote.proto")},
			`plugins/x/.claude/x.proto:3: imports "sdk/remote/v0/remote.proto": a plugin imports the SDK`},
		{"a file under the .claude of the root", map[string]string{".claude/worktrees/w/plugins/x/x.proto": imp("sdk/remote/v0/remote.proto")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
	}
}
