// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// TestAskOnDSN: a person asks with aiopsctl ask, of the shipped profile cli, through the route of ask-api
// and a run of agent-runs, goes on from the answer, and has a run shown again. Nobody else has it.
func TestAskOnDSN(t *testing.T) {
	if smokeboot.InOwnProcess(t) {
		return
	}
	url, asked := smokeboot.AskSite(t, "It is the disk of web-1.", "The disk is full.")
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir() // which trusts the distribution and has nothing else: the profile is the shipped one
	trusted.Write(t, home, d.Signed)
	ask := func(token string, argv ...string) (int, string, string) {
		t.Helper()
		var out, said bytes.Buffer
		code := aiopsctl.Run(t.Context(), argv, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: home, Files: os.DirFS("/"),
			Environ: []string{"AIOPS_HOME=" + home, "PWD=" + home, "AIOPS_API_URL=" + url, "AIOPS_API_TOKEN=" + token}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites})
		return code, out.String(), said.String()
	}
	code, out, said := ask("alice", "ask", "why is it down?")
	_, run, ok := strings.Cut(said, "run ")
	run, _, _ = strings.Cut(run, ":")
	if code != 0 || out != "It is the disk of web-1.\n" || !ok {
		t.Fatalf("ask: exit %d, %q, %q; want the answer and the id of the run", code, out, said)
	}
	if code, out, said := ask("alice", "ask", "how full?", "--follows", run); code != 0 || out != "The disk is full.\n" {
		t.Errorf("a question that follows: exit %d, %q, %q", code, out, said)
	}
	if last := asked(); len(last) < 4 || !strings.Contains(last[len(last)-2].Text, "web-1") {
		t.Errorf("the second question reaches the model with %+v, want the first turn before it", last)
	}
	if code, out, said := ask("alice", "ask", "--run", run); code != 0 || out != "It is the disk of web-1.\n" {
		t.Errorf("the run again: exit %d, %q, %q", code, out, said)
	}
	if code, out, said := ask("mallory", "ask", "--run", run); code != 1 || out != "" || !strings.Contains(said, "no such run") {
		t.Errorf("the run of another person: exit %d, %q, %q; want a refusal", code, out, said)
	}
}
