// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type body func(v fleettemplates.Values) (string, error)

func (b body) Body(_ context.Context, v fleettemplates.Values) (string, error) { return b(v) }

var spec = fleettemplates.Spec{Name: "host-logs", Feature: "hostLogs", Floor: "B", OptIn: true, Digest: "1", Receivers: []fleettemplates.Signal{"logs"},
	Fields: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"files":{"type":"array","items":{"type":"string"},"default":["/var/log/syslog"]}}}`)}

// contribution mounts a row that registers b.
func contribution(b body) conformance.Mount {
	return func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		p := kernel.Define(kernel.Plugin{ID: "test/host-logs", Inject: []kernel.Dep{kernel.Need(fleettemplates.Key)},
			Apply: func(c *kernel.Context, _ any) error { return fleettemplates.Key.Of(c).Register(c, spec, b) }})
		return conformance.Contribution(root.Plugin(p, nil)), root
	}
}

const good = `tail "logs" {
	files  = FILES
	labels = { fleet_collector_id = sys.env("AIOPS_AGENT_ID"), host_name = constants.hostname } // host_id passes through
	to     = [argument.logs.value]
}`

func sound(v fleettemplates.Values) (string, error) {
	return strings.Replace(good, "FILES", v.Fields["files"], 1), nil
}

// A template that keeps the contract passes the obligations half.
func TestObligationsPassOnASoundTemplate(t *testing.T) { conformance.Run(t, contribution(sound)) }

// A case more or less is another revision of the suite (ADR-060 decision 10).
func TestSuiteRevision(t *testing.T) {
	src, err := os.ReadFile("../definition.yaml")
	if err != nil {
		t.Fatal(err)
	}
	f, err := deftest.Parse(string(src))
	if err != nil || f.Suite != 1 || len(conformance.Obligations) != 6 || len(conformance.Guards) != 18 {
		t.Errorf("suite revision %d (%v) has %d obligations and %d guard cases; revision 1 is 6 and 18", f.Suite, err, len(conformance.Obligations), len(conformance.Guards))
	}
}

const flawEnv = "FLEETTEMPLATES_CONFORMANCE_FLAW"

var failLine = regexp.MustCompile(`(?m)^\s+\S+\.go:\d+: (\S+): `)

// A template with one flaw fails the cases of that flaw, with one line each, and no other. The
// suite runs in a child process, whose failure is the point.
func TestAFlawedTemplateFailsItsCase(t *testing.T) {
	calls := 0
	flaws := map[string]struct {
		b    body
		want []string
	}{
		"fails": {func(fleettemplates.Values) (string, error) { return "", errors.New("not implemented") },
			[]string{"fleettemplates/compose", "fleettemplates/stable", "fleettemplates/identity"}},
		"does not close": {func(v fleettemplates.Values) (string, error) {
			s, err := sound(v)
			return strings.TrimSuffix(s, "}"), err
		}, []string{"fleettemplates/compose", "fleettemplates/stable", "fleettemplates/identity"}},
		"counts": {func(v fleettemplates.Values) (string, error) {
			calls++
			s, err := sound(v)
			return s + strings.Repeat(" ", calls), err
		}, []string{"fleettemplates/stable"}},
		"no stamp": {func(v fleettemplates.Values) (string, error) {
			s, err := sound(v)
			return strings.Replace(s, "host_name", "name", 1), err
		}, []string{"fleettemplates/identity"}},
		"sets host_id": {func(v fleettemplates.Values) (string, error) {
			s, err := sound(v)
			return s + "\nrule \"x\" { target_label = \"host_id\" }", err
		}, []string{"fleettemplates/identity"}},
		"no receiver": {func(v fleettemplates.Values) (string, error) {
			s, err := sound(v)
			return strings.Replace(s, "argument.logs.value", "other", 1), err
		}, []string{"fleettemplates/identity"}},
	}
	if f := os.Getenv(flawEnv); f != "" {
		conformance.Run(t, contribution(flaws[f].b))
		return
	}
	for name, f := range flaws {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestAFlawedTemplateFailsItsCase$", "-test.count=1")
			cmd.Env = append(os.Environ(), flawEnv+"="+name)
			out, err := cmd.CombinedOutput()
			var got []string
			for _, m := range failLine.FindAllStringSubmatch(string(out), -1) {
				got = append(got, m[1])
			}
			if err == nil || !slices.Equal(got, f.want) {
				t.Errorf("the suite ended with %v and its failure lines name %v, want %v:\n%s", err, got, f.want, out)
			}
		})
	}
}
