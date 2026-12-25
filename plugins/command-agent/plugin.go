// SPDX-License-Identifier: Apache-2.0

// Package commandagent is the row command-agent of aiops-cli: the commands agent render and
// agent check (ADR-061 decisions 89 and 90). Each resolves its paths against the working
// directory, calls the method Agent of the operations library, which runs the profile
// agent-host in this process, and prints what it answers. For the profile agent-k8s agent render
// prints the values of the agent chart instead, which internal/cluster writes (ADR-005 decision 5).
package commandagent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/mutex-solutions/aiops-platform/plugins/command-agent/internal/cluster"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-agent"

// The agent profiles that agent render runs; agent check runs the first.
const (
	profile = "agent-host"
	k8s     = "agent-k8s"
)

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(operations.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		ops, r := operations.Key.Of(c), commands.Key.Of(c)
		return errors.Join(r.Register(c, renderSpec(), command{ops, render}), r.Register(c, checkSpec(), command{ops, check}))
	},
})

type command struct {
	ops operations.Operations
	run func(context.Context, operations.Operations, commands.Invocation) error
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := x.run(ctx, x.ops, inv)
	if errors.Is(err, operations.ErrUsage) {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	return err
}

const (
	files  = "a features document, in YAML or JSON; the highest priority wins for each feature (default: the defaults of the templates)"
	system = "<linux|windows>"
	arches = "<amd64|arm64>"
)

func renderSpec() commands.Spec {
	return commands.Spec{Path: []string{"agent", "render"}, Summary: "Print the configuration that a fleet serves to the agent of a host, or the values of the agent chart for a cluster, for features documents and a tier.",
		Flags: []commands.Flag{
			{Name: "profile", Kind: commands.String, Value: "<agent-host|agent-k8s>", Default: profile, Usage: "what the agent runs on"},
			{Name: "f", Kind: commands.List, Value: "<file>", Usage: files},
			{Name: "tier", Kind: commands.String, Value: "<A|B|C>", Usage: "the tier of the host; this or --facts; for a cluster that of its lowest node, C where it is not given"},
			{Name: "os", Kind: commands.String, Value: system, Usage: "the system of the host (default: linux)"},
			{Name: "arch", Kind: commands.String, Value: arches, Usage: "the architecture of the host (default: amd64)"},
			{Name: "facts", Kind: commands.String, Value: "<file>", Usage: "the facts file of a host, /run/aiops-agent/facts.env, which says its tier and its architecture"},
			{Name: "edge-url", Kind: commands.String, Value: "<url>", Usage: "with agent-k8s: where the agents of the cluster reach the gateway, an https address"},
			{Name: "cluster", Kind: commands.String, Value: "<name>", Usage: "with agent-k8s: the name of the cluster"},
			{Name: "ca", Kind: commands.String, Value: "<file>", Usage: "with agent-k8s: the authorities of the certificate of the gateway, in PEM (default: those of the system)"},
		}}
}

func checkSpec() commands.Spec {
	return commands.Spec{Path: []string{"agent", "check"}, Summary: "Have the agent validate the configuration of features documents on each tier and system.",
		Flags: []commands.Flag{
			{Name: "agent", Kind: commands.String, Value: "<file>", Required: true, Usage: "the agent's own binary, of the version that a fleet serves"},
			{Name: "f", Kind: commands.List, Value: "<file>", Usage: files},
			{Name: "tier", Kind: commands.List, Value: "<A|B|C>", Usage: "a tier (default: the three)"},
			{Name: "os", Kind: commands.List, Value: system, Usage: "a system (default: the two)"},
			{Name: "arch", Kind: commands.String, Value: arches, Default: "amd64", Usage: "the architecture of the hosts"},
		}}
}

// abs resolves p against the working directory of the invocation; "" stays "".
func abs(inv commands.Invocation, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(inv.Dir, p)
}

func request(inv commands.Invocation) operations.AgentRequest {
	q := operations.AgentRequest{Caller: operations.Caller{Env: inv.Env, Progress: inv.Err}, Home: inv.Home, Profile: profile}
	for _, f := range inv.List("f") {
		q.Files = append(q.Files, abs(inv, f))
	}
	return q
}

func render(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	q := request(inv)
	tier, system, arch := inv.Value("tier"), inv.Value("os"), inv.Value("arch")
	q.Facts = abs(inv, inv.Value("facts"))
	switch q.Profile = inv.Value("profile"); {
	case q.Profile == k8s && q.Facts+system+arch != "":
		return fmt.Errorf("%w: --facts, --os and --arch are of a host", commands.ErrUsage)
	case q.Profile == k8s:
		q.Points = []operations.AgentPoint{{Tier: cmp.Or(tier, "C"), OS: "linux", Arch: "amd64"}}
		return cluster.Render(ctx, ops, q, inv, abs(inv, inv.Value("ca")))
	case q.Profile != profile:
		return fmt.Errorf("%w: --profile %q is not %s or %s", commands.ErrUsage, q.Profile, profile, k8s)
	case inv.Value("edge-url")+inv.Value("cluster")+inv.Value("ca") != "":
		return fmt.Errorf("%w: --edge-url, --cluster and --ca are of --profile %s", commands.ErrUsage, k8s)
	case q.Facts != "" && tier+system+arch != "":
		return fmt.Errorf("%w: --facts says the tier, the system and the architecture of the host", commands.ErrUsage)
	case q.Facts == "" && tier == "":
		return fmt.Errorf("%w: --tier, or --facts of a host, is required", commands.ErrUsage)
	case q.Facts == "":
		q.Points = []operations.AgentPoint{{Tier: tier, OS: cmp.Or(system, "linux"), Arch: cmp.Or(arch, "amd64")}}
	}
	cs, err := ops.Agent(ctx, q)
	for _, c := range cs {
		fmt.Fprint(inv.Out, c.Content)
	}
	return err
}

func check(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	q := request(inv)
	q.Binary = abs(inv, inv.Value("agent"))
	if q.Binary == "" {
		return fmt.Errorf("%w: --agent names no file", commands.ErrUsage)
	}
	tiers, systems := inv.List("tier"), inv.List("os")
	if len(tiers) == 0 {
		tiers = []string{"A", "B", "C"}
	}
	if len(systems) == 0 {
		systems = []string{"linux", "windows"}
	}
	for _, t := range tiers {
		for _, s := range systems {
			q.Points = append(q.Points, operations.AgentPoint{Tier: t, OS: s, Arch: inv.Value("arch")})
		}
	}
	cs, err := ops.Agent(ctx, q)
	if err != nil {
		return err
	}
	refused := 0
	for _, c := range cs {
		host := fmt.Sprintf("tier %s, %s, %s", c.Tier, c.OS, c.Arch)
		if c.Refusal == "" {
			fmt.Fprintf(inv.Out, "%s: accepted %s\n", host, c.Hash)
			continue
		}
		refused++
		fmt.Fprintf(inv.Err, "%s: refused:\n%s\n", host, c.Refusal)
	}
	if refused > 0 {
		return fmt.Errorf("the agent refuses %d of %d configurations", refused, len(cs))
	}
	return nil
}
