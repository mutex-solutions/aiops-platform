// SPDX-License-Identifier: Apache-2.0

// Package commandfleet is the row command-fleet of aiops-stack-cli, the commands of an operator
// of the fleet (ADR-068 decisions 28 and 36): agent token create and revoke, agent list, agent
// revoke, agent features apply, history and restore, and service-token create and revoke. Each calls the management
// API of a site, aiops.fleet.v1, as the caller that its token names. A token that a command makes
// is all that it prints on stdout, once.
//
// This file holds the row and its commands, and internal/site the call.
package commandfleet

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/mutex-solutions/aiops-platform/plugins/command-fleet/internal/site"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	fleetv1 "github.com/mutex-solutions/aiops-platform/sdk/remote/api/fleet/v1"
)

// ID is the plugin id.
const ID = "aiops/command-fleet"

// Config is where the site is and who calls it, for a profile whose operator does not say it in
// the environment (AIOPS_API_URL, AIOPS_API_TOKEN), which goes first.
type Config struct {
	// URL is the base address of the public listener of the site: https, or http on this host.
	URL string `json:"url"`
	// TokenFile is the absolute path of the file that holds the token of the operator, read at
	// each call.
	TokenFile string `json:"tokenFile" title:"Operator token file" description:"Absolute path of the file containing the operator's API token, read for each call." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if cfg.TokenFile != "" && !filepath.IsAbs(cfg.TokenFile) {
			return errors.New("command-fleet: tokenFile is no absolute path")
		}
		if cfg.URL == "" {
			return nil
		}
		if _, err := signin.Address(cfg.URL); err != nil {
			return fmt.Errorf("command-fleet: url: %w", err)
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := commands.Key.Of(c)
		for _, x := range specs() {
			if err := r.Register(c, x.spec, command{site.Client{Site: signin.Site{Dial: dialer.Key.Of(c), URL: cfg.URL, TokenFile: cfg.TokenFile}}, x.run}); err != nil {
				return err
			}
		}
		return nil
	},
})

type entry struct {
	spec commands.Spec
	run  func(context.Context, site.Client, commands.Invocation) error
}

func specs() []entry {
	text := func(name, value, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Usage: usage}
	}
	required := func(f commands.Flag) commands.Flag { f.Required = true; return f }
	return []entry{
		{commands.Spec{Path: []string{"agent", "list"}, Summary: "List the agents of the fleet, or show one with the lines of its secrets.", Args: []string{"[<agent id>]"}, Max: 1}, list},
		{commands.Spec{Path: []string{"agent", "revoke"}, Summary: "End an agent and every secret of it for good, or one line of its secrets.", Args: []string{"<agent id>"}, Min: 1, Max: 1, Flags: []commands.Flag{
			text("line", "<n>", "end this line of secrets alone, as agent list <agent id> numbers it; the agent stays"),
			{Name: "older", Kind: commands.Bool, Usage: "with --line: end the older of the two secrets of the line"},
		}}, revoke},
		{commands.Spec{Path: []string{"agent", "token", "create"}, Summary: "Make a bootstrap token, with which hosts enrol, and print it once.", Flags: []commands.Flag{
			{Name: "ttl", Kind: commands.String, Value: "<duration>", Default: "1h", Usage: "how long the token may be used"},
			{Name: "uses", Kind: commands.String, Value: "<n>", Default: "1", Usage: "how many enrolments it may be used for"},
			text("cidr", "<prefix>", "the addresses that it may be used from (default: any)"),
			{Name: "attr", Kind: commands.List, Value: "<name>=<value>", Usage: "an attribute of each agent that enrols with it"},
		}}, createBootstrap},
		{commands.Spec{Path: []string{"agent", "token", "revoke"}, Summary: "End a bootstrap token; the agents that enrolled with it stay.", Args: []string{"<token id>"}, Min: 1, Max: 1}, revokeBootstrap},
		{commands.Spec{Path: []string{"agent", "features", "apply"}, Summary: "Publish features documents, each as the next revision of the pipeline that it names.", Flags: []commands.Flag{
			required(commands.Flag{Name: "f", Kind: commands.List, Value: "<file>", Usage: "a features document, in YAML or JSON; - is stdin"}),
			{Name: "validate-only", Kind: commands.Bool, Usage: "check the documents against the fleet and publish nothing"},
			{Name: "disabled", Kind: commands.Bool, Usage: "publish the documents switched off, so that they select no agent"},
		}}, apply},
		{commands.Spec{Path: []string{"agent", "features", "history"}, Summary: "List the revisions of a pipeline, the newest first.", Args: []string{"<pipeline>"}, Min: 1, Max: 1}, history},
		{commands.Spec{Path: []string{"agent", "features", "restore"}, Summary: "Publish an older revision of a pipeline again, as its next one.", Args: []string{"<pipeline>", "<revision>"}, Min: 2, Max: 2, Flags: []commands.Flag{
			{Name: "validate-only", Kind: commands.Bool, Usage: "check the revision against the fleet and publish nothing"},
		}}, restore},
		{commands.Spec{Path: []string{"service-token", "create"}, Summary: "Make a service token, with which a program reads telemetry, and print it once.", Flags: []commands.Flag{
			required(text("name", "<name>", "the name of the program, which is the subject of the token")),
			required(commands.Flag{Name: "scope", Kind: commands.List, Value: "<scope>", Usage: "what the token may do: read scopes such as metrics:read, or metrics:write alone"}),
			text("life", "<duration>", "how long the token lives (default: 8760h)"),
		}}, createService},
		{commands.Spec{Path: []string{"service-token", "revoke"}, Summary: "End a service token.", Args: []string{"<token id>"}, Min: 1, Max: 1}, revokeService},
	}
}

type command struct {
	client site.Client
	run    func(context.Context, site.Client, commands.Invocation) error
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return x.run(ctx, x.client, inv)
}

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{commands.ErrUsage}, a...)...)
}

// count reads the value of a flag, a whole number from 1.
func count(inv commands.Invocation, name string) (int32, error) {
	n, err := strconv.ParseInt(inv.Value(name), 10, 32)
	if err != nil || n < 1 {
		return 0, usage("--%s %q is no number from 1", name, inv.Value(name))
	}
	return int32(n), nil
}

// seconds reads the value of a flag, a duration of a second or more.
func seconds(inv commands.Invocation, name string) (int64, error) {
	d, err := time.ParseDuration(inv.Value(name))
	if err != nil || d < time.Second {
		return 0, usage("--%s %q is no duration of a second or more, such as 90m or 720h", name, inv.Value(name))
	}
	return int64(d / time.Second), nil
}

// plain is s for a terminal: what an agent reports of itself is in it.
func plain(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(s)
	}
	return cmp.Or(s, "-")
}

func list(ctx context.Context, c site.Client, inv commands.Invocation) error {
	if len(inv.Args) == 1 {
		var one fleetv1.GetAgentReply
		if err := c.Call(ctx, inv, fleetv1.FleetService_GetAgent_FullMethodName, &fleetv1.GetAgentRequest{Id: inv.Args[0]}, &one); err != nil {
			return err
		}
		b, err := protojson.Marshal(&one)
		if err != nil {
			return err
		}
		var out bytes.Buffer // protojson varies its spaces on purpose
		if err := json.Indent(&out, b, "", "  "); err != nil {
			return err
		}
		_, err = fmt.Fprintln(inv.Out, out.String())
		return err
	}
	w := tabwriter.NewWriter(inv.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tKIND\tSTATE\tVERSION\tCONFIG\tLAST SEEN")
	for r := (&fleetv1.ListAgentsRequest{PageSize: 500}); ; {
		var page fleetv1.ListAgentsReply
		if err := c.Call(ctx, inv, fleetv1.FleetService_ListAgents_FullMethodName, r, &page); err != nil {
			return err
		}
		for _, a := range page.GetAgents() {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", plain(a.GetId()), plain(a.GetName()), plain(a.GetKind()), state(a), plain(a.GetVersion()), plain(a.GetConfigState()), plain(a.GetLastSeen()))
		}
		if r.PageToken = page.GetNextPageToken(); r.PageToken == "" {
			return w.Flush()
		}
	}
}

func state(a *fleetv1.Agent) string {
	switch {
	case a.GetRevoked():
		return "revoked"
	case a.GetLastSeen() == "" && a.GetKind() == string(fleet.Cluster): // its collectors send data and no sign of life (ADR-005)
		return "enrolled"
	case a.GetLastSeen() == "":
		return "never seen"
	case a.GetInactive():
		return "inactive"
	}
	return "active"
}

func revoke(ctx context.Context, c site.Client, inv commands.Invocation) error {
	r := &fleetv1.RevokeAgentRequest{Id: inv.Args[0], Older: inv.Bool("older")}
	said := "the agent " + r.Id + " is revoked"
	if inv.Value("line") != "" {
		n, err := count(inv, "line")
		if err != nil {
			return err
		}
		r.Line, said = n, fmt.Sprintf("the line %d of the agent %s has ended", n, r.Id)
		if r.Older {
			said = fmt.Sprintf("the older secret in the line %d of the agent %s has ended", n, r.Id)
		}
	} else if r.Older {
		return usage("--older needs --line")
	}
	return c.Do(ctx, inv, fleetv1.FleetService_RevokeAgent_FullMethodName, r, &fleetv1.RevokeAgentReply{}, said)
}

func createBootstrap(ctx context.Context, c site.Client, inv commands.Invocation) error {
	r := &fleetv1.CreateBootstrapTokenRequest{Cidr: inv.Value("cidr"), Attributes: map[string]string{}}
	var err error
	if r.TtlSeconds, err = seconds(inv, "ttl"); err != nil {
		return err
	}
	if r.MaxUses, err = count(inv, "uses"); err != nil {
		return err
	}
	for _, a := range inv.List("attr") {
		name, value, ok := strings.Cut(a, "=")
		if !ok || name == "" {
			return usage("--attr %q is not <name>=<value>", a)
		}
		r.Attributes[name] = value
	}
	var made fleetv1.CreateBootstrapTokenReply
	if err := c.Call(ctx, inv, fleetv1.FleetService_CreateBootstrapToken_FullMethodName, r, &made); err != nil {
		return err
	}
	return secret(inv, made.GetToken(), "the bootstrap token %s may be used %d times until %s, and is shown this once", made.GetId(), r.MaxUses, made.GetExpiresAt())
}

func revokeBootstrap(ctx context.Context, c site.Client, inv commands.Invocation) error {
	return c.Do(ctx, inv, fleetv1.FleetService_RevokeBootstrapToken_FullMethodName, &fleetv1.RevokeBootstrapTokenRequest{Id: inv.Args[0]}, &fleetv1.RevokeBootstrapTokenReply{},
		"the bootstrap token "+inv.Args[0]+" has ended")
}

func createService(ctx context.Context, c site.Client, inv commands.Invocation) error {
	r := &fleetv1.CreateServiceTokenRequest{Name: inv.Value("name"), Scopes: inv.List("scope")}
	if inv.Value("life") != "" {
		var err error
		if r.LifeSeconds, err = seconds(inv, "life"); err != nil {
			return err
		}
	}
	var made fleetv1.CreateServiceTokenReply
	if err := c.Call(ctx, inv, fleetv1.FleetService_CreateServiceToken_FullMethodName, r, &made); err != nil {
		return err
	}
	return secret(inv, made.GetToken(), "the service token %s of %s lives until %s, and is shown this once", made.GetId(), r.Name, made.GetExpiresAt())
}

func revokeService(ctx context.Context, c site.Client, inv commands.Invocation) error {
	return c.Do(ctx, inv, fleetv1.FleetService_RevokeServiceToken_FullMethodName, &fleetv1.RevokeServiceTokenRequest{Id: inv.Args[0]}, &fleetv1.RevokeServiceTokenReply{},
		"the service token "+inv.Args[0]+" has ended; the gateway refuses it from its next render on")
}

// secret prints the token alone on stdout, so that a pipe or a file takes it, and the rest on stderr.
func secret(inv commands.Invocation, token, format string, a ...any) error {
	if _, err := fmt.Fprintln(inv.Out, token); err != nil {
		return fmt.Errorf("the token was made and not printed: revoke it: %w", err)
	}
	fmt.Fprintf(inv.Err, format+"\n", a...)
	return nil
}

func apply(ctx context.Context, c site.Client, inv commands.Invocation) error {
	docs := make([][]byte, len(inv.List("f")))
	for i, name := range inv.List("f") { // all of them before the first call
		b, err := read(inv, name)
		if err == nil {
			docs[i], err = documentJSON(b)
		}
		if err != nil {
			return fmt.Errorf("the features document %s: %w", name, err)
		}
	}
	for i, name := range inv.List("f") {
		r := &fleetv1.PutPipelineRequest{Document: string(docs[i]), Disabled: inv.Bool("disabled"), ValidateOnly: inv.Bool("validate-only")}
		var made fleetv1.PutPipelineReply
		if err := c.Call(ctx, inv, fleetv1.FleetService_PutPipeline_FullMethodName, r, &made); err != nil {
			return fmt.Errorf("the features document %s: %w", name, err)
		}
		if err := said(inv, made.GetPipeline(), r.ValidateOnly); err != nil {
			return err
		}
	}
	return nil
}

func history(ctx context.Context, c site.Client, inv commands.Invocation) error {
	w := tabwriter.NewWriter(inv.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "REVISION\tOPERATION\tENABLED\tAUTHOR\tPUBLISHED")
	for r := (&fleetv1.ListRevisionsRequest{Name: inv.Args[0], PageSize: 100}); ; {
		var page fleetv1.ListRevisionsReply
		if err := c.Call(ctx, inv, fleetv1.FleetService_ListRevisions_FullMethodName, r, &page); err != nil {
			return err
		}
		for _, p := range page.GetRevisions() {
			fmt.Fprintf(w, "%d\t%s\t%t\t%s\t%s\n", p.GetRevision(), plain(p.GetOperation()), !p.GetDisabled(), plain(p.GetAuthor()), plain(p.GetPublishedAt()))
			r.Before = p.GetRevision()
		}
		if len(page.GetRevisions()) < int(r.PageSize) {
			return w.Flush()
		}
	}
}

func restore(ctx context.Context, c site.Client, inv commands.Invocation) error {
	n, err := strconv.ParseInt(inv.Args[1], 10, 32)
	if err != nil || n < 1 {
		return usage("%q is no number of a revision", inv.Args[1])
	}
	var made fleetv1.RestoreRevisionReply
	r := &fleetv1.RestoreRevisionRequest{Name: inv.Args[0], Revision: int32(n), ValidateOnly: inv.Bool("validate-only")}
	if err := c.Call(ctx, inv, fleetv1.FleetService_RestoreRevision_FullMethodName, r, &made); err != nil {
		return err
	}
	return said(inv, made.GetPipeline(), r.ValidateOnly)
}

// said prints what a publication did, or would do.
func said(inv commands.Invocation, p *fleetv1.Pipeline, only bool) error {
	verb := "is"
	if only {
		verb = "would be"
	}
	_, err := fmt.Fprintf(inv.Out, "%s %s at revision %d, which composes for %d configurations\n", plain(p.GetName()), verb, p.GetRevision(), p.GetParsed())
	return err
}

// read returns the file name, or stdin for "-", up to one byte past the size of the largest
// document.
func read(inv commands.Invocation, name string) ([]byte, error) {
	in := inv.In
	if name != "-" {
		if !filepath.IsAbs(name) {
			name = filepath.Join(inv.Dir, name)
		}
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	return io.ReadAll(io.LimitReader(in, fleettemplates.MaxDocument+1))
}

// documentJSON returns the one document of b, JSON as it is and YAML as JSON, which alone the
// API reads (ADR-068 decision 20). It is the reading of agent render, whose code is in the
// operations plugin. The YAML reader takes no JSON whose escapes name a character by two halves.
func documentJSON(b []byte) ([]byte, error) {
	if len(b) > fleettemplates.MaxDocument {
		return nil, fmt.Errorf("it is larger than %d bytes", fleettemplates.MaxDocument)
	}
	if json.Valid(b) {
		return b, nil
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	var n yaml.Node
	if err := d.Decode(&n); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("text follows the document")
	}
	dates(&n)
	var doc map[string]any
	if err := n.Decode(&doc); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

// dates makes texts of the plain dates below n: a document has none.
func dates(n *yaml.Node) {
	if n.ShortTag() == "!!timestamp" && n.Style&yaml.TaggedStyle == 0 {
		n.Tag = "!!str"
	}
	for _, c := range n.Content {
		dates(c)
	}
}
