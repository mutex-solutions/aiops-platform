// SPDX-License-Identifier: Apache-2.0

// Package composer composes the configuration that a fleet serves to its agents, and holds the
// templates it is made of. It writes the configuration of the agent whose syntax module it links,
// and is the one package that does (U2); the module only parses here and evaluates nothing.
package composer

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/grafana/alloy/syntax/parser"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Release is the release of what Compose writes. A change of the output for an input that did not
// change raises it, in the same commit: it is in every composition key. TestRelease holds it to
// the output.
const Release = "1"

// writers is in every composition (04-c3-agent-fleet-gateway.md section 2.3). What differs from
// host to host is read from the environment of the agent, and the secret is a file of the host, so
// neither is ever served.
const writers = `prometheus.remote_write "fleet" {
	endpoint {
		url = sys.env("AIOPS_EDGE_URL") + "/api/v1/push"

		oauth2 {
			client_id          = sys.env("AIOPS_AGENT_ID")
			client_secret_file = "/etc/aiops-agent/client_secret"
			token_url          = sys.env("AIOPS_EDGE_URL") + "/oauth2/token"
			scopes             = ["metrics:write"]
		}
	}
}

loki.write "fleet" {
	endpoint {
		url = sys.env("AIOPS_EDGE_URL") + "/loki/api/v1/push"

		oauth2 {
			client_id          = sys.env("AIOPS_AGENT_ID")
			client_secret_file = "/etc/aiops-agent/client_secret"
			token_url          = sys.env("AIOPS_EDGE_URL") + "/oauth2/token"
			scopes             = ["logs:write"]
		}
	}
}

otelcol.auth.oauth2 "fleet" {
	client_id          = sys.env("AIOPS_AGENT_ID")
	client_secret_file = "/etc/aiops-agent/client_secret"
	token_url          = sys.env("AIOPS_EDGE_URL") + "/oauth2/token"
	scopes             = ["traces:write", "metrics:write", "logs:write"]
}

otelcol.exporter.otlphttp "fleet" {
	traces_endpoint  = sys.env("AIOPS_EDGE_URL") + "/v1/traces"
	metrics_endpoint = sys.env("AIOPS_EDGE_URL") + "/otlp/v1/metrics"
	logs_endpoint    = sys.env("AIOPS_EDGE_URL") + "/otlp/v1/logs"

	client {
		endpoint = sys.env("AIOPS_EDGE_URL")
		auth     = otelcol.auth.oauth2.fleet.handler
	}
}

pyroscope.write "fleet" {
	endpoint {
		url = sys.env("AIOPS_EDGE_URL")

		oauth2 {
			client_id          = sys.env("AIOPS_AGENT_ID")
			client_secret_file = "/etc/aiops-agent/client_secret"
			token_url          = sys.env("AIOPS_EDGE_URL") + "/oauth2/token"
			scopes             = ["profiles:write"]
		}
	}
}
`

// receiver is what the writer of a signal exports.
func receiver(s fleettemplates.Signal) string {
	switch s {
	case fleettemplates.Metrics:
		return "prometheus.remote_write.fleet.receiver"
	case fleettemplates.Logs:
		return "loki.write.fleet.receiver"
	case fleettemplates.OTLP:
		return "otelcol.exporter.otlphttp.fleet.input"
	}
	return "pyroscope.write.fleet.receiver"
}

// Parse reads a configuration, or the body of a block, with the parser of the agent.
func Parse(text string) error {
	_, err := parser.ParseFile("composed", []byte(text))
	return err
}

// word reports whether s may be the architecture of a host or the version of its agent.
func word(s string) bool {
	return len(s) <= 64 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789._-") == ""
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Compose implements fleettemplates.Registry. It is a pure function of in and of the templates
// that in.Composer names.
func (r *registry) Compose(ctx context.Context, in fleettemplates.Input) (fleettemplates.Output, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return fleettemplates.Output{}, kernel.ErrInactive
	}
	defer leave()
	rows, version := r.set()
	switch {
	case in.Composer != version:
		return fleettemplates.Output{}, fleettemplates.ErrStale
	case !in.Tier.Valid() || in.OS != "linux" && in.OS != "windows" || !word(in.Arch) || !word(in.AgentMinor) || in.Key() == "":
		return fleettemplates.Output{}, fmt.Errorf("%w: tier %q, os %q, arch %q, agent %q", fleettemplates.ErrInput, in.Tier, in.OS, in.Arch, in.AgentMinor)
	}
	// The highest priority first, and the first given on a tie.
	pipelines := slices.Clone(in.Pipelines)
	slices.SortStableFunc(pipelines, func(a, b fleettemplates.Selected) int {
		return cmp.Compare(b.Document.Metadata.Priority, a.Document.Metadata.Priority)
	})
	var out strings.Builder
	out.WriteString(writers)
	monitored := false
	for _, w := range rows {
		values, on, err := w.values(pipelines, in)
		if err == nil && !on {
			continue
		}
		var body string
		if err == nil {
			body, err = r.body(ctx, w, values)
		}
		if err != nil {
			return fleettemplates.Output{}, fmt.Errorf("the template %s: %w", w.spec.Name, err)
		}
		monitored = monitored || w.spec.Name == fleettemplates.SelfMonitoring
		declare(&out, w.spec, body)
	}
	if !monitored { // it is not registered, or its floor is above the tier
		return fleettemplates.Output{}, fleettemplates.ErrSelfMonitoring
	}
	if err := Parse(out.String()); err != nil {
		return fleettemplates.Output{}, fmt.Errorf("the composition does not parse: %w", err)
	}
	return fleettemplates.NewOutput(out.String()), nil
}

// values returns what the template is called with, and whether it is on: the block of the first
// of pipelines that states its feature key, whole, or its defaults.
func (w *row) values(pipelines []fleettemplates.Selected, in fleettemplates.Input) (fleettemplates.Values, bool, error) {
	var stated fleettemplates.Feature
	for _, p := range pipelines {
		if b := p.Document.Features[w.spec.Feature]; b != nil {
			stated = b
			break
		}
	}
	block, err := w.block(stated)
	if err != nil || !w.spec.On(block, in.Tier) {
		return fleettemplates.Values{}, false, err
	}
	v := fleettemplates.Values{Fields: map[string]string{}, OS: in.OS, Arch: in.Arch, Tier: in.Tier}
	for name, value := range block {
		if name == fleettemplates.Enabled || name == fleettemplates.OptIn {
			continue
		}
		if v.Fields[name], err = Literal(value); err != nil {
			return fleettemplates.Values{}, false, fmt.Errorf("%s: %w", name, err)
		}
	}
	return v, true, nil
}

// declare writes the block of a template, with an argument for each of its receivers, and one
// instance of it. The prefix keeps the name of the block apart from every name of the agent.
func declare(out *strings.Builder, s fleettemplates.Spec, body string) {
	name := "fleet_" + strings.ReplaceAll(s.Name, "-", "_")
	fmt.Fprintf(out, "\ndeclare %q {\n", name)
	for _, r := range s.Receivers {
		fmt.Fprintf(out, "\targument %q { }\n", string(r))
	}
	fmt.Fprintf(out, "\n%s\n}\n\n%s \"default\" {\n", strings.TrimRight(body, "\n"), name)
	for _, r := range s.Receivers {
		fmt.Fprintf(out, "\t%s = %s\n", r, receiver(r))
	}
	out.WriteString("}\n")
}

// Literal returns v, a value of a block, as a literal of the configuration. The escapes of a Go
// string are those of the syntax, so a string cannot end its literal, whatever it holds.
func Literal(v any) (string, error) {
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	case string:
		if !utf8.ValidString(x) {
			return "", errors.New("a string is no UTF-8")
		}
		return strconv.Quote(x), nil
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			var err error
			if parts[i], err = Literal(e); err != nil {
				return "", err
			}
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case map[string]any:
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(x)) {
			e, err := Literal(x[k])
			if err != nil {
				return "", err
			}
			key := strconv.Quote(k)
			if k == "" || key != `"`+k+`"` { // the parser keeps a quoted name as it is written
				return "", fmt.Errorf("the name %q of a member needs an escape", k)
			}
			parts = append(parts, key+" = "+e)
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	}
	return "", fmt.Errorf("a %T is no value", v)
}
