// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// KernelContainer is the kernel of the clean machine.
type KernelContainer struct{ ID string }

// Logs returns the kernel container's output so far.
func (k KernelContainer) Logs(t *testing.T) string {
	out, _ := exec.Command("docker", "logs", k.ID).CombinedOutput()
	return string(out)
}

// Running returns the id of the running container, "" when it does not run.
func (k KernelContainer) Running(t *testing.T) string {
	out, err := exec.Command("docker", "inspect", "-f", "{{if .State.Running}}{{.Id}}{{end}}", k.ID).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// StartKernel starts the image that image.yaml of home names in the container form
// of ADR-047 decision 15: the host pushes the layout that dist build wrote to the
// registry of the exit, and the container runtime pulls it by its digest.
func (x *Exit) StartKernel(t *testing.T, home string) KernelContainer {
	t.Helper()
	img, ok := strings.CutPrefix(strings.TrimSpace(Read(t, filepath.Join(home, "image.yaml"))), "image: ")
	layout, digest, _ := strings.Cut(img, "@")
	if !ok || !filepath.IsAbs(layout) {
		t.Fatalf("image.yaml names %q, not the layout that dist build wrote", img)
	}
	PushLayout(t, layout, x.Reg+"/site/aiops")
	ref := x.Reg + "/site/aiops@" + digest
	x.images = append(x.images, ref)
	name := fmt.Sprintf("aiops-exit-%d", time.Now().UnixNano())
	run := filepath.Join(home, "run")
	id := Docker(t, "run", "-d", "--name", name, "--network", "none", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", home+":"+home+":ro", "-v", run+":"+run, "-e", "AIOPS_HOME="+home, ref, "--profile", "dev")
	k := KernelContainer{ID: id}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the kernel container:\n%s", k.Logs(t))
		}
		_ = exec.Command("docker", "rm", "-f", "-v", id).Run()
	})
	return k
}
