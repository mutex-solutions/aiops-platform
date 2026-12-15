// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// Check the running unit, not just the fragment that Compose was given.
func checkProcess(t *testing.T, m *exitenv.Machine, home string, a artifact, unit string, instance process) {
	t.Helper()
	var options []string
	info := m.Must("", "docker", "info", "--format", "{{json .SecurityOptions}}").Out
	if err := json.Unmarshal([]byte(info), &options); err != nil || len(options) == 0 || strings.Contains(info, "rootless") || strings.Contains(info, "userns") {
		t.Fatalf("the exit needs a rootful runtime without user remapping: %s", info)
	}
	const fields = `{{.Config.User}} {{.HostConfig.Privileged}} {{len .HostConfig.PortBindings}} {{len .NetworkSettings.Networks}} ` +
		`{{range $name, $network := .NetworkSettings.Networks}}{{$name}} {{end}}{{len .Mounts}}` +
		`{{range .Mounts}} {{.Type}} {{.Destination}} {{.RW}} {{.Source}}{{end}}`
	got := m.Must("", "docker", "container", "inspect", "-f", fields, instance.ID).Out
	want := "65532:65532 false 0 1 " + unit + " 1 bind /aiops/identity false " + filepath.Join(home, "remote", "instances", a.id)
	if strings.TrimSpace(got) != want {
		t.Fatalf("%s: running fragment %q, want %q", a.id, got, want)
	}
	firstProcess(t, os.DirFS("/proc"), m.RuntimePIDs(), instance.PID)
	instance.unchanged(t, m)
}

// The first process is pid 1 inside the unit and State.Pid in the runtime
// container. Read only the pids that docker top named for our own runtime.
func firstProcess(t *testing.T, proc fs.FS, pids []string, inner int) {
	t.Helper()
	found := 0
	for _, pid := range pids {
		b, err := fs.ReadFile(proc, pid+"/status")
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue // a short-lived helper of this runtime just exited
		}
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string][]string{}
		for line := range strings.Lines(string(b)) {
			k, v, _ := strings.Cut(line, ":")
			fields[k] = strings.Fields(v)
		}
		if !slices.Equal(fields["NSpid"], []string{pid, strconv.Itoa(inner), "1"}) {
			continue
		}
		found++
		ids := []string{"65532", "65532", "65532", "65532"}
		if !slices.Equal(fields["Uid"], ids) || !slices.Equal(fields["Gid"], ids) || !slices.Equal(fields["NoNewPrivs"], []string{"1"}) ||
			!slices.Equal(fields["CapEff"], []string{"0000000000000000"}) {
			t.Fatalf("the first process of %d must run as 65532:65532 without privileges", inner)
		}
		mapping, err := fs.ReadFile(proc, pid+"/uid_map")
		parts := strings.Fields(string(mapping))
		if err != nil || len(parts) != 3 || parts[0] != "0" || parts[1] != "0" {
			t.Fatalf("no identity uid map for %d: %v", inner, err)
		}
		if n, err := strconv.ParseUint(parts[2], 10, 64); err != nil || n <= 65532 {
			t.Fatalf("the uid map does not cover 65532: %s", mapping)
		}
	}
	if found != 1 {
		t.Fatalf("%d first processes match nested pid %d, want exactly one", found, inner)
	}
}
