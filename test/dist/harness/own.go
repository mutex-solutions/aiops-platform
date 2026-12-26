// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

const ownProcess = "AIOPS_OWN_PROCESS"

// OwnProcess reports whether this is the process of one case, which RunAlone started.
func OwnProcess() bool { return os.Getenv(ownProcess) != "" }

// RunAlone runs the case t in a process of its own. One that runs beside others and has a kernel in the
// test process, or emits an event, needs that: a hook is a value of the process, so its event reaches
// the listeners of every kernel root there, and so does what a plugin counts in its package.
func RunAlone(t *testing.T) {
	t.Helper()
	name := strings.Split(t.Name(), "/")
	for i, n := range name {
		name[i] = "^" + regexp.QuoteMeta(n) + "$"
	}
	args := []string{"-test.v", "-test.count=1", "-test.run=" + strings.Join(name, "/")}
	if end, ok := t.Deadline(); ok {
		args = append(args, "-test.timeout="+time.Until(end).String())
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), ownProcess+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()+" (") {
		t.Errorf("in a process of its own: %v\n%s", err, out)
	} else if strings.Contains(string(out), "--- SKIP: ") {
		t.Logf("a part of it was skipped:\n%s", out) // which the targets that refuse a skip read
	}
}
