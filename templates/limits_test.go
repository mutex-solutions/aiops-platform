// SPDX-License-Identifier: Apache-2.0

package templates_test

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/templates"
)

// An id segment holds at most 128 bytes (ADR-048 decision 29): NewData refuses the owner
// or the name of 129 bytes, and the id of 128 bytes is accepted, also with --contrib,
// whose effective id is contrib/<name>.
func TestIDSegmentBound(t *testing.T) {
	expectfail.Run(t, "NewData accepts an id segment of 129 bytes", func(t testing.TB) {
		for _, c := range []struct {
			name, owner, plugin string
			contrib, wantOK     bool
		}{
			{"owner 128", strings.Repeat("a", 128), "b", false, true},
			{"name 128", "a", strings.Repeat("b", 128), false, true},
			{"both 128", strings.Repeat("a", 128), strings.Repeat("b", 128), false, true},
			{"owner 129", strings.Repeat("a", 129), "b", false, false},
			{"name 129", "a", strings.Repeat("b", 129), false, false},
			{"contrib name 128", "a", strings.Repeat("b", 128), true, true},
			{"contrib owner 129", strings.Repeat("a", 129), "b", true, false},
		} {
			id := c.owner + "/" + c.plugin
			d, err := templates.NewData(id, "v0.3.0", c.contrib)
			if c.wantOK {
				if err != nil {
					t.Errorf("%s: NewData of a %d-byte id = %v, want the data", c.name, len(c.owner), err)
					continue
				}
				wantID, wantOwner := id, c.owner
				if c.contrib {
					wantID, wantOwner = "contrib/"+c.plugin, "contrib"
				}
				if d.ID != wantID || d.Owner != wantOwner || d.Name != c.plugin {
					t.Errorf("%s: NewData(%q, contrib=%t) = ID %q, Owner %q, Name %q; want %q, %q, %q", c.name, id, c.contrib, d.ID, d.Owner, d.Name, wantID, wantOwner, c.plugin)
				}
			} else if err == nil {
				t.Errorf("%s: NewData(%q, contrib=%t) accepted a segment of 129 bytes: %+v", c.name, id, c.contrib, d)
			}
		}
	})
}

// The remote Go form writes entrypoint ./<name>, a word of at most 128 bytes (ADR-048
// decision 28): a name of 126 bytes gives the 128-byte word and renders, one of 127
// gives 129 bytes and Render refuses it, and one of 128 gives 130 bytes and Render
// refuses it even though its segment is within the id bound. The default runtime (no
// Lang, Remote) is the remote Go form, and the generated names are not truncated.
func TestRemoteGoEntrypointWordBound(t *testing.T) {
	expectfail.Run(t, "Render accepts a remote Go entrypoint word longer than 128 bytes", func(t testing.TB) {
		for _, c := range []struct {
			name      string
			ownerLen  int
			pluginLen int
			wantOK    bool
		}{
			{"word 128", 4, 126, true},
			{"word 129", 4, 127, false},
			{"word 130", 4, 128, false},
			{"owner 128, word 128", 128, 126, true},
		} {
			owner, plugin := strings.Repeat("a", c.ownerLen), strings.Repeat("b", c.pluginLen)
			id := owner + "/" + plugin
			d, err := templates.NewData(id, "v0.3.0", false)
			if err != nil {
				t.Errorf("%s: NewData of a valid segment = %v", c.name, err)
				continue
			}
			d.Remote = true
			files, err := templates.Render("echoers", d)
			if c.wantOK {
				if err != nil {
					t.Errorf("%s: Render of the remote Go form = %v, want the files", c.name, err)
					continue
				}
				entry := "entrypoint: ./" + plugin + "\n"
				if !strings.Contains(string(files["plugin.yaml"]), entry) {
					t.Errorf("%s: plugin.yaml lacks the untruncated entrypoint %q:\n%s", c.name, entry, files["plugin.yaml"])
				}
				if _, ok := files["cmd/"+plugin+"/main.go"]; !ok {
					t.Errorf("%s: Render wrote no cmd/%s/main.go", c.name, plugin)
				}
			} else if err == nil || files != nil {
				t.Errorf("%s: Render of a %d-byte entrypoint word = %d files, %v; want a refusal and no files", c.name, c.pluginLen+2, len(files), err)
			}
		}
	})
}

// The Python form writes entrypoint "python -m <package>", a word of at most 128 bytes
// (ADR-048 decision 28), measured on the effective package name: owner_name with each
// hyphen as '_' after the contrib rewrite (ADR-061 decision 51). The 128-byte package
// renders, the 129-byte package is refused, both without --contrib and with it, where
// the owner becomes contrib.
func TestPythonEntrypointWordBound(t *testing.T) {
	expectfail.Run(t, "Render accepts a Python entrypoint package longer than 128 bytes", func(t testing.TB) {
		for _, c := range []struct {
			name                string
			ownerLen, pluginLen int
			contrib, wantOK     bool
		}{
			{"owner_name 128", 120, 7, false, true},
			{"owner_name 129", 121, 7, false, false},
			{"contrib_name 128", 4, 120, true, true},
			{"contrib_name 129", 4, 121, true, false},
		} {
			owner, plugin := strings.Repeat("a", c.ownerLen), strings.Repeat("b", c.pluginLen)
			id := owner + "/" + plugin
			d, err := templates.NewData(id, "v0.3.0", c.contrib)
			if err != nil {
				t.Errorf("%s: NewData = %v", c.name, err)
				continue
			}
			wantPkg := strings.ReplaceAll(d.Owner+"_"+d.Name, "-", "_")
			if d.PyPackage != wantPkg {
				t.Errorf("%s: PyPackage = %q, want %q", c.name, d.PyPackage, wantPkg)
			}
			d.Lang = "python"
			files, err := templates.Render("echoers", d)
			if c.wantOK {
				if err != nil {
					t.Errorf("%s: Render of a %d-byte Python package = %v, want the files", c.name, len(wantPkg), err)
					continue
				}
				entry := "entrypoint = \"python -m " + wantPkg + "\"\n"
				if !strings.Contains(string(files["plugin.toml"]), entry) {
					t.Errorf("%s: plugin.toml lacks the untruncated entrypoint %q:\n%s", c.name, entry, files["plugin.toml"])
				}
				if _, ok := files[wantPkg+"/__main__.py"]; !ok {
					t.Errorf("%s: Render wrote no %s/__main__.py", c.name, wantPkg)
				}
			} else if err == nil || files != nil {
				t.Errorf("%s: Render of a %d-byte Python package = %d files, %v; want a refusal and no files", c.name, len(wantPkg), len(files), err)
			}
		}
	})
}

// The entrypoint bound is of the selected form: the in-process Go form (the default
// runtime) writes no entrypoint, so segments of 128 bytes render it as they are, and a
// connector pack, which ignores the language and the runtime, renders them too even
// with Lang python and Remote set. Neither name is truncated.
func TestEntrypointWordsDoNotConstrainInprocGoOrConnector(t *testing.T) {
	owner, plugin := strings.Repeat("a", 128), strings.Repeat("b", 128)
	id := owner + "/" + plugin
	d, err := templates.NewData(id, "v0.3.0", false)
	if err != nil {
		t.Fatalf("NewData of a 128-byte id: %v", err)
	}
	for _, reg := range templates.Registries {
		d.Lang, d.Remote = "", false
		files, err := templates.Render(reg, d)
		if err != nil {
			t.Errorf("Render(%s) of the in-process Go form with 128-byte segments = %v", reg, err)
			continue
		}
		manifest := string(files["plugin.yaml"])
		if !strings.Contains(manifest, "id: "+id+"\n") || strings.Contains(manifest, "entrypoint:") || !strings.Contains(manifest, "runtimes: [inproc]") {
			t.Errorf("Render(%s): the in-process manifest is not the untruncated id with no entrypoint:\n%s", reg, manifest)
		}
		if !strings.Contains(string(files["go.mod"]), "module example.com/"+id+"\n") {
			t.Errorf("Render(%s): go.mod does not name the untruncated module of %d bytes:\n%s", reg, len(id), files["go.mod"])
		}
	}
	for _, c := range []struct {
		name   string
		lang   string
		remote bool
	}{
		{"default", "", false},
		{"python remote", "python", true},
	} {
		d.Lang, d.Remote = c.lang, c.remote
		files, err := templates.Render(templates.Connector, d)
		if err != nil {
			t.Errorf("Render(connector, %s) with 128-byte segments = %v", c.name, err)
			continue
		}
		manifest := string(files["plugin.yaml"])
		if !strings.Contains(manifest, "id: "+id+"\n") || strings.Contains(manifest, "entrypoint") || !strings.Contains(manifest, "runtimes: []") {
			t.Errorf("Render(connector, %s): the pack manifest is not the untruncated id with no entrypoint:\n%s", c.name, manifest)
		}
	}
}
