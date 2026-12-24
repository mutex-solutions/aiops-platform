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
