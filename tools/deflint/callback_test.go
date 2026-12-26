// SPDX-License-Identifier: Apache-2.0

package main

import (
	"path/filepath"
	"testing"
)

// A definition marked callback has its generated callbacks in sdk/remote/def/<name>/v<N>
// (ADR-064 decision 39). Its wire types alone, or the callbacks of another major, are not
// enough, and no other mark asks for them.
func TestCallbackDefinitionHasItsCallbacks(t *testing.T) {
	const dir = "../../../remote/def/x/" // from sdk/def/x/v0
	lint := func(remote string, files ...string) []string {
		all := map[string]string{"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\n" +
			"class: {provider: open, consumer: open}\nremote: " + remote + "\nsuite: 1\n"}
		for _, f := range files {
			all[dir+f] = "package x\n"
		}
		d := fixture(t, "x", all)
		return callback(filepath.Join(d.dir, "..", "..", "..", ".."), d)
	}
	const missing = "marked callback, with no sdk/remote/def/x/v0/zz_callback.go"
	want(t, lint("callback", "v0/zz_callback.go"))
	want(t, lint("callback"), missing)
	want(t, lint("callback", "v0/x.pb.go", "v0/zz_x_glue.go", "v1/zz_callback.go"), missing)
	want(t, lint("contrib"))
	want(t, lint(`"no"`))
}

// A definition that owns a hook marked remote, yes or raw, has its generated listeners in
// sdk/remote/def/<name>/v<N> (ADR-066 decision 7), and the hook is not sealed. The mark raw is one
// of the three of the layout (ADR-020 decision 44).
func TestADefinitionWithARemoteHookHasItsListeners(t *testing.T) {
	const missing = "owns a hook marked remote, with no sdk/remote/def/x/v0/zz_listener.go"
	lint := func(access, remote string, files ...string) []string {
		all := map[string]string{"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\n" +
			"class: {provider: open, consumer: open}\nremote: \"no\"\nsuite: 1\nhooks:\n  x/y: {stages: [a], access: " + access + ", remote: " + remote + "}\n"}
		for _, f := range files {
			all["../../../remote/def/x/"+f] = "package x\n"
		}
		d := fixture(t, "x", all)
		if remote != "maybe" {
			want(t, layout(d))
		} else {
			want(t, layout(d), "hook x/y is not")
		}
		return listeners(filepath.Join(d.dir, "..", "..", "..", ".."), d)
	}
	for _, mark := range []string{`"yes"`, "raw"} {
		want(t, lint("open", mark), missing)
		want(t, lint("signed", mark, "v1/zz_listener.go", "v0/zz_adapter.go"), missing)
		want(t, lint("open", mark, "v0/zz_listener.go"))
		want(t, lint("sealed", mark, "v0/zz_listener.go"), "hook x/y is sealed and marked remote")
	}
	want(t, lint("open", `"no"`))
	want(t, lint("open", "maybe"))
}
