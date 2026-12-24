// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"
	"testing"

	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// No row of the cli profile needs configRefsResolvers, so a ${secret:} reference there fails
// at once with that reason, with no database (ADR-064 decisions 38 and 43): the command still
// runs beside an optional row that holds one, and a required row stops it.
func TestSecretRefInTheCliProfile(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprintf("required %t", required), func(t *testing.T) {
			env := map[string]string{"PWD": t.TempDir(), "AIOPS_HOME": t.TempDir()}
			trusted.Write(t, env["AIOPS_HOME"], testdist.Signed)
			if err := writeFiles(env["AIOPS_HOME"], map[string]string{
				"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
				"bundles/toys/bundle.yaml": "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}}\n    - {id: store, plugin: aiops-test/toy-provider}\n" +
					fmt.Sprintf("    - {id: reader, plugin: aiops-test/toy-consumer, required: %t, config: {note: \"${secret:value}\"}}\n", required),
			}); err != nil {
				t.Fatal(err)
			}
			r := ctlRun(t, env, "help")
			if (r.code != 0) != required || strings.Contains(r.out, "plugin install") == required {
				t.Errorf("exit %d, stdout %q; stderr:\n%s", r.code, r.out, r.errOut)
			}
			for _, want := range []string{"reader", "${secret:value}", "no resolver of `secret` is composed"} {
				if !strings.Contains(r.errOut, want) {
					t.Errorf("stderr says nothing of %q:\n%s", want, r.errOut)
				}
			}
		})
	}
}
