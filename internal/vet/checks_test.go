// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const mp = modPath

func imp(paths ...string) string {
	s := "package p\n\nimport (\n"
	for _, p := range paths {
		s += "\t_ \"" + p + "\"\n"
	}
	return s + ")\n"
}

// mainImp is imp in a main package.
func mainImp(paths ...string) string {
	return strings.Replace(imp(paths...), "package p", "package main", 1)
}

func noList(string, string) ([]string, error) { return nil, nil }

func write(t testing.TB, dir, name, content string) {
	t.Helper()
	put(t, dir, map[string]string{name: content})
}

// testRegister holds what U2 reads of the upstream register (ADR-054 decision 13): the
// YAML library with its importers, pgx and River for the jobs provider, an upstream that a
// plugin wraps, two entries where one module path holds the other, and the wire of the
// two remote modules.
var testRegister = []Upstream{
	{ID: "go-yaml", Modules: []string{"go.yaml.in/yaml/v3"}, Importers: append(dirs("boot", "tools", "internal/plugingen"), ImportDir{Dir: "cmd/aiopsctl", Tests: true})},
	{ID: "river", Modules: []string{"github.com/riverqueue/river", "github.com/riverqueue/river/rivertype"}, Importers: dirs("plugins/jobs-queue")},
	{ID: "pgx", Modules: []string{"github.com/jackc/pgx/v5"}, Importers: dirs("plugins/jobs-queue", "sdk/def/sql/v0/driver", "sdk/def/sql/v0/fake", "sdk/def/sql/v0/conformance")},
	{ID: "wrapped", Modules: []string{"example.org/wrapped"}, Plugins: []string{"aiops/wrapper"}},
	{ID: "a", Modules: []string{"example.org/a"}, Importers: dirs("internal/serve")},
	{ID: "b", Modules: []string{"example.org/a/b"}, Importers: dirs("tools")},
	{ID: "grpc-go", Modules: []string{"google.golang.org/grpc"}, Importers: dirs("sdk/remote", "sdk/remotehost")},
}

func dirs(d ...string) []ImportDir {
	var out []ImportDir
	for _, x := range d {
		out = append(out, ImportDir{Dir: x})
	}
	return out
}

func TestImports(t *testing.T) {
	for _, tc := range []struct {
		name, file, src string
		want            string // substring of the report; empty means pass
	}{
		{"kernel std", "sdk/kernel/a.go", imp("fmt", "log/slog"), ""},
		{"kernel third party", "sdk/kernel/a.go", imp("example.com/x"), "sdk/kernel imports the standard library only"},
		{"kernel test third party", "sdk/kernel/a_test.go", imp(mp + "/sdk/testkit/kerneltest"), "sdk/kernel imports the standard library only"},
		{"def kernel", "sdk/def/clock/v0/a.go", imp(mp+"/sdk/kernel", mp+"/sdk/def/clock/v0"), ""},
		{"def third party", "sdk/def/clock/v0/a.go", imp("github.com/jackc/pgx/v5"), "sdk/def imports"},
		{"def sql driver pgx", "sdk/def/sql/v0/driver/keys.go", imp("github.com/jackc/pgx/v5", "github.com/jackc/pgx/v5/pgconn", "github.com/jackc/pgx/v5/pgxpool"), ""},
		{"def sql fake pgx", "sdk/def/sql/v0/fake/fake.go", imp("github.com/jackc/pgx/v5"), ""},
		{"def sql conformance pgx", "sdk/def/sql/v0/conformance/conformance.go", imp("github.com/jackc/pgx/v5"), ""},
		{"def sql root pgx", "sdk/def/sql/v0/sql.go", imp("github.com/jackc/pgx/v5"), "sdk/def imports"},
		{"def sql driver other upstream", "sdk/def/sql/v0/driver/a.go", imp("example.com/x"), "sdk/def imports"},
		{"def other fake pgx", "sdk/def/clock/v0/fake/a.go", imp("github.com/jackc/pgx/v5"), "sdk/def imports"},
		{"def test testkit", "sdk/def/clock/v0/a_test.go", imp(mp + "/sdk/testkit/kerneltest"), ""},
		{"def non-test testkit", "sdk/def/clock/v0/a.go", imp(mp + "/sdk/testkit/kerneltest"), "sdk/def imports"},
		{"boot allowed", "boot/a.go", imp("os", "go.yaml.in/yaml/v3", mp+"/sdk/kernel", mp+"/sdk/def/launch/v0", mp+"/sdk/def/loader/v0", mp+"/sdk/def/composition/v0"), ""},
		{"boot other def", "boot/a.go", imp(mp + "/sdk/def/clock/v0"), "boot imports"},
		{"boot plugin", "boot/a.go", imp(mp + "/plugins/clock"), "boot imports"},
		{"boot loader", "boot/a.go", imp(mp + "/loader"), "boot imports"},
		{"boot cmd", "boot/a.go", imp(mp + "/cmd/aiopsctl"), "boot imports"},
		{"boot test dir", "boot/a.go", imp(mp + "/test/x"), "boot imports"},
		{"boot dist", "boot/a.go", imp(mp + "/dist"), "boot imports"},
		{"boot third party", "boot/a.go", imp("github.com/jackc/pgx/v5"), "U2: imported outside the plugins and importers of its register entry pgx"},
		{"boot testdata skipped", "boot/testdata/a.go", imp(mp + "/plugins/clock"), ""},
		{"loader allowed", "loader/a.go", imp("os", mp+"/sdk/kernel", mp+"/sdk/def/launch/v0", mp+"/sdk/def/loader/v0", mp+"/sdk/def/composition/v0"), ""},
		{"loader other def", "loader/a.go", imp(mp + "/sdk/def/reload/v0"), "loader imports"},
		{"loader test other def", "loader/a_test.go", imp(mp + "/sdk/def/clock/v0/fake"), "loader imports"},
		{"loader yaml", "loader/a.go", imp("go.yaml.in/yaml/v3"), "loader imports"},
		{"loader plugin", "loader/a.go", imp(mp + "/plugins/clock"), "loader imports"},
		{"loader test fake", "loader/a_test.go", imp(mp + "/sdk/def/loader/v0/fake"), ""},
		{"loader non-test fake", "loader/a.go", imp(mp + "/sdk/def/clock/v0/fake"), "no fake or sdk/testkit"},
		{"plugin ok", "plugins/a/plugin.go", imp(mp+"/sdk/kernel", mp+"/sdk/def/clock/v0", mp+"/plugins/a/internal/x"), ""},
		{"plugin imports sdk/plugin", "plugins/a/plugin.go", imp(mp+"/sdk/plugin", mp+"/sdk/kernel"), ""},
		{"def declares a gate", "sdk/def/approval/v0/a.go", imp(mp + "/sdk/gate"), ""},
		{"def names an entity", "sdk/def/changes/v0/a.go", imp(mp + "/sdk/entity"), ""},
		{"plugin names an entity", "plugins/correlate/internal/core/a.go", imp(mp + "/sdk/entity"), ""},
		{"example entity", "examples/a/plugin.go", imp(mp + "/sdk/entity"), ""},
		{"loader entity", "loader/a.go", imp(mp + "/sdk/entity"), "loader imports"},
		{"plugin checks a gate", "plugins/approval/internal/core/a.go", imp(mp + "/sdk/gate"), ""},
		{"example gate", "examples/a/plugin.go", imp(mp + "/sdk/gate"), ""},
		{"sdk/gate allowed", "sdk/gate/a.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/composition/v0"), ""},
		{"sdk/gate test fake and testkit", "sdk/gate/a_test.go", imp(mp+"/sdk/gate", mp+"/sdk/def/tenants/v0/fake", mp+"/sdk/testkit/kerneltest"), ""},
		{"sdk/gate non-test testkit", "sdk/gate/a.go", imp(mp + "/sdk/testkit/kerneltest"), "sdk/gate imports the standard library, sdk/kernel and sdk/def only"},
		{"sdk/gate third party", "sdk/gate/a.go", imp("example.com/x"), "sdk/gate imports"},
		{"sdk/gate sdk/plugin", "sdk/gate/a.go", imp(mp + "/sdk/plugin"), "sdk/gate imports"},
		{"plugin guards its rows", "plugins/notifications/internal/core/a.go", imp(mp + "/sdk/guard"), ""},
		{"example guard", "examples/a/plugin.go", imp(mp + "/sdk/guard"), ""},
		{"sdk/guard allowed", "sdk/guard/a.go", imp("log/slog"), ""},
		{"sdk/guard kernel", "sdk/guard/a.go", imp(mp + "/sdk/kernel"), "sdk/guard imports the standard library only"},
		{"sdk/guard test testkit", "sdk/guard/a_test.go", imp(mp + "/sdk/testkit/expectfail"), ""},
		{"sdk/guard non-test testkit", "sdk/guard/a.go", imp(mp + "/sdk/testkit/expectfail"), "sdk/guard imports the standard library only"},
		{"a read tool", "plugins/tool-metrics-query/plugin.go", imp(mp + "/sdk/readtool"), ""},
		{"sdk/readtool allowed", "sdk/readtool/a.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/tools/v0"), ""},
		{"sdk/readtool sdk/plugin", "sdk/readtool/a.go", imp(mp + "/sdk/plugin"), "sdk/readtool imports the standard library, sdk/kernel and sdk/def only"},
		{"def readtool", "sdk/def/tools/v0/a.go", imp(mp + "/sdk/readtool"), "sdk/def imports"},
		{"def guard", "sdk/def/echoers/v0/fake/a.go", imp(mp + "/sdk/guard"), "sdk/def imports"},
		{"loader guard", "loader/a.go", imp(mp + "/sdk/guard"), "loader imports"},
		{"boot gate", "boot/a.go", imp(mp + "/sdk/gate"), "boot imports"},
		{"loader gate", "loader/a.go", imp(mp + "/sdk/gate"), "loader imports"},
		{"sdk/plugin gate", "sdk/plugin/a.go", imp(mp + "/sdk/gate"), "sdk/plugin imports"},
		{"sdk/plugin allowed", "sdk/plugin/a.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/launch/v0"), ""},
		{"sdk/plugin third party", "sdk/plugin/a.go", imp("example.com/x"), "sdk/plugin imports the standard library, sdk/kernel and sdk/def only"},
		{"sdk/plugin test testkit", "sdk/plugin/a_test.go", imp(mp + "/sdk/testkit/kerneltest"), ""},
		{"sdk/plugin external test", "sdk/plugin/a_test.go", imp(mp+"/sdk/plugin", mp+"/sdk/kernel"), ""},
		{"sdk/plugin non-test testkit", "sdk/plugin/a.go", imp(mp + "/sdk/testkit/kerneltest"), "sdk/plugin imports"},
		{"sdk/plugin yaml", "sdk/plugin/a.go", imp("go.yaml.in/yaml/v3"), "sdk/plugin imports"},
		{"def imports sdk/plugin", "sdk/def/clock/v0/a.go", imp(mp + "/sdk/plugin"), "sdk/def imports"},
		{"boot imports sdk/plugin", "boot/a.go", imp(mp + "/sdk/plugin"), "boot imports"},
		{"loader imports sdk/plugin", "loader/a.go", imp(mp + "/sdk/plugin"), "loader imports"},
		{"plugin third party", "plugins/a/internal/x/x.go", imp("github.com/jackc/pgx/v5"), "U2: imported outside the plugins and importers of its register entry pgx"},
		{"importer of pgx and River", "plugins/jobs-queue/internal/core/x.go", imp("github.com/jackc/pgx/v5", "github.com/riverqueue/river/rivertype"), ""},
		{"an importer is a directory", "plugins/a/internal/x/x.go", imp("github.com/riverqueue/river"), "U2: imported outside the plugins and importers of its register entry river"},
		{"the plugin of an entry", "plugins/wrapper/internal/x/x.go", imp("example.org/wrapped/client"), ""},
		{"another plugin of no entry", "plugins/other/internal/x/x.go", imp("example.org/wrapped/client"), "U2: imported outside the plugins and importers of its register entry wrapped"},
		{"plugin other plugin", "plugins/a/plugin.go", imp(mp + "/plugins/b"), "a plugin imports"},
		{"plugin boot", "plugins/a/plugin.go", imp(mp + "/boot"), "a plugin imports"},
		{"plugin loader", "plugins/a/plugin.go", imp(mp + "/loader"), "a plugin imports"},
		{"plugin cmd", "plugins/a/plugin.go", imp(mp + "/cmd/x"), "a plugin imports"},
		{"plugin yaml", "plugins/a/plugin.go", imp("go.yaml.in/yaml/v3"), "U2: imported outside the plugins and importers of its register entry go-yaml"},
		{"plugin test testkit", "plugins/a/plugin_test.go", imp(mp + "/sdk/testkit/kerneltest"), ""},
		{"plugin non-test testkit", "plugins/a/plugin.go", imp(mp + "/sdk/testkit/kerneltest"), "no fake or sdk/testkit"},
		{"the mount of the sql suite", "internal/sqlsite/sqlsite.go", imp(mp+"/plugins/sql-postgres", mp+"/plugins/sql-platform", mp+"/sdk/testkit/sqlfake"), ""},
		{"a sql provider's test on that mount", "plugins/sql-postgres/conformance_test.go", imp(mp + "/internal/sqlsite"), ""},
		{"a sql provider on that mount", "plugins/sql-platform/plugin.go", imp(mp + "/internal/sqlsite"), "a plugin imports"},
		{"the tests of the Slack surface on its far end", "plugins/chat-surface-slack/plugin_test.go", imp(mp + "/internal/slackreplay"), ""},
		{"the Slack surface on its far end", "plugins/chat-surface-slack/plugin.go", imp(mp + "/internal/slackreplay"), "only a test imports"},
		{"another plugin's test on the far end of Slack", "plugins/notifier-slack/plugin_test.go", imp(mp + "/internal/slackreplay"), "a plugin imports"},
		{"the tests of the external on-call provider on its far end", "plugins/on-call-provider-external/plugin_test.go", imp(mp + "/internal/oncallreplay"), ""},
		{"the external on-call provider on its far end", "plugins/on-call-provider-external/plugin.go", imp(mp + "/internal/oncallreplay"), "only a test imports"},
		{"the tests of the external harness on its far end", "plugins/harness-external/plugin_test.go", imp(mp + "/internal/harnessreplay"), ""},
		{"the external harness on its far end", "plugins/harness-external/plugin.go", imp(mp + "/internal/harnessreplay"), "only a test imports"},
		{"another plugin's test on the far end of the external harness", "plugins/agent-runs/plugin_test.go", imp(mp + "/internal/harnessreplay"), "a plugin imports"},
		{"another plugin's test on the far end of the on-call engine", "plugins/paging/plugin_test.go", imp(mp + "/internal/oncallreplay"), "a plugin imports"},
		{"another plugin's test on that mount", "plugins/a/plugin_test.go", imp(mp + "/internal/sqlsite"), "a plugin imports"},
		{"a command on that mount", "cmd/aiopsctl/x.go", imp(mp + "/internal/sqlsite"), "only a test imports internal/sqlsite"},
		{"plugin exported package", "plugins/a/api/api.go", imp("fmt"), "under internal/"},
		{"plugin extra root file", "plugins/a/other.go", imp("fmt"), "under internal/"},
		{"plugin test at root", "plugins/a/zz_cycle_test.go", imp("fmt"), ""},
		{"contrib ok", "contrib/a/internal/x/x.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/clock/v0", mp+"/sdk/plugin", mp+"/contrib/a/internal/y"), ""},
		{"contrib test", "contrib/a/plugin_test.go", imp(mp+"/sdk/testkit/kerneltest", mp+"/sdk/def/clock/v0/fake"), ""},
		{"contrib plugin", "contrib/a/plugin.go", imp(mp + "/plugins/clock"), "a contrib module imports"},
		{"contrib root module", "contrib/a/internal/x/x.go", imp(mp + "/internal/serve"), "a contrib module imports"},
		{"contrib test of the root module", "contrib/a/plugin_test.go", imp(mp + "/internal/serve"), "a contrib module imports"},
		{"contrib other contrib", "contrib/a/plugin.go", imp(mp + "/contrib/b"), "a contrib module imports"},
		{"contrib upstream of no entry", "contrib/a/plugin.go", imp("example.org/unlisted"), "U2: its module is in no entry's modules"},
		{"example sdk", "examples/a/plugin.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/clock/v0", mp+"/sdk/plugin", mp+"/examples/a/x"), ""},
		{"example internal", "examples/a/plugin.go", imp(mp + "/internal/runfile"), "an example imports"},
		{"example other example", "examples/a/plugin.go", imp(mp + "/examples/b"), "an example imports"},
		{"example plugin", "examples/a/plugin.go", imp(mp + "/plugins/clock"), "an example imports"},
		{"example boot", "examples/a/plugin.go", imp(mp + "/boot"), "an example imports"},
		{"example third party", "examples/a/plugin.go", imp("github.com/jackc/pgx/v5"), "an example imports"},
		{"example test", "examples/a/plugin_test.go", imp(mp+"/sdk/testkit/kerneltest", mp+"/sdk/def/clock/v0/fake", mp+"/examples/b"), ""},
		{"example test internal", "examples/a/plugin_test.go", imp(mp + "/internal/runfile"), "an example imports"},
		{"example list", "examples/examples.go", imp(mp+"/examples/a", mp+"/sdk/kernel"), ""},
		{"example list internal", "examples/examples.go", imp(mp + "/internal/runfile"), "an example imports"},
		{"yaml in tools", "tools/x/x.go", imp("go.yaml.in/yaml/v3"), ""},
		{"module of no entry", "test/x/x_test.go", imp("gopkg.in/yaml.v3"), "U2: its module is in no entry's modules"},
		{"yaml in plugingen", "internal/plugingen/x.go", imp("go.yaml.in/yaml/v3"), ""},
		{"loader test of its own package", "loader/zz_cycle_test.go", imp(mp+"/loader", mp+"/sdk/testkit/cycle", mp+"/sdk/def/launch/v0/fake"), ""},
		{"loader source of its own package", "loader/a.go", imp(mp + "/loader"), "loader imports"},
		{"yaml in another internal package", "internal/serve/x.go", imp("go.yaml.in/yaml/v3"), "U2: imported outside the plugins and importers of its register entry go-yaml"},
		{"yaml in a test of an importer of tests", "cmd/aiopsctl/x_test.go", imp("go.yaml.in/yaml/v3"), ""},
		{"yaml outside the tests of an importer of tests", "cmd/aiopsctl/x.go", imp("go.yaml.in/yaml/v3"), "U2: imported outside the plugins and importers of its register entry go-yaml"},
		{"module of no entry in a command", "cmd/aiopsctl/x.go", imp("example.org/unlisted"), "U2: its module is in no entry's modules"},
		{"the longest module path names the entry", "tools/x/x.go", imp("example.org/a/b/c"), ""},
		{"the longest module path names the entry elsewhere", "internal/serve/x.go", imp("example.org/a/b/c"), "U2: imported outside the plugins and importers of its register entry b"},
		{"a shorter module path", "internal/serve/x.go", imp("example.org/a/c"), ""},
		{"fake in test tree", "test/x/x.go", imp(mp + "/sdk/def/clock/v0/fake"), ""},
		{"fake in aiopsctl", "cmd/aiopsctl/x.go", imp(mp + "/sdk/def/clock/v0/fake"), ""},
		{"fake in cmd/aiops", "cmd/aiops/x.go", imp(mp + "/sdk/def/clock/v0/fake"), "no fake or sdk/testkit"},
		{"testkit in dist", "dist/x.go", imp(mp + "/sdk/testkit/kerneltest"), "no fake or sdk/testkit"},
		{"commands in aiopsctl", "cmd/aiopsctl/x.go", imp(mp + "/sdk/def/commands/v0"), "no command code in a main"},
		{"operations in aiops", "cmd/aiops/x.go", imp(mp + "/sdk/def/operations/v0"), "no command code in a main"},
		{"commands fake in an aiopsctl test", "cmd/aiopsctl/x_test.go", imp(mp + "/sdk/def/commands/v0/fake"), "no command code in a main"},
		{"launch in aiopsctl", "cmd/aiopsctl/x.go", imp(mp + "/sdk/def/launch/v0"), ""},
		{"commands in a command row", "plugins/command-x/plugin.go", imp(mp + "/sdk/def/commands/v0"), ""},
		// The rows of the two remote modules (07-c4-plugin-sdk.md:32) and the refusal of
		// both by in-process code, cmd/ and internal/ included (ADR-054 decision 57).
		{"remote allowed", "sdk/remote/kernelside/a.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/echoers/v0", mp+"/sdk/remote/handshake", "google.golang.org/grpc"), ""},
		{"remote adapter", "sdk/remote/def/echoers/v0/a.go", imp(mp+"/sdk/def/echoers/v0", mp+"/sdk/remote", "google.golang.org/grpc/codes"), ""},
		{"listeners of a gate", "sdk/remote/def/approval/v0/a.go", imp(mp+"/sdk/def/approval/v0", mp+"/sdk/entity", mp+"/sdk/remote"), ""},
		{"remote gate", "sdk/remote/a.go", imp(mp + "/sdk/gate"), "sdk/remote imports"},
		{"remote test testkit", "sdk/remote/a_test.go", imp(mp+"/sdk/testkit/cycle", mp+"/sdk/def/echoers/v0/fake"), ""},
		{"kernel side test remotehost", "sdk/remote/kernelside/a_test.go", imp(mp+"/sdk/remotehost", mp+"/sdk/remote/def/echoers/v0"), ""},
		{"remote boot", "sdk/remote/kernelside/a.go", imp(mp + "/boot"), "sdk/remote imports"},
		{"remote loader", "sdk/remote/a.go", imp(mp + "/loader"), "sdk/remote imports"},
		{"remote plugin", "sdk/remote/a.go", imp(mp + "/plugins/x"), "sdk/remote imports"},
		{"remote sdk/plugin", "sdk/remote/v0/a.go", imp(mp + "/sdk/plugin"), "sdk/remote imports"},
		{"remote root-module package", "sdk/remote/a.go", imp(mp + "/internal/runfile"), "sdk/remote imports"},
		{"remote non-test testkit", "sdk/remote/a.go", imp(mp + "/sdk/testkit/cycle"), "sdk/remote imports"},
		{"kernel side non-test remotehost", "sdk/remote/kernelside/a.go", imp(mp + "/sdk/remotehost"), "sdk/remote imports"},
		{"remote other test remotehost", "sdk/remote/handshake/a_test.go", imp(mp + "/sdk/remotehost"), "sdk/remote imports"},
		{"remote upstream of another entry", "sdk/remote/a.go", imp("github.com/jackc/pgx/v5"), "U2: imported outside the plugins and importers of its register entry pgx"},
		{"remotehost allowed", "sdk/remotehost/a.go", imp("fmt", mp+"/sdk/kernel", mp+"/sdk/def/echoers/v0", mp+"/sdk/remote", mp+"/sdk/remote/v0", mp+"/sdk/remotehost/internal/x", "google.golang.org/grpc"), ""},
		{"remotehost gate", "sdk/remotehost/a.go", imp(mp+"/sdk/gate", mp+"/sdk/entity"), ""},
		{"remotehost guard", "sdk/remotehost/a.go", imp(mp + "/sdk/guard"), "sdk/remotehost imports"},
		{"remotehost test testkit", "sdk/remotehost/a_test.go", imp(mp+"/sdk/testkit/expectfail", mp+"/sdk/def/echoers/v0/fake"), ""},
		{"remotehost boot", "sdk/remotehost/a.go", imp(mp + "/boot"), "sdk/remotehost imports"},
		{"remotehost loader", "sdk/remotehost/a.go", imp(mp + "/loader"), "sdk/remotehost imports"},
		{"remotehost sdk/plugin", "sdk/remotehost/a.go", imp(mp + "/sdk/plugin"), "sdk/remotehost imports"},
		{"remotehost root-module package", "sdk/remotehost/internal/x/x.go", imp(mp + "/internal/runfile"), "sdk/remotehost imports"},
		{"remotehost non-test testkit", "sdk/remotehost/a.go", imp(mp + "/sdk/testkit/cycle"), "sdk/remotehost imports"},
		{"server remotehost", "cmd/aiops/a.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"aiopsctl test remote", "cmd/aiopsctl/a_test.go", imp(mp + "/sdk/remote/kernelside"), "imports neither sdk/remote nor sdk/remotehost"},
		{"internal remote", "internal/builder/a.go", imp(mp + "/sdk/remote"), "imports neither sdk/remote nor sdk/remotehost"},
		{"internal test remotehost", "internal/serve/a_test.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"plugin remotehost", "plugins/a/plugin.go", imp(mp + "/sdk/remotehost"), "a plugin imports"},
		{"plugin remote", "plugins/a/internal/x/x.go", imp(mp + "/sdk/remote/v0"), "a plugin imports"},
		{"plugin and test import the messages of an API", "plugins/a/internal/x/x_test.go", imp(mp + "/sdk/remote/api/fleet/v1"), ""},
		{"plugin imports a package named as an API", "plugins/a/plugin.go", imp(mp + "/sdk/remote/apis/x"), "a plugin imports"},
		// The proxy plugin, plugins/remote with its internal package, imports the module
		// sdk/remote: the root package, v0, handshake, kernelside and the generated adapters
		// sdk/remote/def/<name>/v<N>, tests included. It never imports sdk/remotehost, and no
		// other plugin imports either module (ADR-054 decision 57; ADR-063 decisions 9 and 11).
		{"proxy imports the module sdk/remote", "plugins/remote/internal/proxy/a.go",
			imp(mp+"/sdk/remote", mp+"/sdk/remote/v0", mp+"/sdk/remote/handshake", mp+"/sdk/remote/kernelside", mp+"/sdk/remote/def/echoers/v0"), ""},
		{"proxy plugin.go imports the kernel side", "plugins/remote/plugin.go", imp(mp+"/sdk/remote/kernelside", mp+"/sdk/remote/def/stampers/v0"), ""},
		{"proxy test imports v0 and handshake", "plugins/remote/internal/proxy/a_test.go", imp(mp+"/sdk/remote/v0", mp+"/sdk/remote/handshake"), ""},
		{"proxy imports remotehost", "plugins/remote/internal/proxy/a.go", imp(mp + "/sdk/remotehost"), "a plugin imports"},
		{"proxy test imports remotehost", "plugins/remote/internal/proxy/a_test.go", imp(mp + "/sdk/remotehost"), "a plugin imports"},
		{"proxy imports another package of sdk/remote", "plugins/remote/internal/proxy/a.go", imp(mp + "/sdk/remote/internal/x"), "a plugin imports"},
		{"another plugin named remote-x imports sdk/remote", "plugins/remote-x/plugin.go", imp(mp + "/sdk/remote"), "a plugin imports"},
		{"example remotehost", "examples/a/plugin.go", imp(mp + "/sdk/remotehost"), "an example imports"},
		{"example test remote", "examples/a/plugin_test.go", imp(mp + "/sdk/remote"), "an example imports"},
		{"boot remote", "boot/a.go", imp(mp + "/sdk/remote"), "boot imports"},
		{"loader test remotehost", "loader/a_test.go", imp(mp + "/sdk/remotehost"), "loader imports"},
		{"def remote", "sdk/def/echoers/v0/a.go", imp(mp + "/sdk/remote"), "sdk/def imports"},
		{"sdk/plugin test remotehost", "sdk/plugin/a_test.go", imp(mp + "/sdk/remotehost"), "sdk/plugin imports"},
		// Every other package is in-process code too, tests included: the plugins and the
		// tests of the test distribution, the release's module table, the templates, the
		// tools, the root package and the other SDK packages (ADR-054 decision 57).
		{"test plugin remotehost", "test/dist/plugins/x/plugin.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"test kernel side", "test/failure-matrix/x.go", imp(mp + "/sdk/remote/kernelside"), "imports neither sdk/remote nor sdk/remotehost"},
		{"tools test remotehost", "tools/x/main_test.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"dist remote", "dist/modules.go", imp(mp + "/sdk/remote/v0"), "imports neither sdk/remote nor sdk/remotehost"},
		{"templates remotehost", "templates/templates.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"root package remote", "manifests.go", imp(mp + "/sdk/remote"), "imports neither sdk/remote nor sdk/remotehost"},
		{"sdk/gate remotehost", "sdk/gate/x.go", imp(mp + "/sdk/remotehost"), "sdk/gate imports"},
		{"sdk/entity test remote", "sdk/entity/x_test.go", imp(mp + "/sdk/remote"), "imports neither sdk/remote nor sdk/remotehost"},
		{"sdk/testkit remotehost", "sdk/testkit/x/x.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		// The wire directory of the tests, test/remotewire, imports the root package of
		// sdk/remote, v0, handshake and kernelside, for the plugin halves of the test
		// definition and a scripted kernel; a main package there, a remote test plugin, also
		// sdk/remotehost and the generated adapters, and its tests the proxy plugin,
		// kerneltest and the suites, which they may import already (ADR-054 decisions 56 and
		// 57, their notes of 2026-12-01 and 2026-12-05). A package of it that is not a main,
		// a main elsewhere under test/ and any other package of the two modules stay refused.
		{"wire imports four packages of sdk/remote", "test/remotewire/probe/v0/a.go",
			imp(mp+"/sdk/remote", mp+"/sdk/remote/v0", mp+"/sdk/remote/handshake", mp+"/sdk/remote/kernelside"), ""},
		{"wire test imports v0 and handshake", "test/remotewire/x/x_test.go", imp(mp+"/sdk/remote/v0", mp+"/sdk/remote/handshake"), ""},
		{"test plugin main imports remotehost and an adapter", "test/remotewire/cmd/x/main.go", mainImp(mp+"/sdk/remotehost", mp+"/sdk/remote/def/echoers/v0", mp+"/sdk/remote"), ""},
		{"test of a test plugin main imports remotehost", "test/remotewire/cmd/x/main_test.go", mainImp(mp+"/sdk/remotehost", mp+"/sdk/remote/v0"), ""},
		{"test of a test plugin main imports the proxy, kerneltest and a suite", "test/remotewire/cmd/x/main_test.go",
			mainImp(mp+"/plugins/remote", mp+"/sdk/testkit/kerneltest", mp+"/sdk/def/echoers/v0/conformance"), ""},
		{"wire package that is not a main imports remotehost", "test/remotewire/probe/v0/a.go", imp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"wire test that is not a main imports an adapter", "test/remotewire/x/x_test.go", imp(mp + "/sdk/remote/def/echoers/v0"), "imports neither sdk/remote nor sdk/remotehost"},
		{"wire imports another package of sdk/remote", "test/remotewire/x/x.go", imp(mp + "/sdk/remote/internal/x"), "imports neither sdk/remote nor sdk/remotehost"},
		{"main outside the wire directory imports remotehost", "test/dist/cmd/x/main.go", mainImp(mp + "/sdk/remotehost"), "imports neither sdk/remote nor sdk/remotehost"},
		{"main outside the wire directory imports the root package", "test/x/main.go", mainImp(mp + "/sdk/remote"), "imports neither sdk/remote nor sdk/remotehost"},
		// A package under testdata is built once a file imports it, and no walk of make
		// check reads it, so an import of one would carry code past every row, the fence
		// of the seam and the report of the marks: the kernel side would link
		// sdk/remotehost, sdk/remotehost would reach the seam, and a test would run a mark
		// that is neither reported nor counted (ADR-054 decisions 40 and 57; ADR-044
		// decision 37; ADR-063 decision 29). It is refused in every file, tests included.
		{"kernel side testdata", "sdk/remote/kernelside/link.go", imp(mp + "/sdk/remote/kernelside/testdata/hostlink"), "a package under testdata"},
		{"remotehost testdata", "sdk/remotehost/seamlink.go", imp(mp + "/sdk/remotehost/testdata/seam"), "a package under testdata"},
		{"test testdata", "internal/xfprobe/xfprobe_test.go", imp(mp + "/internal/xfprobe/testdata/suite"), "a package under testdata"},
		{"plugin testdata", "plugins/a/plugin.go", imp(mp + "/plugins/a/testdata/x"), "a package under testdata"},
		{"upstream testdata", "tools/x/x.go", imp("go.yaml.in/yaml/v3/testdata/x"), "a package under testdata"},
		// The go command builds and tests a package under a directory named node_modules as
		// any other, so U2 reads it as any other.
		{"node_modules", "sdk/remote/def/node_modules/x/x_test.go", imp(mp + "/sdk/remotehost"), "sdk/remote imports"},
		{"node_modules in-process", "internal/node_modules/x/x.go", imp(mp + "/sdk/remote"), "imports neither sdk/remote nor sdk/remotehost"},
		// An import path can name a directory whose name begins with a dot, so a package
		// under .claude is built once a file imports it: U2 reads it as any other, but under
		// the .claude of the root of the repository, which may hold other working copies of
		// the repository.
		{"a nested .claude", "sdk/remote/def/.claude/x/x_test.go", imp(mp + "/sdk/remotehost"), "sdk/remote imports"},
		{"a nested .claude in-process", "internal/.claude/x/x.go", imp(mp + "/sdk/remote"), "imports neither sdk/remote nor sdk/remotehost"},
		{"the .claude of the root", ".claude/worktrees/w/internal/x/x.go", imp(mp + "/sdk/remote"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			write(t, d, tc.file, tc.src)
			err := Imports(d, testRegister, noList)
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want %q, got %v", tc.want, err)
			}
			if err != nil && !strings.Contains(err.Error(), tc.file+":") {
				t.Errorf("report lacks file:line: %v", err)
			}
		})
	}
}

// The main package of a remote example, examples/<name>/cmd/<name>/, imports
// sdk/remotehost and the generated adapter sdk/remote/def/<name>/v<N> of the registry
// that it serves, as a main of test/remotewire does, its tests included (07-c4-plugin-sdk.md
// §1.1, the examples row and its note of 2026-12-01; ADR-054 decision 57, its note of
// 2026-12-01). Every other package of examples/ stays refused, tests included, and so do
// a main elsewhere under an example and any other package of the two remote modules. The
// main is that of the remote example at the directory that the entrypoint of its
// plugin.yaml names.
func TestImportsOfARemoteExample(t *testing.T) {
	for _, tc := range []struct {
		name, file, src string
		want            string // substring of the report; empty means pass
	}{
		{"a remote example main imports remotehost and an adapter", "examples/x-remote/cmd/x-remote/main.go",
			mainImp("context", "os/signal", mp+"/sdk/remotehost", mp+"/sdk/remote/def/echoers/v0", mp+"/examples/x-remote"), ""},
		{"a test of a remote example main imports remotehost", "examples/x-remote/cmd/x-remote/main_test.go", mainImp(mp + "/sdk/remotehost"), ""},
		{"a package of an example imports remotehost", "examples/x-remote/plugin.go", imp(mp + "/sdk/remotehost"), "an example imports"},
		{"a test of an example imports an adapter", "examples/x-remote/plugin_test.go", imp(mp + "/sdk/remote/def/echoers/v0"), "an example imports"},
		{"an internal package of an example imports an adapter", "examples/x-remote/internal/echo/echo.go", imp(mp + "/sdk/remote/def/echoers/v0"), "an example imports"},
		{"a remote example main imports the root package of sdk/remote", "examples/x-remote/cmd/x-remote/main.go", mainImp(mp + "/sdk/remote"), "an example imports"},
		{"a remote example main imports v0", "examples/x-remote/cmd/x-remote/main.go", mainImp(mp + "/sdk/remote/v0"), "an example imports"},
		{"a remote example main imports internal", "examples/x-remote/cmd/x-remote/main.go", mainImp(mp + "/internal/runfile"), "an example imports"},
		{"a main at the root of an example imports remotehost", "examples/x-remote/main.go", mainImp(mp + "/sdk/remotehost"), "an example imports"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			write(t, d, "examples/x-remote/plugin.yaml", "id: example/x-remote\nruntimes: [remote]\nentrypoint: ./x-remote\n")
			write(t, d, tc.file, tc.src)
			err := Imports(d, testRegister, noList)
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestImportsReportFormatAndOrder(t *testing.T) {
	d := t.TempDir()
	write(t, d, "plugins/b/plugin.go", imp(mp+"/plugins/a", "fmt"))
	write(t, d, "boot/a.go", imp("fmt", mp+"/loader"))
	err := Imports(d, testRegister, noList)
	if err == nil {
		t.Fatal("no violation")
	}
	lines := strings.Split(err.Error(), "\n")[1:]
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "boot/a.go:5: imports "+mp+"/loader: boot imports") || !strings.HasPrefix(lines[1], "plugins/b/plugin.go:4: ") || !strings.Contains(lines[0], "(07-c4-plugin-sdk.md:") {
		t.Fatalf("unexpected report:\n%s", err)
	}
}

// The import boundary of a release build reads only the directories of its module table,
// each file by its path in the tree of the root module, with the register of that tree
// (ADR-060 decision 22): a plugin that imports another fails, a file outside the
// directories is not read, and a tree with no register fails.
func TestBoundaryOfTheDirectoriesOfATable(t *testing.T) {
	d := t.TempDir()
	write(t, d, "tools/upstream-components.yaml", "entries: []\n")
	write(t, d, "plugins/b/plugin.go", imp(mp+"/plugins/a"))
	write(t, d, "plugins/b/internal/x/x.go", imp("fmt"))
	write(t, d, "boot/a.go", imp(mp+"/loader"))
	err := Boundary(d, []string{"plugins/b"})
	if err == nil || !strings.Contains(err.Error(), "\nplugins/b/plugin.go:4: imports "+mp+"/plugins/a: a plugin imports") || strings.Contains(err.Error(), "boot/a.go") {
		t.Errorf("the boundary of plugins/b: %v", err)
	}
	if err := Boundary(d, []string{"plugins/b/internal"}); err != nil {
		t.Errorf("a clean directory: %v", err)
	}
	if err := Boundary(t.TempDir(), []string{"."}); err == nil {
		t.Error("a tree with no register passes")
	}
}

func TestImportsServerClosure(t *testing.T) {
	d := t.TempDir()
	write(t, d, "cmd/aiops/main.go", "package main\n")
	ok := func(string, string) ([]string, error) { return []string{"fmt", mp + "/boot"}, nil }
	if err := Imports(d, testRegister, ok); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{mp + "/sdk/def/clock/v0/fake", mp + "/sdk/testkit/kerneltest"} {
		leaky := func(string, string) ([]string, error) { return []string{"fmt", leak}, nil }
		if err := Imports(d, testRegister, leaky); err == nil || !strings.Contains(err.Error(), "cmd/aiops: dependency closure contains "+leak) {
			t.Errorf("leak %s: %v", leak, err)
		}
	}
	// aiops-contrib is a server binary too, from S6a.
	write(t, d, "cmd/aiops-contrib/main.go", "package main\n")
	for leak, want := range map[string]string{mp + "/sdk/testkit/kerneltest": "no fake or sdk/testkit package in a server binary", mp + "/internal/packsuite": "no part of the toolbox in a server binary",
		"golang.org/x/mod/zip": "no package of golang.org/x/mod in a server binary", mp + "/sdk/remotehost": "no package of sdk/remotehost in a server binary", mp + "/test/dist": "no package under test/ or examples/ in a server binary"} {
		err := Imports(d, testRegister, func(_, pkg string) ([]string, error) {
			return map[string][]string{"./cmd/aiops-contrib": {"fmt", leak}}[pkg], nil
		})
		if err == nil || !strings.Contains(err.Error(), "cmd/aiops-contrib: dependency closure contains "+leak+": "+want) {
			t.Errorf("cmd/aiops-contrib links %s: %v, want %q", leak, err, want)
		}
	}
	failing := func(string, string) ([]string, error) { return nil, errors.New("boom") }
	if err := Imports(d, testRegister, failing); err == nil {
		t.Error("list failure ignored")
	}
}

// The link guard of ADR-060 decision 28 (ADR-059 decision 9): no package under test/ or
// examples/ is in the closure of cmd/aiops or cmd/aiopsctl. aiopsctl carries the fakes
// by design, so the fake rule is cmd/aiops's alone.
func TestImportsServerClosureLinksNoTestOrExample(t *testing.T) {
	d := t.TempDir()
	write(t, d, "cmd/aiops/main.go", "package main\n")
	write(t, d, "cmd/aiopsctl/main.go", "package main\n")
	closure := func(deps map[string][]string) ListDeps {
		return func(_, pkg string) ([]string, error) { return deps[pkg], nil }
	}
	fake := mp + "/sdk/def/clock/v0/fake"
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiopsctl": {"fmt", fake}})); err != nil {
		t.Fatalf("a fake in aiopsctl: %v", err)
	}
	for _, bin := range []string{"aiops", "aiopsctl"} {
		for _, leak := range []string{mp + "/test/dist", mp + "/test/trusted", mp + "/examples/echoer"} {
			err := Imports(d, testRegister, closure(map[string][]string{"./cmd/" + bin: {"fmt", leak}}))
			if err == nil || !strings.Contains(err.Error(), "cmd/"+bin+": dependency closure contains "+leak+": no package under test/ or examples/") {
				t.Errorf("%s links %s: %v", bin, leak, err)
			}
		}
	}
	// A path that only starts like one of the two directories is neither.
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiops": {mp + "/testkitx", mp + "/examplesx"}})); err != nil {
		t.Errorf("a look-alike path: %v", err)
	}
}

// The toolbox that aiopsctl alone carries (ADR-061 decision 21): plugingen, the import
// analyzer and plugin vet, the templates and the embedded suites, the builder and the
// launcher of aiopsctl that hands them to boot enter no server binary, nor does what the
// builder links, x/tools and the licence classifier (ADR-044, Consequences).
func TestImportsServerClosureLinksNoToolbox(t *testing.T) {
	d := t.TempDir()
	write(t, d, "cmd/aiops/main.go", "package main\n")
	write(t, d, "cmd/aiopsctl/main.go", "package main\n")
	closure := func(deps map[string][]string) ListDeps {
		return func(_, pkg string) ([]string, error) { return deps[pkg], nil }
	}
	tools := []string{mp + "/internal/plugingen", mp + "/internal/vet", mp + "/internal/authoring", mp + "/templates", mp + "/internal/builder",
		mp + "/internal/aiopsctl", "golang.org/x/tools/go/ssa", "github.com/google/licenseclassifier/v2", "github.com/sergi/go-diff/diffmatchpatch"}
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiopsctl": tools})); err != nil {
		t.Fatalf("the toolbox in aiopsctl: %v", err)
	}
	for _, leak := range tools {
		err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiops": {"fmt", leak}}))
		if err == nil || !strings.Contains(err.Error(), "cmd/aiops: dependency closure contains "+leak+": no part of the toolbox in a server binary") {
			t.Errorf("aiops links %s: %v", leak, err)
		}
	}
	// The printer of the classifier is no part of it: the client of the Kubernetes API links it too.
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiops": {mp + "/internal/vetx", mp + "/templatesx", "github.com/davecgh/go-spew/spew"}})); err != nil {
		t.Errorf("a look-alike path, or go-spew: %v", err)
	}
}

// internal/container, which runs the container runtime, is a part of the toolbox: no
// server process builds an image, starts or stops a unit or changes a network (ADR-047
// decision 38).
func TestImportsServerClosureLinksNoContainer(t *testing.T) {
	d := t.TempDir()
	write(t, d, "cmd/aiops/main.go", "package main\n")
	write(t, d, "cmd/aiopsctl/main.go", "package main\n")
	deps := func(m map[string][]string) ListDeps {
		return func(_, pkg string) ([]string, error) { return m[pkg], nil }
	}
	if err := Imports(d, testRegister, deps(map[string][]string{"./cmd/aiopsctl": {mp + "/internal/container"}})); err != nil {
		t.Fatalf("internal/container in aiopsctl: %v", err)
	}
	err := Imports(d, testRegister, deps(map[string][]string{"./cmd/aiops": {"fmt", mp + "/internal/container"}}))
	if err == nil || !strings.Contains(err.Error(), "cmd/aiops: dependency closure contains "+mp+"/internal/container: no part of the toolbox in a server binary") {
		t.Errorf("aiops links internal/container: %v", err)
	}
}

// The module zip of golang.org/x/mod is the toolbox's (ADR-044, Consequences; the
// owner's decision of 2026-11-24): aiopsctl links it, and cmd/aiops links no package of
// the module but semver and sumdb/note, which sigstore-go links into both binaries.
func TestImportsServerClosureLinksNoModuleZip(t *testing.T) {
	d := t.TempDir()
	write(t, d, "cmd/aiops/main.go", "package main\n")
	write(t, d, "cmd/aiopsctl/main.go", "package main\n")
	closure := func(deps map[string][]string) ListDeps {
		return func(_, pkg string) ([]string, error) { return deps[pkg], nil }
	}
	zip := []string{"golang.org/x/mod/zip", "golang.org/x/mod/modfile", "golang.org/x/mod/module", "golang.org/x/mod/sumdb/dirhash", "golang.org/x/mod/internal/lazyregexp"}
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiopsctl": zip})); err != nil {
		t.Fatalf("the module zip in aiopsctl: %v", err)
	}
	for _, leak := range zip {
		err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiops": {"fmt", leak}}))
		if err == nil || !strings.Contains(err.Error(), "cmd/aiops: dependency closure contains "+leak+": no package of golang.org/x/mod in a server binary") {
			t.Errorf("aiops links %s: %v", leak, err)
		}
	}
	sigstore := []string{"golang.org/x/mod/semver", "golang.org/x/mod/sumdb/note", "golang.org/x/modx"}
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiops": sigstore})); err != nil {
		t.Errorf("the packages that sigstore-go links, and a look-alike path: %v", err)
	}
}

// No package of sdk/remotehost is in the closure of cmd/aiops or cmd/aiopsctl: the
// plugin-side host is linked by the main package of a remote plugin alone (ADR-054
// decision 57; ADR-044 decision 37).
func TestImportsServerClosureLinksNoRemoteHost(t *testing.T) {
	d := t.TempDir()
	write(t, d, "cmd/aiops/main.go", "package main\n")
	write(t, d, "cmd/aiopsctl/main.go", "package main\n")
	closure := func(deps map[string][]string) ListDeps {
		return func(_, pkg string) ([]string, error) { return deps[pkg], nil }
	}
	for _, bin := range []string{"aiops", "aiopsctl"} {
		for _, leak := range []string{mp + "/sdk/remotehost", mp + "/sdk/remotehost/internal/x"} {
			err := Imports(d, testRegister, closure(map[string][]string{"./cmd/" + bin: {"fmt", leak}}))
			if err == nil || !strings.Contains(err.Error(), "cmd/"+bin+": dependency closure contains "+leak+": no package of sdk/remotehost") {
				t.Errorf("%s links %s: %v", bin, leak, err)
			}
		}
	}
	if err := Imports(d, testRegister, closure(map[string][]string{"./cmd/aiops": {mp + "/sdk/remotehostx"}})); err != nil {
		t.Errorf("a look-alike path: %v", err)
	}
}

func TestImportsParseError(t *testing.T) {
	d := t.TempDir()
	write(t, d, "boot/a.go", "package")
	if Imports(d, testRegister, noList) == nil {
		t.Fatal("parse error ignored")
	}
}

func TestGoListDeps(t *testing.T) {
	d := t.TempDir()
	write(t, d, "go.mod", "module m\n\ngo 1.26.0\n")
	write(t, d, "a/a.go", "package a\n\nimport _ \"fmt\"\n")
	deps, err := GoListDeps(d, "./a")
	if err != nil || len(deps) == 0 {
		t.Fatalf("%v %v", deps, err)
	}
	if _, err := GoListDeps(d, "./missing"); err == nil {
		t.Fatal("missing package accepted")
	}
}

func TestPluginVet(t *testing.T) {
	const kimp = "import \"" + mp + "/sdk/kernel\"\n"
	const pimp = "import \"" + mp + "/sdk/plugin\"\n"
	pk := func(imports, body string) string { return "package p\n" + imports + body }
	for _, tc := range []struct {
		name, file, src string
		want            string
	}{
		{"clean plugin", "plugins/a/plugin.go", pk(kimp+"import (\"errors\"; \"fmt\")\n", "var Plugin = kernel.Define(kernel.Plugin{})\nvar ErrX = errors.New(\"x\")\nvar ErrY = fmt.Errorf(\"y\")\nvar _ I = (*T)(nil)\nconst c = 1\ntype I interface{}\ntype T struct{}\nvar key = kernel.NewKey[int](\"k\")\n"), ""},
		{"def constructor", "plugins/a/plugin.go", pk("import def \""+mp+"/sdk/def/clock/v0\"\n", "var h = def.NewHook()\n"), ""},
		{"plugin.Define", "plugins/a/plugin.go", pk(pimp, "var Plugin = plugin.Define(plugin.Spec[Config]{ID: \"a/b\"})\ntype Config struct{}\n"), ""},
		{"plugin.Define instantiated", "plugins/a/plugin.go", pk(pimp, "var Plugin = plugin.Define[Config](plugin.Spec[Config]{})\ntype Config struct{}\n"), ""},
		{"plugin.Define renamed import", "plugins/a/plugin.go", pk("import sdk \""+mp+"/sdk/plugin\"\n", "var Plugin = sdk.Define(sdk.Spec[struct{}]{})\n"), ""},
		{"other sdk/plugin call", "plugins/a/plugin.go", pk(pimp, "var info, _ = plugin.Describe[struct{}]()\n"), "package-level var info is mutable state"},
		{"standard library plugin package", "plugins/a/plugin.go", pk("import \"plugin\"\n", "var p, _ = plugin.Open(\"x\")\n"), "package-level var p is mutable state"},
		{"standard library plugin.Define is not ours", "plugins/a/plugin.go", pk("import \"plugin\"\n", "var p = plugin.Define()\n"), "package-level var p is mutable state"},
		{"init", "plugins/a/plugin.go", pk("", "func init() {}\n"), "plugin.go:2: init function"},
		{"method named init", "plugins/a/plugin.go", pk("", "type T struct{}\nfunc (T) init() {}\n"), ""},
		{"mutable var", "plugins/a/plugin.go", pk("", "var counter int\n"), "package-level var counter is mutable state"},
		{"mutable var map", "plugins/a/plugin.go", pk("", "var m = map[string]int{}\n"), "mutable state"},
		{"other call var", "plugins/a/plugin.go", pk("import \"strings\"\n", "var r = strings.NewReader(\"\")\n"), "mutable state"},
		{"local var fine", "plugins/a/plugin.go", pk("", "func f() { var x int; _ = x }\n"), ""},
		{"allow-var doc", "plugins/a/plugin.go", pk("", "//kernelcheck:allow-var set once at start\nvar counter int\n"), ""},
		{"allow-var group", "plugins/a/plugin.go", pk("", "var (\n\t// kernelcheck:allow-var guarded by mu\n\tcounter int\n\tother int\n)\n"), "package-level var other"},
		{"allow-var trailing", "plugins/a/plugin.go", pk("", "var counter int //kernelcheck:allow-var one reader\n"), ""},
		{"allow-var no reason", "plugins/a/plugin.go", pk("", "//kernelcheck:allow-var\nvar counter int\n"), "needs a reason"},
		{"bare go", "plugins/a/plugin.go", pk("", "func f() { go f() }\n"), "bare go statement"},
		{"allow-go in plugin does not exempt", "plugins/a/plugin.go", pk("", "func f() {\n\t//kernelcheck:allow-go signal\n\tgo f()\n}\n"), "bare go statement"},
		{"sleep", "loader/a.go", pk("import \"time\"\n", "func f() { time.Sleep(1) }\n"), "time.Sleep is forbidden"},
		{"aliased sleep", "loader/a.go", pk("import t \"time\"\n", "func f() { t.Sleep(1) }\n"), "t.Sleep is forbidden"},
		{"other pkg named time", "loader/a.go", pk("import time \"example.com/time\"\n", "func f() { time.Sleep(1) }\n"), ""},
		{"time after fine", "loader/a.go", pk("import \"time\"\n", "func f() { _ = time.Now(); _ = time.After(1) }\n"), ""},
		{"signal.Notify", "plugins/a/plugin.go", pk("import \"os/signal\"\n", "func f() { signal.Notify(nil) }\n"), "signal.Notify"},
		{"signal.NotifyContext", "plugins/a/plugin.go", pk("import \"os/signal\"\n", "func f() { signal.NotifyContext(nil) }\n"), "signal.NotifyContext"},
		{"setenv", "plugins/a/plugin.go", pk("import \"os\"\n", "func f() { os.Setenv(\"a\", \"b\") }\n"), "os.Setenv"},
		{"getenv fine", "plugins/a/plugin.go", pk("import \"os\"\n", "func f() { os.Getenv(\"a\") }\n"), ""},
		{"exit", "plugins/a/plugin.go", pk("import \"os\"\n", "func f() { os.Exit(1) }\n"), "os.Exit"},
		{"log.Fatal", "plugins/a/plugin.go", pk("import \"log\"\n", "func f() { log.Fatalf(\"x\") }\n"), "log.Fatalf"},
		{"log.Print fine", "plugins/a/plugin.go", pk("import \"log\"\n", "func f() { log.Printf(\"x\") }\n"), ""},
		{"panic fine", "plugins/a/plugin.go", pk("", "func f() { panic(1) }\n"), ""},
		{"default mux", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { _ = http.DefaultServeMux }\n"), "http.DefaultServeMux"},
		{"http.Handle", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { http.Handle(\"/\", nil) }\n"), "http.Handle"},
		{"http.HandleFunc", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { http.HandleFunc(\"/\", nil) }\n"), "http.HandleFunc"},
		{"own mux fine", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { m := http.NewServeMux(); m.Handle(\"/\", nil) }\n"), ""},
		{"prometheus default", "plugins/a/plugin.go", pk("import \"github.com/prometheus/client_golang/prometheus\"\n", "func f() { prometheus.MustRegister(nil) }\n"), "prometheus.MustRegister"},
		{"prometheus default registerer", "plugins/a/plugin.go", pk("import \"github.com/prometheus/client_golang/prometheus\"\n", "func f() { _ = prometheus.DefaultRegisterer }\n"), "DefaultRegisterer"},
		{"prometheus own registry", "plugins/a/plugin.go", pk("import \"github.com/prometheus/client_golang/prometheus\"\n", "func f() { _ = prometheus.NewRegistry() }\n"), ""},
		{"promauto default", "plugins/a/plugin.go", pk("import \"github.com/prometheus/client_golang/prometheus/promauto\"\n", "func f() { promauto.NewCounter(nil) }\n"), "promauto.NewCounter"},
		{"promauto with", "plugins/a/plugin.go", pk("import \"github.com/prometheus/client_golang/prometheus/promauto\"\n", "func f() { promauto.With(nil) }\n"), ""},
		{"test file ignored", "plugins/a/plugin_test.go", pk("", "func init() { go func() {}() }\n"), ""},
		{"boot bare go", "boot/a.go", pk("", "func f() { go f() }\n"), "boot needs a //kernelcheck:allow-go"},
		{"boot allow-go above", "boot/a.go", pk("", "func f() {\n\t//kernelcheck:allow-go signal goroutine, ends with the context\n\tgo f()\n}\n"), ""},
		{"boot allow-go same line", "boot/a.go", pk("", "func f() {\n\tgo f() //kernelcheck:allow-go signal goroutine\n}\n"), ""},
		{"boot allow-go no reason", "boot/a.go", pk("", "func f() {\n\t//kernelcheck:allow-go\n\tgo f()\n}\n"), "boot needs a //kernelcheck:allow-go"},
		{"boot allow-go far away", "boot/a.go", pk("", "func f() {\n\t//kernelcheck:allow-go why\n\n\tgo f()\n}\n"), "boot needs"},
		{"boot signal.Notify", "boot/a.go", pk("import \"os/signal\"\n", "func f() { signal.Notify(nil) }\n"), "signal.Notify"},
		{"boot init", "boot/a.go", pk("", "func init() {}\n"), "init function"},
		{"time.AfterFunc", "plugins/a/plugin.go", pk("import \"time\"\n", "func f() { time.AfterFunc(1, f) }\n"), "time.AfterFunc starts an untracked goroutine"},
		{"context.AfterFunc", "loader/a.go", pk("import \"context\"\n", "func f() { context.AfterFunc(nil, f) }\n"), "context.AfterFunc starts an untracked goroutine"},
		{"boot time.AfterFunc", "boot/a.go", pk("import \"time\"\n", "func f() { time.AfterFunc(1, f) }\n"), "boot/a.go:3: time.AfterFunc starts an untracked goroutine; boot needs a //kernelcheck:allow-go"},
		{"boot time.AfterFunc with allow-go", "boot/a.go", pk("import \"time\"\n", "func f() {\n\t//kernelcheck:allow-go the clock's timer, stopped by its caller\n\ttime.AfterFunc(1, f)\n}\n"), ""},
		{"blank pprof", "plugins/a/plugin.go", pk("import _ \"net/http/pprof\"\n", ""), "plugin.go:2: import of net/http/pprof registers handlers on http.DefaultServeMux"},
		{"named pprof", "loader/a.go", pk("import pp \"net/http/pprof\"\n", "var _ = pp.Index\n"), "import of net/http/pprof registers"},
		{"blank expvar", "boot/a.go", pk("import _ \"expvar\"\n", ""), "boot/a.go:2: import of expvar registers handlers on http.DefaultServeMux"},
		{"runtime/pprof fine", "plugins/a/plugin.go", pk("import _ \"runtime/pprof\"\n", ""), ""},
		{"WaitGroup.Go", "plugins/a/plugin.go", pk("import \"sync\"\n", "type T struct{ wg sync.WaitGroup }\nfunc (t *T) f() { t.wg.Go(t.f) }\n"), "plugin.go:4: (*sync.WaitGroup).Go starts an untracked goroutine"},
		{"embedded WaitGroup.Go", "plugins/a/internal/x/x.go", pk("import \"sync\"\n", "type T struct{ sync.WaitGroup }\nfunc f(t *T) { g := t.Go; g(nil) }\n"), "(*sync.WaitGroup).Go starts"},
		{"WaitGroup wait fine", "plugins/a/plugin.go", pk("import \"sync\"\n", "func f() { var wg sync.WaitGroup; wg.Add(1); wg.Done(); wg.Wait() }\n"), ""},
		{"kernel Go fine", "plugins/a/plugin.go", pk(kimp, "func f(c *kernel.Context) { c.Go(\"x\", nil) }\n"), ""},
		{"kernel.WithCommit", "plugins/a/plugin.go", pk(kimp, "func f(p kernel.Plugin) kernel.Plugin { return kernel.WithCommit(p, nil) }\n"), "plugin.go:3: kernel.WithCommit is forbidden"},
		{"kernel.WithCommit renamed import", "loader/a.go", pk("import k \""+mp+"/sdk/kernel\"\n", "var w = k.WithCommit\n"), "k.WithCommit is forbidden"},
		{"ListenAndServe nil", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { http.ListenAndServe(\":0\", nil) }\n"), "http.ListenAndServe with a nil handler serves http.DefaultServeMux"},
		{"ListenAndServeTLS nil", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { http.ListenAndServeTLS(\":0\", \"c\", \"k\", nil) }\n"), "http.ListenAndServeTLS with a nil handler"},
		{"Serve nil", "plugins/a/plugin.go", pk("import h \"net/http\"\n", "func f() { h.Serve(nil, nil) }\n"), "h.Serve with a nil handler"},
		{"ServeTLS nil", "boot/a.go", pk("import \"net/http\"\n", "func f() { http.ServeTLS(nil, nil, \"c\", \"k\") }\n"), "http.ServeTLS with a nil handler"},
		{"fcgi nil", "plugins/a/plugin.go", pk("import \"net/http/fcgi\"\n", "func f() { fcgi.Serve(nil, nil) }\n"), "fcgi.Serve with a nil handler"},
		{"serve own mux fine", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { http.Serve(nil, http.NewServeMux()); http.ServeTLS(nil, http.NewServeMux(), \"\", \"\") }\n"), ""},
		{"ListenAndServe own mux listens", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { http.ListenAndServe(\":0\", http.NewServeMux()) }\n"), "plugin.go:3: http.ListenAndServe opens a listener"},
		{"Server without handler", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { _ = &http.Server{Addr: \":0\"} }\n"), "http.Server without a Handler serves http.DefaultServeMux"},
		{"Server nil handler", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { _ = http.Server{Handler: nil} }\n"), "http.Server without a Handler"},
		{"Server with handler fine", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { _ = &http.Server{Addr: \":0\", Handler: http.NewServeMux()} }\n"), ""},
		{"new Server", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() error { srv := new(http.Server); srv.Addr = \":0\"; return srv.ListenAndServe() }\n"), "plugin.go:3: new(http.Server) has no Handler"},
		{"zero Server var", "plugins/a/plugin.go", pk("import h \"net/http\"\n", "func f() error { var srv h.Server; return srv.ListenAndServe() }\n"), "plugin.go:3: a h.Server declared without a value has no Handler"},
		{"Server var with a literal fine", "plugins/a/plugin.go", pk("import \"net/http\"\n", "func f() { var srv = http.Server{Handler: http.NewServeMux()}; _ = &srv }\n"), ""},
		{"boot WaitGroup.Go", "boot/a.go", pk("import \"sync\"\n", "func f(wg *sync.WaitGroup) { wg.Go(func() {}) }\n"), "boot/a.go:3: (*sync.WaitGroup).Go starts an untracked goroutine; boot needs a //kernelcheck:allow-go"},
		{"boot context.AfterFunc", "boot/a.go", pk("import \"context\"\n", "func f(ctx context.Context) { context.AfterFunc(ctx, func() {}) }\n"), "boot/a.go:3: context.AfterFunc starts an untracked goroutine; boot needs a //kernelcheck:allow-go"},
		{"boot starters with allow-go", "boot/a.go", pk("import (\"context\"; \"sync\")\n", "func f(ctx context.Context, wg *sync.WaitGroup) {\n\t//kernelcheck:allow-go joined by Close\n\twg.Go(func() {})\n\tcontext.AfterFunc(ctx, func() {}) //kernelcheck:allow-go stops with ctx\n}\n"), ""},
		{"dot import exit", "plugins/a/plugin.go", pk("import . \"os\"\n", "func f() { Exit(1) }\n"), "plugin.go:2: dot import of os"},
		{"dot import signal in boot", "boot/a.go", pk("import . \"os/signal\"\n", "func f() { Notify(nil) }\n"), "dot import of os/signal"},
		// A package under a directory named .claude is built once a file imports it.
		{"init under a nested .claude", "plugins/a/internal/.claude/x/x.go", pk("", "func init() {}\n"), "x.go:2: init function"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			write(t, d, tc.file, tc.src)
			err := PluginVet(io.Discard, []string{filepath.Join(d, strings.SplitN(tc.file, "/", 2)[0])})
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// The S0 probes were the one code of a plugin that plugin vet did not read.
func TestPluginVetSkipsNoDirectory(t *testing.T) {
	for _, dir := range []string{"s0probe", "s0workers"} {
		d := t.TempDir()
		write(t, d, "plugins/jobs-river/internal/"+dir+"/w.go", "package p\nvar n int\n")
		if err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")}); err == nil || !strings.Contains(err.Error(), "mutable state") {
			t.Errorf("%s: %v, want its mutable state refused", dir, err)
		}
	}
}

// Plugin vet refuses every call that opens a listener or binds a socket, except those
// that the one list allows a plugin id under the owner aiops (ADR-062 decisions 13
// and 18). The id is that of the plugin.yaml of the plugin that holds the file.
func TestPluginVetListeners(t *testing.T) {
	manifest := func(id string) string { return "manifestVersion: \"1.0\"\nid: " + id + "\nversion: 0.1.0\n" }
	for _, tc := range []struct {
		name   string
		id     string // the id of plugins/a/plugin.yaml; "" writes none
		file   string
		src    string
		want   string
		wantNo bool // no violation
	}{
		{"net.Listen", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.Listen(\"tcp\", \":0\") }\n", "a.go:3: net.Listen opens a listener", false},
		{"net.ListenPacket", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenPacket(\"udp\", \":0\") }\n", "net.ListenPacket opens a listener", false},
		{"net.ListenTCP", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenTCP(\"tcp\", nil) }\n", "net.ListenTCP opens", false},
		{"net.ListenUDP", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenUDP(\"udp\", nil) }\n", "net.ListenUDP opens", false},
		{"net.ListenIP", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenIP(\"ip4:1\", nil) }\n", "net.ListenIP opens", false},
		{"net.ListenUnixgram", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenUnixgram(\"unixgram\", nil) }\n", "net.ListenUnixgram opens", false},
		{"net.ListenMulticastUDP", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenMulticastUDP(\"udp\", nil, nil) }\n", "net.ListenMulticastUDP opens", false},
		{"net.FileListener", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.FileListener(nil) }\n", "net.FileListener opens", false},
		{"net.FilePacketConn", "aiops/a", "plugins/a/a.go", "import \"net\"\nfunc f() { net.FilePacketConn(nil) }\n", "net.FilePacketConn opens", false},
		{"net.Listen as a value", "aiops/a", "plugins/a/a.go", "import n \"net\"\nvar _ = n.Listen\n", "n.Listen opens a listener", false},
		{"tls.Listen", "aiops/a", "plugins/a/a.go", "import \"crypto/tls\"\nfunc f() { tls.Listen(\"tcp\", \":0\", nil) }\n", "tls.Listen opens a listener", false},
		{"http.ListenAndServeTLS", "aiops/a", "plugins/a/a.go", "import \"net/http\"\nfunc f() { http.ListenAndServeTLS(\":0\", \"c\", \"k\", http.NewServeMux()) }\n", "http.ListenAndServeTLS opens a listener", false},
		{"Server.ListenAndServe", "aiops/a", "plugins/a/a.go", "import \"net/http\"\nfunc f(s *http.Server) { s.ListenAndServe() }\n", "a.go:3: (*net/http.Server).ListenAndServe opens a listener", false},
		{"Server.ListenAndServeTLS", "aiops/a", "plugins/a/a.go", "import \"net/http\"\nfunc f(s http.Server) { s.ListenAndServeTLS(\"c\", \"k\") }\n", "(*net/http.Server).ListenAndServeTLS opens", false},
		{"httptest.NewServer outside a test", "aiops/a", "plugins/a/a.go", "import \"net/http/httptest\"\nfunc f() { httptest.NewServer(nil) }\n", "httptest.NewServer opens a listener", false},
		{"httptest.NewTLSServer", "aiops/a", "plugins/a/a.go", "import \"net/http/httptest\"\nfunc f() { httptest.NewTLSServer(nil) }\n", "httptest.NewTLSServer opens", false},
		{"httptest.NewUnstartedServer", "aiops/a", "plugins/a/a.go", "import \"net/http/httptest\"\nfunc f() { httptest.NewUnstartedServer(nil) }\n", "httptest.NewUnstartedServer opens", false},
		{"httptest Server.Start", "aiops/a", "plugins/a/a.go", "import \"net/http/httptest\"\nfunc f(s *httptest.Server) { s.Start() }\n", "(*net/http/httptest.Server).Start opens", false},
		{"httptest Server.StartTLS", "aiops/a", "plugins/a/a.go", "import \"net/http/httptest\"\nfunc f(s *httptest.Server) { s.StartTLS() }\n", "(*net/http/httptest.Server).StartTLS opens", false},
		{"httptest in a test file is not read", "aiops/a", "plugins/a/a_test.go", "import \"net/http/httptest\"\nfunc f() { httptest.NewServer(nil).Start() }\n", "", true},
		{"syscall.Listen", "aiops/a", "plugins/a/a.go", "import \"syscall\"\nfunc f() { syscall.Listen(0, 1) }\n", "syscall.Listen opens a listener", false},
		{"syscall.Bind", "aiops/a", "plugins/a/a.go", "import \"syscall\"\nfunc f() { syscall.Bind(0, nil) }\n", "syscall.Bind opens a listener", false},
		{"unix.Listen", "aiops/a", "plugins/a/a.go", "import \"golang.org/x/sys/unix\"\nfunc f() { unix.Listen(0, 1) }\n", "unix.Listen opens a listener", false},
		{"unix.Bind", "aiops/a", "plugins/a/a.go", "import \"golang.org/x/sys/unix\"\nfunc f() { unix.Bind(0, nil) }\n", "unix.Bind opens a listener", false},
		{"ListenConfig.Listen", "aiops/a", "plugins/a/a.go", "import (\"context\"; \"net\")\nfunc f(ctx context.Context) { var lc net.ListenConfig; lc.Listen(ctx, \"tcp\", \":0\") }\n", "(*net.ListenConfig).Listen opens a listener", false},
		{"ListenConfig.ListenPacket", "aiops/a", "plugins/a/a.go", "import (\"context\"; \"net\")\nfunc f(ctx context.Context) { lc := &net.ListenConfig{}; lc.ListenPacket(ctx, \"udp\", \":0\") }\n", "(*net.ListenConfig).ListenPacket opens", false},
		{"ListenConfig through an interface", "aiops/a", "plugins/a/a.go", "import (\"context\"; \"net\")\ntype listener interface{ Listen(context.Context, string, string) (net.Listener, error) }\nfunc f(ctx context.Context) { var lc listener = &net.ListenConfig{}; lc.Listen(ctx, \"tcp\", \":0\") }\n", "a.go:4: (*net.ListenConfig).Listen opens a listener", false},
		{"ListenConfig through a type parameter", "aiops/a", "plugins/a/a.go", "import (\"context\"; \"net\")\nfunc g[L interface{ Listen(context.Context, string, string) (net.Listener, error) }](ctx context.Context, l L) { l.Listen(ctx, \"tcp\", \":0\") }\nfunc f(ctx context.Context) { g(ctx, &net.ListenConfig{}) }\n", "a.go:3: (*net.ListenConfig).Listen opens a listener", false},
		{"Server through an interface", "aiops/a", "plugins/a/a.go", "import \"net/http\"\nfunc f() { var s interface{ ListenAndServe() error } = &http.Server{Handler: http.NewServeMux()}; s.ListenAndServe() }\n", "a.go:3: (*net/http.Server).ListenAndServe opens a listener", false},
		{"Server through any", "aiops/a", "plugins/a/a.go", "func f(x any) { x.(interface{ ListenAndServeTLS(string, string) error }).ListenAndServeTLS(\"c\", \"k\") }\n", "(*net/http.Server).ListenAndServeTLS opens a listener", false},
		{"httptest Server through an interface", "aiops/a", "plugins/a/a.go", "func f(s interface{ StartTLS() }) { s.StartTLS() }\n", "(*net/http/httptest.Server).StartTLS opens a listener", false},
		{"an interface no listener has", "aiops/a", "plugins/a/a.go", "type T interface{ Listen() error; Start(int) }\nfunc f(t T) { t.Listen(); t.Start(1) }\n", "", true},
		{"syscall.RawSyscall", "aiops/a", "plugins/a/a.go", "import \"syscall\"\nfunc f() { syscall.RawSyscall(syscall.SYS_BIND, 0, 0, 0); syscall.RawSyscall(syscall.SYS_LISTEN, 0, 1, 0) }\n", "a.go:3: syscall.RawSyscall opens a listener", false},
		{"syscall.Syscall6", "aiops/a", "plugins/a/a.go", "import \"syscall\"\nfunc f() { syscall.Syscall6(49, 0, 0, 0, 0, 0, 0) }\n", "syscall.Syscall6 opens a listener", false},
		{"unix.Syscall", "aiops/a", "plugins/a/a.go", "import \"golang.org/x/sys/unix\"\nfunc f() { unix.Syscall(unix.SYS_LISTEN, 0, 1, 0) }\n", "unix.Syscall opens a listener", false},
		{"unix.RawSyscall6", "aiops/a", "plugins/a/a.go", "import \"golang.org/x/sys/unix\"\nfunc f() { unix.RawSyscall6(0, 0, 0, 0, 0, 0, 0) }\n", "unix.RawSyscall6 opens a listener", false},
		{"net.Listen admitted for http-server", "aiops/http-server", "plugins/a/a.go", "import \"net\"\nfunc f() { net.Listen(\"tcp\", \"a\") }\n", "", true},
		{"net.Listen admitted in a package below http-server", "aiops/http-server", "plugins/a/internal/x/x.go", "import \"net\"\nfunc f() { net.Listen(\"tcp\", \"a\") }\n", "", true},
		{"http-server may not call net.ListenUnix", "aiops/http-server", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenUnix(\"unix\", nil) }\n", "net.ListenUnix opens a listener", false},
		{"net.Listen refused for a third party", "acme/http-server", "plugins/a/a.go", "import \"net\"\nfunc f() { net.Listen(\"tcp\", \"a\") }\n", "net.Listen opens a listener", false},
		{"ListenUnix refused for an id of aiops", "aiops/reload-socket", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenUnix(\"unix\", nil) }\n", "a.go:3: net.ListenUnix opens a listener", false},
		{"ListenUnix refused with no manifest", "", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenUnix(\"unix\", nil) }\n", "net.ListenUnix opens a listener", false},
		{"ListenUnix refused in boot", "", "boot/a.go", "import \"net\"\nfunc f() { net.ListenUnix(\"unix\", nil) }\n", "boot/a.go:3: net.ListenUnix opens a listener", false},
		{"the dial exception admits no listener", "aiops/operations", "plugins/a/a.go", "import \"net\"\nfunc f() { net.ListenUnix(\"unix\", nil) }\n", "net.ListenUnix opens a listener", false},
		{"a method of another type", "aiops/a", "plugins/a/a.go", "type T struct{}\nfunc (T) Listen() {}\nfunc (T) Start() {}\nfunc f(t T) { t.Listen(); t.Start() }\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if tc.id != "" {
				write(t, d, "plugins/a/plugin.yaml", manifest(tc.id))
			}
			write(t, d, tc.file, "package a\n"+tc.src)
			err := PluginVet(io.Discard, []string{filepath.Join(d, strings.SplitN(tc.file, "/", 2)[0])})
			switch {
			case tc.wantNo && err != nil:
				t.Fatal(err)
			case !tc.wantNo && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "ADR-062 decision 13")):
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// The id is read from the manifest at the root of the plugin that holds the file: the
// directory given to vet when it holds a plugin.yaml, otherwise the directory under it
// that holds the file. A plugin.yaml further down names no plugin, so no directory of a
// plugin can claim the allowance of another id (ADR-062 decision 13).
func TestPluginVetReadsTheIDAtThePluginRoot(t *testing.T) {
	manifest := func(id string) string { return "manifestVersion: \"1.0\"\nid: " + id + "\nversion: 0.1.0\n" }
	listen := "import \"net\"\nfunc f() { net.Listen(\"tcp\", \"a\") }\n"
	d := t.TempDir()
	write(t, d, "plugins/foo/plugin.yaml", manifest("acme/foo"))
	write(t, d, "plugins/foo/internal/x/plugin.yaml", manifest("aiops/http-server"))
	write(t, d, "plugins/foo/internal/x/x.go", "package x\n"+listen)
	write(t, d, "plugins/bar/internal/y/plugin.yaml", manifest("aiops/http-server"))
	write(t, d, "plugins/bar/internal/y/y.go", "package y\n"+listen)
	err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")})
	for _, want := range []string{
		"plugins/foo/internal/x/x.go:3: net.Listen opens a listener or binds a socket, which the list of plugin vet does not allow acme/foo",
		"plugins/bar/internal/y/y.go:3: net.Listen opens a listener or binds a socket, which the list of plugin vet does not allow a directory with no plugin.yaml",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	// The directory given to vet is the root of the plugin when it holds the manifest.
	one := filepath.Join(t.TempDir(), "http-server")
	write(t, one, "plugin.yaml", manifest("aiops/http-server"))
	write(t, one, "internal/x/x.go", "package x\n"+listen)
	if err := PluginVet(io.Discard, []string{one}); err != nil {
		t.Errorf("the listener of the plugin at the root of vet: %v", err)
	}
}

// The list holds one entry per plugin id, each under the reserved owner aiops:
// net.Listen for http-server (ADR-064 decision 17), no listener on a Unix socket since S6a (ADR-067
// decision 11), and the named exceptions of the dial rule (ADR-062 decisions 13 and 14).
func TestPluginVetListenList(t *testing.T) {
	want := map[string][]string{
		"aiops/http-server":      {"net.Listen"},
		"aiops/dialer-guarded":   {"net.Dialer"},
		"aiops/sql-postgres":     {"github.com/jackc/pgx/v5/pgxpool.NewWithConfig"},
		"aiops/sql-platform":     {"github.com/jackc/pgx/v5/pgxpool.NewWithConfig"},
		"aiops/blob-s3":          {"net.Dialer", "net/http.Client", "net/http.Transport"},
		"aiops/harness-external": {"net.Dialer", "net/http.Client", "net/http.Transport"},
		"aiops/operations":       {"net.Dialer", "net/http.Client", "net/http.DefaultTransport", "net/http.Transport"},
		"aiops/remote":           {"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside.Dial"},
	}
	if !reflect.DeepEqual(listenAllow, want) {
		t.Fatalf("list = %v, want %v", listenAllow, want)
	}
	for id := range listenAllow {
		if !strings.HasPrefix(id, "aiops/") {
			t.Errorf("%s is not under the reserved owner aiops", id)
		}
	}
}

func TestPluginVetCountsExemptions(t *testing.T) {
	d := t.TempDir()
	write(t, d, "plugins/a/plugin.go", "package p\n\n//kernelcheck:allow-var one\nvar a int\n\n//kernelcheck:allow-var two\nvar b int\n")
	r, err := vetFile(filepath.Join(d, "plugins/a/plugin.go"), "plugins/a/plugin.go", false, "")
	if err != nil || len(r.violations) != 0 || len(r.exemptions) != 2 || r.exemptions[0] != "plugins/a/plugin.go:4: allow-var: one" {
		t.Fatalf("%+v %v", r, err)
	}
}

// Every goroutine starter that boot exempts with allow-go is counted, as a bare go is.
func TestPluginVetCountsBootStarters(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "boot/a.go")
	write(t, d, "boot/a.go", "package boot\n\nimport (\"context\"; \"sync\")\n\nfunc f(ctx context.Context, wg *sync.WaitGroup) {\n\twg.Go(func() {}) //kernelcheck:allow-go joined by Close\n\tcontext.AfterFunc(ctx, func() {}) //kernelcheck:allow-go stops with ctx\n}\n")
	r, err := vetFile(p, "boot/a.go", true, "")
	if err != nil || len(r.violations) != 0 || !slices.Equal(r.exemptions, []string{"boot/a.go:7: allow-go: stops with ctx"}) {
		t.Fatalf("file: %+v %v", r, err)
	}
	r, err = vetMethods(map[string]string{p: "boot/a.go"}, stdImporter, true, "")
	if err != nil || len(r.violations) != 0 || !slices.Equal(r.exemptions, []string{"boot/a.go:6: allow-go: joined by Close"}) {
		t.Fatalf("methods: %+v %v", r, err)
	}
}

func TestPluginVetWaitGroupTypeInOtherFile(t *testing.T) {
	d := t.TempDir()
	write(t, d, "plugins/a/internal/x/a.go", "package x\n\nimport \"sync\"\n\ntype runner struct{ wg sync.WaitGroup }\n")
	write(t, d, "plugins/a/internal/x/b.go", "package x\n\nfunc (r *runner) start() { r.wg.Go(r.start) }\n")
	err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")})
	if err == nil || !strings.Contains(err.Error(), "internal/x/b.go:3: (*sync.WaitGroup).Go starts an untracked goroutine") {
		t.Fatalf("got %v", err)
	}
}

// A WaitGroup reached through a type or a function of another package of the plugin is
// found too: the packages of the vetted tree are type-checked from their source.
func TestPluginVetWaitGroupTypeInOtherPackage(t *testing.T) {
	d := t.TempDir()
	write(t, d, "plugins/a/internal/x/x.go", "package x\n\nimport \"sync\"\n\ntype Pool struct{ sync.WaitGroup }\n\nfunc New() *sync.WaitGroup { return new(sync.WaitGroup) }\n")
	write(t, d, "plugins/a/plugin.go", "package a\n\nimport \"github.com/mutex-solutions/aiops-platform/plugins/a/internal/x\"\n\nfunc f() { var p x.Pool; p.Go(f); x.New().Go(f) }\n")
	write(t, d, "plugins/a/other.go", "package a\n\nimport \"github.com/mutex-solutions/aiops-platform/plugins/b\"\n\nfunc g() { b.Run(g) }\n")
	err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")})
	if err == nil || strings.Count(err.Error(), "plugins/a/plugin.go:5: (*sync.WaitGroup).Go starts an untracked goroutine") != 2 {
		t.Fatalf("got %v", err)
	}
}

func TestPluginVetErrors(t *testing.T) {
	d := t.TempDir()
	write(t, d, "plugins/a/plugin.go", "package")
	if PluginVet(io.Discard, []string{filepath.Join(d, "plugins")}) == nil {
		t.Error("parse error ignored")
	}
	if PluginVet(io.Discard, []string{filepath.Join(d, "missing")}) == nil {
		t.Error("missing dir ignored")
	}
}

// The provider of http opens its listeners with net.Listen, in the plugin as it stands, and
// builds its server in a literal with a Handler (ADR-064 decision 17; ADR-059 decision 52).
func TestHTTPServerListenerAdmitted(t *testing.T) {
	d := t.TempDir()
	write(t, d, "plugins/a/plugin.yaml", "manifestVersion: \"1.0\"\nid: aiops/http-server\nversion: 0.1.0\n")
	write(t, d, "plugins/a/internal/core/a.go", "package core\nimport \"net\"\nfunc f() { net.Listen(\"tcp\", \":0\") }\n")
	for _, dir := range []string{filepath.Join(d, "plugins"), filepath.Join("..", "..", "plugins", "http-server")} {
		if err := PluginVet(io.Discard, []string{dir}); err != nil {
			t.Error(err)
		}
	}
}

// The entry of http-server admits net.Listen for it alone, and nothing else for it.
func TestOtherListenerRefused(t *testing.T) {
	const listen = "net.Listen(\"tcp\", \":0\")"
	for _, tc := range []struct{ name, id, call, want string }{
		{"another plugin of the owner", "aiops/chat", listen, "net.Listen opens a listener"},
		{"the name under another owner", "acme/http-server", listen, "net.Listen opens a listener"},
		{"no manifest", "", listen, "net.Listen opens a listener"},
		{"a packet socket", "aiops/http-server", "net.ListenPacket(\"udp\", \":0\")", "net.ListenPacket opens a listener"},
		{"a Unix socket", "aiops/http-server", "net.ListenUnix(\"unix\", nil)", "net.ListenUnix opens a listener"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if tc.id != "" {
				write(t, d, "plugins/a/plugin.yaml", "manifestVersion: \"1.0\"\nid: "+tc.id+"\nversion: 0.1.0\n")
			}
			write(t, d, "plugins/a/internal/core/a.go", "package core\nimport \"net\"\nfunc f() { "+tc.call+" }\n")
			if err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// A kernel root of its own has the bindings that its maker gives it, so plugin code that makes
// one provides any bound key to itself: a caller of identities, or a tenant handle. Boot makes
// the one of the process.
func TestPluginVetRefusesAKernelOfItsOwn(t *testing.T) {
	const src = "package p\nimport k \"" + mp + "/sdk/kernel\"\nfunc f() { r, _ := k.New(k.Config{}); _ = r }\n"
	for dir, want := range map[string]string{"plugins/a/internal/x/x.go": "k.New is forbidden", "loader/x.go": "k.New is forbidden", "boot/x.go": ""} {
		d := t.TempDir()
		write(t, d, dir, src)
		err := PluginVet(io.Discard, []string{filepath.Join(d, strings.SplitN(dir, "/", 2)[0])})
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", dir, err, want)
		}
	}
}

// The Spec of a plugin is one literal that has its Apply. Without that, vet would take the
// literal of a child plugin for the Spec, whose keys it then lists (ADR-065 decision 5).
func TestPluginVetRefusesASpecThatIsFilled(t *testing.T) {
	const head = "package p\nimport (\n\"" + mp + "/sdk/kernel\"\nkv \"" + mp + "/sdk/def/kv/v0\"\n)\n" +
		"func child() kernel.Plugin { return kernel.Plugin{ID: \"acme/child\", Inject: []kernel.Dep{kernel.Need(kv.Key)}} }\n"
	const apply = "func(c *kernel.Context, _ any) error { c.Plugin(kernel.Define(child()), nil); return nil }"
	for name, src := range map[string]string{
		"a variable":        "func New() kernel.Plugin {\nvar p kernel.Plugin\np.ID, p.Apply = \"acme/a\", " + apply + "\nreturn p\n}\n",
		"an empty literal":  "func New() kernel.Plugin {\np := kernel.Plugin{}\np.ID, p.Apply = \"acme/a\", " + apply + "\nreturn p\n}\n",
		"a named result":    "func New() (p kernel.Plugin) {\n\np.ID, p.Apply = \"acme/a\", " + apply + "\nreturn p\n}\n",
		"another's literal": "func New() kernel.Plugin {\np := child()\np.ID, p.Apply = \"acme/a\", " + apply + "\nreturn p\n}\n",
	} {
		d := t.TempDir()
		write(t, d, "go.mod", "module example.com/m\n")
		write(t, d, "plugins/a/plugin.go", head+src)
		write(t, d, "plugins/a/plugin.yaml", "id: acme/a\n")
		const want = "plugin.go:9: the Apply of a plugin is set outside its literal"
		if err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
		if found, err := Module(filepath.Join(d, "plugins", "a"), Std{}); err != nil || !strings.Contains(fmt.Sprint(found), want) {
			t.Errorf("%s: step 3 of plugin check finds %s, %v; want %q", name, found, err, want)
		}
	}
}

// A key that a plugin takes in a When, or in a child plugin, stands in its Spec.Inject too, as
// a Need or a Want, or its manifest would not say what it uses, on which the gate rests
// (ADR-065 decision 5). The keys of durable are the exception, and what the proxy reads in the
// manifest of its row.
func TestPluginVetHoldsAWhenToTheSpec(t *testing.T) {
	const head = "package p\nimport (\n\"" + mp + "/sdk/kernel\"\nkv \"" + mp + "/sdk/def/kv/v0\"\nsd \"" + mp + "/sdk/def/durable/v0\"\nq \"" + mp + "/sdk/def/sql/v0\"\n)\nvar _, _, _ = kv.Key, sd.Key, q.Key\n"
	spec := func(inject string) string {
		return head + "var Plugin = kernel.Define(kernel.Plugin{Inject: []kernel.Dep{" + inject + "}})\n"
	}
	when := func(deps string) string { return head + "func f(c *kernel.Context) { c.When(" + deps + ", nil) }\n" }
	child := func(deps string) string {
		return head + "func f(c *kernel.Context) { c.Plugin(kernel.Define(kernel.Plugin{Inject: []kernel.Dep{" + deps + "}}), nil) }\n"
	}
	// passes gives the package below a child plugin, which is not the Spec, and mounts is an Apply.
	const passes = head + "func New() kernel.Plugin { return x.New(child()) }\nfunc child() kernel.Plugin { return kernel.Plugin{Inject: []kernel.Dep{kernel.Need(kv.Key)}} }\n"
	const mounts = "func(c *kernel.Context, _ any) error { c.Plugin(child, nil); return nil }"
	for _, c := range []struct{ name, id, plugin, inner, want string }{
		{"not listed", "", spec(""), when("[]kernel.Dep{kernel.Need(kv.Key)}"), "internal/x/x.go:9: a When takes kv.Key, which Spec.Inject does not list"},
		{"wanted", "", spec("kernel.Want(kv.Key)"), when("[]kernel.Dep{kernel.Need(kv.Key)}"), ""},
		{"needed, with the When beside it", "", spec("kernel.Need(kv.Key)") + "func f(c *kernel.Context) { c.When([]kernel.Dep{kernel.Need(kv.Key)}, nil) }\n", head, ""},
		{"durable", "", spec(""), when("[]kernel.Dep{kernel.Need(sd.Key)}"), ""},
		{"durable and another", "", spec(""), when("[]kernel.Dep{kernel.Need(sd.Key), kernel.Need(kv.Key)}"), "takes kv.Key"},
		{"a key that vet cannot name", "", spec(""), when("[]kernel.Dep{kernel.NeedKey(key)}"), "a When takes a key that vet cannot name"},
		{"a list from elsewhere", "", spec(""), when("deps"), "a When takes a key that vet cannot name"},
		{"the proxy", "aiops/remote", spec(""), when("[]kernel.Dep{kernel.NeedKey(key)}"), ""},
		{"the committer", "aiops/reload", spec(""), when("[]kernel.Dep{kernel.Need(q.PlatformKey)}"), ""},
		{"the key of the committer elsewhere", "", spec(""), when("[]kernel.Dep{kernel.Need(q.PlatformKey)}"), "takes q.PlatformKey"},
		{"the When of another type", "", spec(""), head + "func f(c clock) { c.When(\"now\") }\n", ""},
		{"a child plugin", "", spec(""), child("kernel.Need(kv.Key)"), "internal/x/x.go:9: kernel.Need outside Spec.Inject takes kv.Key, which Spec.Inject does not list"},
		{"a child plugin of a listed key", "", spec("kernel.Want(kv.Key)"), child("kernel.Need(kv.Key), kernel.Need(sd.Key)"), ""},
		{"a child plugin in Apply", "", head + "var Plugin = kernel.Define(kernel.Plugin{Apply: func(c *kernel.Context, _ any) error { c.Plugin(kernel.Plugin{Inject: []kernel.Dep{kernel.Need(kv.Key)}}, nil); return nil }})\n", head,
			"plugin.go:9: kernel.Need outside Spec.Inject takes kv.Key"},
		{"a child plugin in a function of its own", "", head + "var Plugin = kernel.Define(kernel.Plugin{ID: \"acme/a\"})\nfunc child() kernel.Plugin { return kernel.Plugin{Inject: []kernel.Dep{kernel.Need(kv.Key)}} }\n", head,
			"plugin.go:10: a second kernel.Plugin or plugin.Spec"},
		{"a child plugin and a When of its key", "", spec(""), child("kernel.Need(kv.Key)") + "func g(c *kernel.Context) { c.When([]kernel.Dep{kernel.Need(kv.Key)}, nil) }\n", "a When takes kv.Key, which Spec.Inject does not list"},
		{"a child plugin of a key that vet cannot name", "", spec(""), child("kernel.NeedKey(key)"), "kernel.NeedKey outside Spec.Inject takes a key that vet cannot name"},
		{"When as a method value", "", spec(""), head + "func f(c *kernel.Context) { w := c.When; w([]kernel.Dep{kernel.Need(kv.Key)}, nil) }\n", "kernel.Need outside Spec.Inject takes kv.Key"},
		{"a read of a key that is not listed", "", spec(""), head + "func f(c *kernel.Context) { kv.Key.Of(c) }\n", "internal/x/x.go:9: kv.Key.Of reads a key that Spec.Inject does not list"},
		{"a read of a key through its method in a variable", "", spec("kernel.Need(kv.Bound)"), head + "func f(c *kernel.Context) { r := kv.Key.Of; r(c) }\n", "internal/x/x.go:9: kv.Key.Of reads a key that Spec.Inject does not list"},
		{"a read of a key in brackets", "", spec("kernel.Need(kv.Bound)"), head + "func f(c *kernel.Context) { (kv.Key).Of(c) }\n", "internal/x/x.go:9: kv.Key.Of reads a key that Spec.Inject does not list"},
		{"a read of the process key below a bound view", "", spec("kernel.Need(kv.Bound)"), head + "func f(c *kernel.Context) { kv.Bound.Of(c); kv.Key.Of(c) }\n", "internal/x/x.go:9: kv.Key.Of reads a key that Spec.Inject does not list"},
		{"a read of a listed key, and of one of durable", "", spec("kernel.Want(kv.Key)"), head + "func f(c *kernel.Context) { kv.Key.Of(c); sd.Key.Of(c) }\n", ""},
		{"a Need with its type", "", spec(""), when("[]kernel.Dep{kernel.Need[kv.Store](kv.Key)}"), "takes kv.Key"},
		{"Need as a value", "", spec(""), head + "func f() { n := kernel.Need[kv.Store]; n(kv.Key) }\n", "kernel.Need is used as a value"},
		{"the Spec of a constructor", "", head + "func New() kernel.Plugin {\nif false { return kernel.Plugin{} }\nreturn kernel.Define(kernel.Plugin{Inject: append([]kernel.Dep{kernel.Need(kv.Key)}, more...)})\n}\n", child("kernel.Need(kv.Key)"), ""},
		{"the Spec of sdk/plugin", "", strings.Replace(head, "import (", "import (\n\""+mp+"/sdk/plugin\"", 1) + "var Plugin = plugin.Define(plugin.Spec[Config]{Inject: []kernel.Dep{kernel.Need(kv.Key)}})\n", child("kernel.Need(kv.Key)"), ""},
		{"the Spec under internal, beside a child plugin", "", passes,
			head + "func New(child kernel.Plugin) kernel.Plugin { return kernel.Plugin{ID: \"acme/a\", Apply: " + mounts + "} }\n",
			"internal/x/x.go:9: a kernel.Plugin or plugin.Spec with an Apply stands below the package of the plugin"},
		{"a Spec that is filled under internal, beside a child plugin", "", passes, head + "func New(child kernel.Plugin) kernel.Plugin {\np := kernel.Plugin{ID: \"acme/a\"}\np.Apply = " + mounts + "\nreturn p\n}\n",
			"internal/x/x.go:11: the Apply of a plugin is set outside its literal"},
		{"a named result under internal, beside a child plugin", "", passes, head + "func New(child kernel.Plugin) (p kernel.Plugin) {\np.ID = \"acme/a\"\np.Apply = " + mounts + "\nreturn\n}\n",
			"internal/x/x.go:11: the Apply of a plugin is set outside its literal"},
		{"a Spec that is an element of a list", "", passes, head + "func New(child kernel.Plugin) kernel.Plugin { return []kernel.Plugin{{ID: \"acme/a\", Apply: " + mounts + "}}[0] }\n",
			"internal/x/x.go:9: a kernel.Plugin or plugin.Spec with an Apply stands below the package of the plugin"},
		{"a Spec that is an element of a list, in the package of the plugin", "", head + "func New() kernel.Plugin { return map[string][]*kernel.Plugin{\"a\": {{ID: \"acme/a\", Apply: " + mounts + "}}}[\"a\"][0] }\nvar child = kernel.Plugin{Inject: []kernel.Dep{kernel.Need(kv.Key)}}\n", head,
			"plugin.go:10: a second kernel.Plugin or plugin.Spec"},
		{"a Spec by another name of its type", "", passes, head + "type P = kernel.Plugin\nfunc New(child kernel.Plugin) P { return P{ID: \"acme/a\", Apply: " + mounts + "} }\n",
			"internal/x/x.go:9: P is another name of kernel.Plugin or plugin.Spec"},
		{"a Spec that is filled in brackets", "", passes, head + "func New(child kernel.Plugin) (p kernel.Plugin) {\n(p.Apply) = " + mounts + "\nreturn\n}\n",
			"internal/x/x.go:10: the Apply of a plugin is set outside its literal"},
		{"a Spec that is filled through a pointer", "", passes, head + "func New(child kernel.Plugin) (p kernel.Plugin) {\na := &p.Apply\n*a = " + mounts + "\nreturn\n}\n",
			"internal/x/x.go:10: the Apply of a plugin is set outside its literal"},
		{"a Spec of a constructor that gets a context", "", passes, head + "func New(_ *kernel.Context, child kernel.Plugin) kernel.Plugin { return kernel.Plugin{ID: \"acme/a\", Apply: " + mounts + "} }\n",
			"internal/x/x.go:9: a kernel.Plugin or plugin.Spec with an Apply stands below the package of the plugin"},
		{"a field of another type", "", spec(""), head + "type opts struct{ Apply bool }\nfunc f() bool { var o opts; o.Apply = true; return o.Apply }\n", ""},
		{"a Spec under internal", "", spec(""), head + "var Plugin = kernel.Define(kernel.Plugin{Inject: []kernel.Dep{kernel.Need(kv.Key)}})\n", "kernel.Need outside Spec.Inject takes kv.Key"},
	} {
		d := t.TempDir()
		write(t, d, "go.mod", "module example.com/m\n")
		write(t, d, "plugins/a/plugin.go", c.plugin)
		write(t, d, "plugins/a/internal/x/x.go", c.inner)
		write(t, d, "plugins/b/plugin.go", spec("kernel.Need(kv.Key)")) // another plugin lists it
		write(t, d, "plugins/a/plugin.yaml", "id: "+cmp.Or(c.id, "acme/a")+"\n")
		err := PluginVet(io.Discard, []string{filepath.Join(d, "plugins")})
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		found, err := Module(filepath.Join(d, "plugins", "a"), Std{})
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(found); c.want == "" && (strings.Contains(got, "a When takes") || strings.Contains(got, "Spec.Inject") || strings.Contains(got, "outside its literal")) || !strings.Contains(got, c.want) {
			t.Errorf("%s: step 3 of plugin check finds %s, want %q", c.name, got, c.want)
		}
	}
}
