// SPDX-License-Identifier: Apache-2.0

package fleettemplatehostlogs_test

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	fleettemplatehostlogs "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-logs"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "write the golden files")

// The row passes the obligations half.
func TestConformance(t *testing.T) { conformance.Run(t, MountFleettemplates) }

// MountFleettemplates is the mount that step 5 of plugin check looks up by its name.
func MountFleettemplates(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(fleettemplatehostlogs.Plugin, nil)), root
}

// registered returns what the row registers.
func registered(t *testing.T) (fleettemplates.Spec, fleettemplates.Template) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, fleettemplatehostlogs.Plugin)
	s, x, ok := rec.Contribution("host-logs")
	if !ok {
		t.Fatal("the row registers no host-logs")
	}
	return s, x
}

type point struct {
	tier    fleettemplates.Tier
	os      string
	journal bool
	files   string // the literal of the list
}

const (
	noFiles = "[]"
	files   = `["/var/log/app/*.log", "/srv/\"a, b\"/[c]\n.log"]`
)

// bodies returns the body of the template on each tier and each system, with the journal and
// without, with files and without.
func bodies(t *testing.T) map[point]string {
	t.Helper()
	_, x := registered(t)
	out := map[point]string{}
	for _, tier := range []fleettemplates.Tier{fleettemplates.TierA, fleettemplates.TierB, fleettemplates.TierC} {
		for _, os := range []string{"linux", "windows"} {
			for _, journal := range []bool{true, false} {
				for _, list := range []string{noFiles, files} {
					b, err := x.Body(t.Context(), fleettemplates.Values{OS: os, Arch: "amd64", Tier: tier,
						Fields: map[string]string{"journal": strconv.FormatBool(journal), "files": list}})
					if err != nil {
						t.Fatal(err)
					}
					out[point{tier, os, journal, list}] = b
				}
			}
		}
	}
	return out
}

// golden is the file of the point at: the tier changes nothing, and no file is read on Windows. On
// Linux the change-evidence stages are on at each point, and without the journal they are all that
// reads it (04-c3-agent-fleet-gateway.md A11).
func golden(at point) string {
	name := at.os
	if at.journal {
		name += "-journal"
	}
	if at.files != noFiles && at.os == "linux" {
		name += "-files"
	}
	return name
}

// The Spec is the row of the table of 04-c3-agent-fleet-gateway.md section 2.4, and the body on
// each point is its golden file.
func TestGoldens(t *testing.T) {
	s, _ := registered(t)
	if s.Feature != "hostLogs" || s.Floor != fleettemplates.TierC || !s.Default || s.OptIn {
		t.Errorf("the Spec is %+v", s)
	}
	for at, got := range bodies(t) {
		file := filepath.Join("testdata", golden(at)+".alloy")
		if *update {
			if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(file); err != nil || string(want) != got {
			t.Errorf("%v is not %s (%v):\n%s", at, file, err, got)
		}
	}
}

// The identity of a host that a sender set passes through: no template names it
// (04-c3-agent-fleet-gateway.md section 2.8).
func TestNoTemplateNamesHostID(t *testing.T) {
	for at, body := range bodies(t) {
		if strings.Contains(body, "host_id") || strings.Contains(body, "host.id") {
			t.Errorf("%v names host_id:\n%s", at, body)
		}
	}
}

// Each rule that writes a stamp reads the label that it writes and matches only where it is absent,
// and nothing reaches the writer beside those rules.
func TestStampIsAddOnly(t *testing.T) {
	for at, body := range bodies(t) {
		for label, value := range map[string]string{"fleet_collector_id": `sys.env("AIOPS_AGENT_ID")`, "host_name": "constants.hostname"} {
			rule := "\t\tsource_labels = [\"" + label + "\"]\n\t\tregex         = \"^$\"\n\t\ttarget_label  = \"" + label + "\"\n\t\treplacement   = " + value + "\n"
			if strings.Count(body, rule) != 1 || strings.Count(body, `"`+label+`"`) != 2 {
				t.Errorf("%v has a rule that does more with %s than to add it:\n%s", at, label, body)
			}
		}
		for _, signal := range []string{"logs"} {
			stamped := `.relabel "identity" {` + "\n\tforward_to = [argument." + signal + ".value]\n"
			if !strings.Contains(body, stamped) || strings.Count(body, "argument."+signal+".value") != 1 {
				t.Errorf("%v sends the writer %s more than what was stamped:\n%s", at, signal, body)
			}
		}
	}
}

// The secret of the agent lies in a file. The agent runs as root and compares the text of a
// path that a glob matched with the exclusion, so each other path of that file has to be in it
// too: /proc/1/root leads to every file of the host. A link that a user of the host makes in a
// directory that is tailed is a path of its own, which no exclusion holds; the template and
// 04-c3-agent-fleet-gateway.md section 2.4 say so.
func TestTheDirectoryOfTheAgentIsNotRead(t *testing.T) {
	excluded := regexp.MustCompile(`"__path__" = ("(?:[^"\\]|\\.)*"), "__path_exclude__" = "\{([^{}"*]+)\}/\*\*" \}`)
	packages := regexp.MustCompile(`"__path__" = "/var/log/(dpkg|dnf\.rpm|dnf5)\.log" \}`) // names no glob
	for at, body := range bodies(t) {
		body = packages.ReplaceAllString(body, "}")
		globs := excluded.FindAllStringSubmatch(body, -1)
		if n := strings.Count(body, `"__path__" = `); n != len(globs) || n != 2 && at.os == "linux" && at.files != noFiles {
			t.Errorf("%v has %d globs and %d exclusions:\n%s", at, n, len(globs), body)
		}
		for _, g := range globs {
			for _, path := range []string{"/etc/aiops-agent/client_secret", "/proc/1/root/etc/aiops-agent/client_secret", "/proc/self/root/etc/aiops-agent/client_secret",
				"/proc/1/cwd/etc/aiops-agent/client_secret", "/dev/fd/3", "/sys/kernel/notes"} {
				if !slices.ContainsFunc(strings.Split(g[2], ","), func(dir string) bool { return strings.HasPrefix(path, dir+"/") }) {
					t.Errorf("%v: the glob %s reads %s, which %s does not leave out", at, g[1], path, g[2])
				}
			}
		}
	}
}

// A document that names a file of those three trees is refused, and one of any other place is not.
func TestAGlobOfTheSystemIsRefused(t *testing.T) {
	s, _ := registered(t)
	v, err := plugin.NewValidator(s.Fields)
	if err != nil {
		t.Fatal(err)
	}
	for glob, ok := range map[string]bool{
		"/var/log/app/*.log": true, "/srv/proc/a.log": true, "/processes/a.log": true, "/device.log": true,
		"/p": true, "/pr/a": true, "/pro/a": true, "/prod/a": true, "/s/a": true, "/sy/a": true, "/syslog": true, "/d/a": true, "/de/a": true, "/data/a": true, "/{var,srv}/*.log": true,
		"/proc/1/root/etc/aiops-agent/client_secret": false, "/proc": false, "/sys/**": false, "/dev/fd/*": false, "var/log/a.log": false,
	} {
		if err := v.Validate(map[string]any{"files": []any{glob}}); (err == nil) != ok {
			t.Errorf("the file %s: %v, want it taken: %v", glob, err, ok)
		}
	}
}

// A text that is no list of strings fails the call, and is never written.
func TestFilesThatAreNoList(t *testing.T) {
	_, x := registered(t)
	for _, list := range []string{"", "[", `["a"`, `["a]`, "[1]", "null", `{"a" = 1}`} {
		if b, err := x.Body(t.Context(), fleettemplates.Values{OS: "linux", Tier: "A", Fields: map[string]string{"journal": "true", "files": list}}); err == nil {
			t.Errorf("the files %q give a body:\n%s", list, b)
		}
	}
}
