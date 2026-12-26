// SPDX-License-Identifier: Apache-2.0

package unit

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The unit files of a remote plugin (ADR-047 decisions 30 to 32, 46 and 57, the note of
// 2026-12-07 at decision 31; ADR-048 decisions 28, 30 and 41; G3-D19), held to goldens in
// the forms of rows 7, N-UNIT and P4-UNIT. go test -run TestRenderGoldens -update writes
// the goldens again.

var update = flag.Bool("update", false, "write the goldens of testdata/ again")

const image = "registry.test/acme/echo-remote@sha256:abababababababababababababababababababababababababababababababab"

// allowList is input with the allow-list of two entries.
func allowList(in Input) Input {
	in.Egress = &Egress{Image: "registry.test/site/aiops@sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd",
		Allow: []string{"[2001:db8::1]:8443", "api.example:443"}, Refuse: []string{"169.254.0.0/16", "fe80::/10"}}
	return in
}

func input(id, entrypoint, instance string) Input {
	return Input{ID: id, Image: image, Entrypoint: entrypoint, Instance: instance, UID: 1001, GID: 1001}
}

// The unit name is one DNS label of at most 63 bytes, derived from the id alone: two ids
// that join to one string still give two names, and a cut that ends in a hyphen drops it.
func TestName(t *testing.T) {
	t.Run("the unit name", func(t *testing.T) {
		if got := Name("acme/echo-remote"); got != "remote-plugin-acme--echo-remote-1076b3611030feea" {
			t.Errorf("Name(acme/echo-remote) = %q", got)
		}
		long := Name(strings.Repeat("a", 128) + "/" + strings.Repeat("b", 128))
		if len(long) != 63 || !regexp.MustCompile(`^remote-plugin-[a-z0-9]([a-z0-9-]*[a-z0-9])?$`).MatchString(long) {
			t.Errorf("the name of an id of two segments of 128 bytes is %q, %d bytes; want one label of 63", long, len(long))
		}
		if Name("a-b/c") == Name("a/b-c") {
			t.Errorf("a-b/c and a/b-c share the name %s", Name("a/b-c"))
		}
		owner := strings.Repeat("a", 31)
		if got := Name(owner + "/x"); !strings.HasPrefix(got, "remote-plugin-"+owner+"-") || strings.Contains(got, owner+"--") {
			t.Errorf("Name(%s/x) = %q; want the cut without the hyphen at its end", owner, got)
		}
	})
}

// The files of a unit equal their goldens: one of the example's form, one with an allow-list
// of the entries that its manifest lists, and one of
// a home whose path holds a space and each character that a target reads in a value,
// with an entrypoint of three words, each escaped in its target's own syntax.
func TestRenderGoldens(t *testing.T) {
	for name, in := range map[string]Input{
		"echo-remote":               input("acme/echo-remote", "./echo-remote", "/site/aiops/remote/instances/acme/echo-remote"),
		"an allow-list":             allowList(input("acme/echo-remote", "./echo-remote", "/site/aiops/remote/instances/acme/echo-remote")),
		"a home of every character": input("acme/echo-remote", "./echo-remote serve --port=7443", `/site/a b,c"d$e%f\g'h;i#j/remote/instances/acme/echo-remote`),
	} {
		t.Run(name, func(t *testing.T) {
			files, err := Render(in)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join("testdata", strings.ReplaceAll(name, " ", "-"))
			var names []string
			for f, b := range files {
				names = append(names, f)
				p := filepath.Join(dir, filepath.FromSlash(f))
				if *update {
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, b, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if want, err := os.ReadFile(p); err != nil || !bytes.Equal(b, want) {
					t.Errorf("%s:\n%s\nwant the golden %s (%v):\n%s", f, b, p, err, want)
				}
			}
			slices.Sort(names)
			want := []string{"compose.yaml", "podman/" + Name(in.ID) + ".service", Name(in.ID) + ".service"}
			if in.Egress != nil {
				want = append(want, "podman/"+Proxy(Name(in.ID))+".service", Proxy(Name(in.ID))+".service")
				slices.Sort(want)
			}
			if !slices.Equal(names, want) {
				t.Errorf("Render wrote %q; want %q", names, want)
			}
		})
	}
}

// serviceOf decodes the one service of a compose fragment.
func serviceOf(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var f struct{ Services map[string]map[string]any }
	if err := yaml.Unmarshal(b, &f); err != nil || len(f.Services) != 1 {
		t.Fatalf("compose.yaml %s: %v", b, err)
	}
	return f.Services["instance"]
}

// execStart returns the ExecStart line of a systemd unit.
func execStart(t *testing.T, b []byte) string {
	t.Helper()
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "ExecStart="); ok {
			return v
		}
	}
	t.Fatalf("no ExecStart in %s", b)
	return ""
}

// The first word of entrypoint is the entrypoint of the container and the later words are
// its command, after the image reference on a command line, where docker and podman stop
// reading flags: an entrypoint whose words read as flags of the runtime renders the
// same user, bind, capabilities and network as a one-word entrypoint (ADR-048 decision
// 30), and nothing of the image's ENTRYPOINT or CMD runs before the words.
func TestRenderEntrypoint(t *testing.T) {
	t.Run("the words of entrypoint", func(t *testing.T) {
		one, err := Render(input("acme/x", "./x", "/site/aiops/remote/instances/acme/x"))
		if err != nil {
			t.Fatal(err)
		}
		hostile, err := Render(input("acme/x", "./x --privileged --network=host --volume=/:/host", "/site/aiops/remote/instances/acme/x"))
		if err != nil {
			t.Fatal(err)
		}
		a, b := serviceOf(t, one["compose.yaml"]), serviceOf(t, hostile["compose.yaml"])
		cmd := b["command"]
		delete(b, "command")
		if !yamlEqual(a, b) || !yamlEqual(cmd, []any{"--privileged", "--network=host", "--volume=/:/host"}) || !yamlEqual(a["entrypoint"], []any{"./x"}) {
			t.Errorf("the service of the fragment is %v with the command %v; want %v with the three later words as its command", b, cmd, a)
		}
		for _, f := range []string{Name("acme/x") + ".service", "podman/" + Name("acme/x") + ".service"} {
			if got, want := execStart(t, hostile[f]), execStart(t, one[f])+" --privileged --network=host --volume=/:/host"; got != want ||
				!strings.Contains(got, " --entrypoint ./x "+image+" --privileged") {
				t.Errorf("%s runs %q; want %q, the later words after the image reference", f, got, want)
			}
		}
	})
}

func yamlEqual(a, b any) bool {
	x, _ := yaml.Marshal(a)
	y, _ := yaml.Marshal(b)
	return bytes.Equal(x, y)
}

// Each target gives the instance a credential directory and a TCP address, and no Unix
// path (ADR-044 decision 37); no port, no restart, no label option and never Z (ADR-047
// decisions 31, 56 and 57). The uid 65532 of the site user is refused, naming both.
func TestRenderGivesNoMore(t *testing.T) {
	t.Run("a credential directory and TCP", func(t *testing.T) {
		files, err := Render(input("acme/x", "./x", "/site/aiops/remote/instances/acme/x"))
		if err != nil {
			t.Fatal(err)
		}
		s := serviceOf(t, files["compose.yaml"])
		if env, _ := s["environment"].(map[string]any); len(env) != 2 || env["AIOPS_REMOTE_LISTEN"] != "0.0.0.0:7443" || env["AIOPS_REMOTE_CREDENTIALS"] != "/aiops/identity" {
			t.Errorf("the fragment sets %v; want the TCP address and the credential directory alone", s["environment"])
		}
		for _, k := range []string{"ports", "restart", "labels", "privileged", "cap_add", "devices"} {
			if _, ok := s[k]; ok {
				t.Errorf("the fragment sets %s", k)
			}
		}
		for f, b := range files {
			text := string(b)
			for _, bad := range []string{"unix", ".sock", "Restart=", "--publish", "-p ", "label", ",Z", ":Z"} {
				if strings.Contains(text, bad) {
					t.Errorf("%s holds %q", f, bad)
				}
			}
			if f != "compose.yaml" && (!strings.Contains(text, "--env AIOPS_REMOTE_LISTEN=0.0.0.0:7443 --env AIOPS_REMOTE_CREDENTIALS=/aiops/identity ") ||
				!strings.Contains(text, " --mount type=bind,src=/site/aiops/remote/instances/acme/x,dst=/aiops/identity,readonly ")) {
				t.Errorf("%s does not give the TCP address, the credential directory and the one bind:\n%s", f, text)
			}
		}
	})
	t.Run("the uid 65532", func(t *testing.T) {
		in := input("acme/x", "./x", "/site/aiops/remote/instances/acme/x")
		in.UID = 65532
		if files, err := Render(in); err == nil || files != nil || !strings.Contains(err.Error(), "65532") {
			t.Errorf("Render for a site user of the uid 65532 = %d files, %v; want a refusal naming 65532", len(files), err)
		}
	})
}

// a/x and b/x, two ids of one name under two owners, give two Compose projects, two
// containers and two networks, since the fragment names its project (ADR-047 decision
// 31).
func TestTwoOwnersTwoProjects(t *testing.T) {
	t.Run("two owners give two Compose projects", func(t *testing.T) {
		var names []string
		for _, id := range []string{"a/x", "b/x"} {
			files, err := Render(input(id, "./x", "/site/aiops/remote/instances/"+id))
			if err != nil {
				t.Fatal(err)
			}
			var f struct {
				Name     string
				Services map[string]struct {
					ContainerName string `yaml:"container_name"`
				}
				Networks map[string]struct{ Name string }
			}
			if err := yaml.Unmarshal(files["compose.yaml"], &f); err != nil {
				t.Fatal(err)
			}
			if f.Name != Name(id) || f.Services["instance"].ContainerName != Name(id) || f.Networks["unit"].Name != Name(id) {
				t.Errorf("the fragment of %s names the project %q, the container %q and the network %q; want %s for each", id, f.Name, f.Services["instance"].ContainerName, f.Networks["unit"].Name, Name(id))
			}
			names = append(names, f.Name)
		}
		if names[0] == names[1] {
			t.Errorf("a/x and b/x share the project %s", names[0])
		}
	})
}

// With an allow-list the instance still has the network of the unit alone, and gains the
// address of the proxy and nothing else; the proxy binds nothing, publishes nothing, has the
// one routed network beside that of the unit, and drops what the instance drops (ADR-047,
// addition of 2026-12-23). The unit of the instance pulls in that of the proxy, which stops
// and restarts with it.
func TestRenderAllowList(t *testing.T) {
	in := input("acme/x", "./x", "/site/aiops/remote/instances/acme/x")
	plain, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	files, err := Render(allowList(in))
	if err != nil {
		t.Fatal(err)
	}
	type fragment struct{ Services, Networks map[string]map[string]any }
	var a, b fragment
	if err := errors.Join(yaml.Unmarshal(plain["compose.yaml"], &a), yaml.Unmarshal(files["compose.yaml"], &b)); err != nil {
		t.Fatal(err)
	}
	env := b.Services["instance"]["environment"].(map[string]any)
	if env["HTTPS_PROXY"] != "http://egress:3128" {
		t.Errorf("the instance has HTTPS_PROXY %v", env["HTTPS_PROXY"])
	}
	delete(env, "HTTPS_PROXY")
	if !yamlEqual(a.Services["instance"], b.Services["instance"]) || !yamlEqual(a.Networks["unit"], b.Networks["unit"]) {
		t.Errorf("the allow-list changes the instance to %v, or its network to %v", b.Services["instance"], b.Networks["unit"])
	}
	proxy := b.Services["egress"]
	for _, k := range []string{"volumes", "ports", "environment", "privileged", "restart"} {
		if _, ok := proxy[k]; ok {
			t.Errorf("the proxy sets %s", k)
		}
	}
	if !yamlEqual(proxy["networks"], []any{"unit", "routed"}) || proxy["user"] != "65532:65532" || !yamlEqual(proxy["cap_drop"], []any{"ALL"}) ||
		!yamlEqual(proxy["security_opt"], []any{"no-new-privileges:true"}) || !yamlEqual(proxy["entrypoint"], []any{"/aiops"}) || b.Networks["routed"]["internal"] != false {
		t.Errorf("the proxy is %v on %v", proxy, b.Networks["routed"])
	}
	for _, dir := range []string{"", "podman/"} {
		main, side := string(files[dir+Name("acme/x")+".service"]), string(files[dir+Proxy(Name("acme/x"))+".service"])
		if run := execStart(t, []byte(main)); strings.Count(run, "--network ") != 1 || !strings.Contains(run, " --env HTTPS_PROXY=http://egress:3128 ") ||
			!strings.Contains(main, " "+Proxy(Name("acme/x"))+".service\nAfter=") {
			t.Errorf("%s: the unit of the instance is\n%s", dir, main)
		}
		if run := execStart(t, []byte(side)); strings.Count(run, "--network ") != 2 || strings.Contains(run, "--mount") || strings.Contains(run, "--publish") ||
			!strings.Contains(side, "\nPartOf="+Name("acme/x")+".service\n") || strings.Contains(side, "[Install]") {
			t.Errorf("%s: the unit of the proxy is\n%s", dir, side)
		}
	}
}
