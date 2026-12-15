// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// Use the installed fragment, not another rendering. Nothing under the
// site is changed or mounted. The empty bind has no identity, so use the
// exit's local helper as the long-running process for this copy only.
func composeCopy(t *testing.T, file, src, image, run string, changed bool) string {
	t.Helper()
	tree, err := boot.ParseConfig(file, []byte(exitenv.Read(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	doc := tree.(map[string]any)
	s := doc["services"].(map[string]any)["instance"].(map[string]any)
	n := doc["networks"].(map[string]any)["unit"].(map[string]any)
	name := "exit-compose-" + run
	if doc["name"] == name || s["container_name"] == name || n["name"] == name {
		t.Fatal("expected a fresh project, container and network")
	}
	doc["name"], s["container_name"], n["name"] = name, name, name
	labels := map[string]string{"aiops.exit.run": run}
	s["labels"], n["labels"] = labels, labels
	s["volumes"].([]any)[0].(map[string]any)["source"] = strings.ReplaceAll(src, "$", "$$")
	s["image"], s["entrypoint"] = image, []string{"/exitnet", "serve", ":7443", "/aiops/identity"}
	if changed {
		s["environment"].(map[string]any)["AIOPS_EXIT_COMPOSE"] = "changed"
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Row 7 of ADR-047 decision 39. All operations below use the clean
// machine's private engine. Inspect full ids and labels before removal.
func checkCompose(t *testing.T, clean *exitenv.Machine, home, helper string, echo artifact) {
	t.Helper()
	m := clean.With()
	m.T = t
	dir := filepath.Join(m.Work, "compose-copy")
	src := filepath.Join(dir, "empty")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "remote", "units", echo.id, "compose.yaml")
	name := "exit-compose-" + m.RunID()
	label := "aiops.exit.run=" + m.RunID()
	compose := filepath.Join(dir, "compose.yaml")
	write := func(changed bool) { exitenv.Write(t, compose, composeCopy(t, file, src, helper, m.RunID(), changed)) }
	up := func() exitenv.Result {
		return m.Run(dir, "docker", "compose", "-f", compose, "up", "-d", "--pull", "never")
	}
	started := func() string {
		r := up()
		if r.Code != 0 {
			t.Fatalf("compose up: %s%s", r.Out, r.ErrOut)
		}
		return r.ErrOut + r.Out
	}
	// An object from the not-created cases carries only the run label.
	// Neither its name nor its Compose project alone proves ownership.
	type object struct{ id, start, finished string }
	readState := func(kind, ref, project, running string) object {
		format := `{{.Id}}|{{index .Labels "aiops.exit.run"}}|{{with index .Labels "com.docker.compose.project"}}{{.}}{{end}}|`
		if kind == "container" {
			format = strings.ReplaceAll(format, ".Labels", ".Config.Labels") + `{{.State.StartedAt}}|{{.State.Running}}|{{.RestartCount}}|{{.State.FinishedAt}}`
		}
		f := strings.Split(strings.TrimSpace(m.Must("", "docker", kind, "inspect", "-f", format, ref).Out), "|")
		if len(f) < 4 || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(f[0]) || f[1] != m.RunID() || f[2] != project ||
			kind == "container" && (len(f) != 7 || f[3] == "" || f[4] != running || f[5] != "0" || f[6] == "") {
			t.Fatalf("unexpected %s identity or state for %s: %v", kind, ref, f)
		}
		return object{f[0], f[3], f[len(f)-1]}
	}
	inspect := func(kind, ref, project string) object {
		return readState(kind, ref, project, "true")
	}
	remove := func(kind string, o object, project string) {
		if inspect(kind, o.id, project) != o {
			t.Fatalf("%s changed before cleanup", kind)
		}
		if kind == "container" {
			m.Must("", "docker", "logs", o.id)
			m.Must("", "docker", "container", "rm", "-f", o.id)
		} else {
			m.Must("", "docker", "network", "rm", o.id)
		}
	}
	free := func() {
		for _, kind := range []string{"container", "network"} {
			args := []string{"docker", kind, "ls", "--filter", "name=" + name, "-q"}
			if kind == "container" {
				args = append(args, "--all")
			}
			if got := m.Must("", args...).Out; got != "" {
				t.Fatalf("%s name is not free", kind)
			}
		}
	}
	free()
	write(false)
	started()
	first, network := inspect("container", name, name), inspect("network", name, name)
	started()
	if inspect("container", name, name) != first || inspect("network", name, name) != network {
		t.Fatal("unchanged Compose fragment restarted or replaced the unit")
	}
	write(true)
	started()
	second := inspect("container", name, name)
	if second.id == first.id || inspect("network", name, name) != network {
		t.Fatal("changing the environment must replace only the container")
	}
	remove("container", second, name)
	remove("network", network, name)

	write(false)
	created := m.Must("", "docker", "network", "create", "--internal", "--ipv6=false", "--label", label,
		"-o", "com.docker.network.bridge.gateway_mode_ipv4=isolated", "-o", "com.docker.network.bridge.gateway_mode_ipv6=isolated", name)
	other := inspect("network", strings.TrimSpace(created.Out), "")
	if !strings.Contains(strings.ToLower(started()), "was not created by compose") || inspect("network", name, "") != other {
		t.Fatal("Compose must warn and reuse the network it did not create")
	}
	third := inspect("container", name, name)
	if got := m.Must("", "docker", "network", "inspect", "-f", `{{range $id, $v := .Containers}}{{$id}}{{end}}`, other.id).Out; strings.TrimSpace(got) != third.id {
		t.Fatal("the new container was not the sole member of the reused network")
	}
	remove("container", third, name)
	c := m.Must("", "docker", "run", "-d", "--pull=never", "--label", label, "--name", name, "--network", other.id,
		"--user", "65532:65532", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
		"--mount", "type=bind,src="+src+",dst=/aiops/identity,readonly", helper, "/exitnet", "serve", ":7443", "/aiops/identity")
	conflict := func(before object, running string) {
		if r := up(); r.Code == 0 || !strings.Contains(strings.ToLower(r.ErrOut+r.Out), "already in use") {
			t.Error("Compose must refuse the occupied name")
		}
		if readState("container", name, "", running) != before || inspect("network", name, "") != other {
			t.Fatal("Compose changed objects it did not create")
		}
	}
	preexisting := inspect("container", strings.TrimSpace(c.Out), "")
	conflict(preexisting, "true")
	m.Must("", "docker", "stop", "--timeout", "2", preexisting.id)
	stopped := readState("container", preexisting.id, "", "false")
	conflict(stopped, "false")
	m.Must("", "docker", "logs", stopped.id)
	if readState("container", stopped.id, "", "false") != stopped {
		t.Fatal("the stopped fixture changed before cleanup")
	}
	m.Must("", "docker", "container", "rm", stopped.id)
	remove("network", other, "")
	free()
	// Remove only the three entries we created. An unexpected file in
	// the empty bind or a replaced path must fail the test.
	for _, path := range []string{compose, src, dir} {
		if resolved, err := filepath.EvalSymlinks(path); err != nil || resolved != path || !filepath.IsAbs(path) {
			t.Fatal("cannot confirm the path of the Compose copy")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
