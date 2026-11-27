package main

import (
	"maps"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The contrib rule of the definition lint (08-profiles-roadmap-adrs.md:645; ADR-063
// decisions 13 and 44): a definition marked contrib has its proto beside it, in
// sdk/def/<name>/v<N>, and its generated remote adapter in sdk/remote/def/<name>/v<N>,
// the homes that ADR-063 fixes. A definition marked callback or no needs neither. The
// rule lands with the adapter generator, so the test is expected to fail until then.
func TestContribDefinitionHasItsProtoAndItsAdapter(t *testing.T) {
	expectfail.Run(t, "the contrib rule of the definition lint lands with the adapter generator (ADR-063 decision 13)", func(t testing.TB) {
		const adapter = "../../../remote/def/x/v0/adapter.go" // sdk/remote/def/x/v0, from sdk/def/x/v0
		lint := func(remote string, files map[string]string) []string {
			all := map[string]string{"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\n" +
				"class: {provider: open, consumer: open}\nremote: " + remote + "\nsuite: 1\n"}
			maps.Copy(all, files)
			d := fixture(t, "x", all)
			return contrib(filepath.Join(d.dir, "..", "..", "..", ".."), d)
		}
		proto, code := map[string]string{"x.proto": "syntax = \"proto3\";\n"}, map[string]string{adapter: "package x\n"}
		both := map[string]string{}
		maps.Copy(both, proto)
		maps.Copy(both, code)

		want(t, lint("contrib", both))
		want(t, lint("contrib", nil), "no proto beside the definition", "no remote adapter in sdk/remote/def/x/v0")
		want(t, lint("contrib", proto), "no remote adapter in sdk/remote/def/x/v0")
		want(t, lint("contrib", code), "no proto beside the definition")
		// A proto of the fake or of the suite is not beside the definition, a test file is no
		// adapter, and the adapter of another major is not this major's.
		want(t, lint("contrib", map[string]string{"fake/x.proto": "", "conformance/x.proto": "", adapter: "package x\n"}), "no proto beside the definition")
		want(t, lint("contrib", map[string]string{"x.proto": "", "../../../remote/def/x/v0/adapter_test.go": "package x\n"}), "no remote adapter in sdk/remote/def/x/v0")
		want(t, lint("contrib", map[string]string{"x.proto": "", "../../../remote/def/x/v1/adapter.go": "package x\n"}), "no remote adapter in sdk/remote/def/x/v0")
		for _, remote := range []string{"callback", `"no"`} {
			want(t, lint(remote, nil))
		}
	})
}
