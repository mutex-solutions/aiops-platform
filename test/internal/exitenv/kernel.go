// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// addressOn is the template of docker inspect for the address of a container on network.
func addressOn(network string) string {
	return fmt.Sprintf(`{{(index .NetworkSettings.Networks %q).IPAddress}}`, network)
}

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
// of ADR-047 decision 15, on the store network beside the stores that
// StartStoreSet starts, with the references directory mounted and named by --refs-dir
// (ADR-064 decision 36). The runtime is that of the job, so the network of m is the routed one, and the
// loopback of m, where aiopsctl runs, has the internal listener. The home has AdminLayer in its profile.
func (x *Exit) StartKernel(t *testing.T, m *Machine, home string) KernelContainer {
	t.Helper()
	img, ok := strings.CutPrefix(strings.TrimSpace(Read(t, filepath.Join(home, "image.yaml"))), "image: ")
	layout, digest, _ := strings.Cut(img, "@")
	if !ok || !filepath.IsAbs(layout) {
		t.Fatalf("image.yaml names %q, not the layout that dist build wrote", img)
	}
	PushLayout(t, layout, x.Reg+"/site/aiops")
	ref := x.Reg + "/site/aiops@" + digest
	o := x.objects()
	o.pull(ref)
	refs := RefsDirForHome(home)
	stores := x.StartStoreSet(t, refs, HostStoreRuntime(), StoreSet{Objects: true})
	id := o.run("kernel", KernelArgs(home, refs, stores.Store.Network, x.MachineNetwork(m.Name), ref)...)
	k := KernelContainer{ID: id}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the kernel container:\n%s", k.Logs(t))
		}
		_ = exec.Command("docker", "rm", "-f", id).Run()
	})
	stores.CheckStoreNetwork(t, id)
	m.Publish(AdminPort, net.JoinHostPort(Docker(t, "inspect", "-f", addressOn(x.MachineNetwork(m.Name)), id), AdminPort))
	return k
}
