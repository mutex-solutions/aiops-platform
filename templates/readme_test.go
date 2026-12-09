// SPDX-License-Identifier: Apache-2.0

package templates_test

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/templates"
)

// The README and the comment of bundle.yaml of the remote Go form say what makes its row
// run: the plugin installed and its unit started with plugin start, then the row enabled,
// as rows 1 to 3 of ADR-061 decision 52 refuse the enable of a remote row whose unit never
// started; the in-process form keeps its one step.
func TestTheReadmeSaysToStartTheUnit(t *testing.T) {
	files, err := templates.Render("echoers", remoteData(t, "acme/echo-loud", false))
	readme := string(files["README.md"])
	if err != nil || !strings.Contains(readme, "installed and started") || !strings.Contains(readme, "aiopsctl plugin start acme/echo-loud") ||
		strings.Index(readme, "aiopsctl plugin start acme/echo-loud") > strings.Index(readme, "aiopsctl plugin enable echo-loud:echo-loud") {
		t.Errorf("the README of the remote form: %v\n%s", err, readme)
	}
	expectfail.Run(t, "the bundle.yaml of the remote form says to enable the row once installed: round 3 of group 3 fixes it", func(tb testing.TB) {
		bundle := strings.ReplaceAll(string(files["bundle.yaml"]), "\n# ", " ")
		if !strings.Contains(bundle, "installed and started (aiopsctl plugin start acme/echo-loud), aiopsctl plugin enable echo-loud:echo-loud enables it") {
			tb.Errorf("the bundle.yaml of the remote form:\n%s", files["bundle.yaml"])
		}
	})
	d, err := templates.NewData("acme/echo-loud", "v0.3.0", false)
	if err != nil {
		t.Fatal(err)
	}
	files, err = templates.Render("echoers", d)
	if readme := string(files["README.md"]); err != nil || strings.Contains(readme, "plugin start") || !strings.Contains(readme, "aiopsctl plugin enable echo-loud:echo-loud") {
		t.Errorf("the README of the in-process form: %v\n%s", err, readme)
	}
}
