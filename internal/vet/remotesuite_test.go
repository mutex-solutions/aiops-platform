// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// internal/remotesuite, the runner of the binary that drives a remote process, imports
// the root package of sdk/remote, v0, handshake, kernelside and the generated adapters,
// and never sdk/remotehost; every other package of the toolbox stays refused both (ADR-044
// decisions 32 and 45; ADR-054 decision 57). It is a part of the toolbox, which the import
// check refuses in the closure of cmd/aiops, as it refuses internal/packsuite.
func TestImportsOfTheRemoteRunner(t *testing.T) {
	closure := func(deps map[string][]string) ListDeps {
		return func(_, pkg string) ([]string, error) { return deps[pkg], nil }
	}
	marks := expectfail.Set{
		"the runner imports the kernel side, v0, handshake, the root package and an adapter": "lane B3: U2 holds no row of internal/remotesuite",
		"aiops links the runner": "lane B3: internal/remotesuite is not on the toolbox list",
	}
	for _, tc := range []struct {
		name, file, src string
		deps            map[string][]string
		want            string // substring of the report; empty means pass
	}{
		{"the runner imports the kernel side, v0, handshake, the root package and an adapter", "internal/remotesuite/run.go",
			imp(mp+"/sdk/remote/kernelside", mp+"/sdk/remote/v0", mp+"/sdk/remote/handshake", mp+"/sdk/remote", mp+"/sdk/remote/def/echoers/v0"), nil, ""},
		{"the runner imports remotehost", "internal/remotesuite/run.go", imp(mp + "/sdk/remotehost"), nil, "in-process code imports neither"},
		{"a test of the runner imports remotehost", "internal/remotesuite/run_test.go", imp(mp + "/sdk/remotehost"), nil, "in-process code imports neither"},
		{"another package of the toolbox imports the kernel side", "internal/authoring/x.go", imp(mp + "/sdk/remote/kernelside"), nil, "in-process code imports neither"},
		{"a package beside the runner imports the kernel side", "internal/remotesuitex/x.go", imp(mp + "/sdk/remote/kernelside"), nil, "in-process code imports neither"},
		{"aiops links the runner", "cmd/aiops/main.go", "package main\n", map[string][]string{"./cmd/aiops": {"fmt", mp + "/internal/remotesuite"}},
			"cmd/aiops: dependency closure contains " + mp + "/internal/remotesuite: no part of the toolbox in a server binary"},
	} {
		marks.Run(t, tc.name, func(t testing.TB) {
			d := t.TempDir()
			write(t, d, tc.file, tc.src)
			err := Imports(d, testRegister, closure(tc.deps))
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("%s: %v", tc.name, err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("%s: want %q, got %v", tc.name, tc.want, err)
			}
		})
	}
}
