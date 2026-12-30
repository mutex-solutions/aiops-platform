// SPDX-License-Identifier: Apache-2.0

// Package commandsignals is the row command-signals of aiops-stack-cli, the commands of an operator
// for what comes in: ingest-token create, list and revoke, for the token that each sender has of its
// own (00-decisions.md section 5.4), and label-map show and apply, for the maps of a tenant
// (05-c3-pillars.md section 5.1). Each calls the routes of signal-core on the internal listener of a
// site (ADR-047 decision 88), for the tenant of the token of the operator. A token that a command
// makes is all that it prints on stdout, once.
//
// This file holds the row and its commands, and internal/site the call.
package commandsignals

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/command-signals/internal/site"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-signals"

// Config is where the site is and who calls it, for a profile whose operator does not say it in
// the environment (AIOPS_API_URL, AIOPS_API_TOKEN), which goes first.
type Config struct {
	// URL is the base address of the internal listener of the site: https, or http on this host. Empty
	// is the site that runs on the home of the command, found and known by its run/admin.json.
	URL string `json:"url"`
	// TokenFile is the absolute path of the file that holds the token of the operator, read at
	// each call.
	TokenFile string `json:"tokenFile" title:"Operator token file" description:"Absolute path of the file containing the operator's API token, read for each call." aiops:"secret"`
	// CAFile is the absolute path of the authorities of the certificate of that listener, in PEM.
	// Empty takes those of the system.
	CAFile string `json:"caFile"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		for name, file := range map[string]string{"tokenFile": cfg.TokenFile, "caFile": cfg.CAFile} {
			if file != "" && !filepath.IsAbs(file) {
				return fmt.Errorf("command-signals: %s is no absolute path", name)
			}
		}
		if cfg.URL == "" {
			return nil
		}
		_, err := site.Address(cfg.URL)
		return err
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := commands.Key.Of(c)
		for _, x := range specs() {
			if err := r.Register(c, x.spec, command{site.Client{Dial: dialer.Key.Of(c), URL: cfg.URL, TokenFile: cfg.TokenFile, CAFile: cfg.CAFile}, x.run}); err != nil {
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
	return []entry{
		{commands.Spec{Path: []string{"ingest-token", "create"}, Summary: "Make a token with which one sender posts its signals, and print it once.", Flags: []commands.Flag{
			{Name: "name", Kind: commands.String, Value: "<name>", Required: true, Usage: "the name of the sender, such as the alert router; each has a token of its own"},
		}}, create},
		{commands.Spec{Path: []string{"ingest-token", "list"}, Summary: "List the tokens of the senders, without their texts."}, list},
		{commands.Spec{Path: []string{"ingest-token", "revoke"}, Summary: "End the token of a sender.", Args: []string{"<token id>"}, Min: 1, Max: 1}, revoke},
		{commands.Spec{Path: []string{"label-map", "show"}, Summary: "Print a map of the tenant, in the form that label-map apply reads.", Flags: []commands.Flag{
			{Name: "kind", Kind: commands.String, Value: "<kind>", Default: "label", Usage: "label, severity or criticality"},
			{Name: "row", Kind: commands.String, Value: "<row>", Usage: "the label map for the signals of this row alone (default: the one for all)"},
		}}, show},
		{commands.Spec{Path: []string{"label-map", "apply"}, Summary: "Write a map as the version that follows the one in the file; it holds for new signals.", Flags: []commands.Flag{
			{Name: "f", Kind: commands.String, Value: "<file>", Required: true, Usage: "the map, in YAML or JSON, as label-map show prints it; - is stdin"},
		}}, apply},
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

// plain is s for a terminal, since a person chose the name.
func plain(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(s)
	}
	return cmp.Or(s, "-")
}

// token is one of the answers of the routes, with its text where it was just made.
type token struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
	Text      string    `json:"token"`
}

func create(ctx context.Context, c site.Client, inv commands.Invocation) error {
	var made token
	if err := c.Call(ctx, inv, http.MethodPost, "tokens", nil, map[string]string{"name": inv.Value("name")}, &made); err != nil {
		return err
	}
	if made.ID == "" || made.Text == "" {
		return errors.New("the site answers no token")
	}
	if _, err := fmt.Fprintln(inv.Out, made.Text); err != nil {
		return fmt.Errorf("the token %s was made and not printed: revoke it: %w", made.ID, err)
	}
	_, err := fmt.Fprintf(inv.Err, "the token %s of %s holds until it is revoked, and is shown this once\n", plain(made.ID), plain(made.Name))
	return err
}

func list(ctx context.Context, c site.Client, inv commands.Invocation) error {
	var all struct {
		Tokens []token `json:"tokens"`
	}
	if err := c.Call(ctx, inv, http.MethodGet, "tokens", nil, nil, &all); err != nil {
		return err
	}
	w := tabwriter.NewWriter(inv.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tMADE BY\tMADE AT")
	for _, t := range all.Tokens {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", plain(t.ID), plain(t.Name), plain(t.CreatedBy), t.CreatedAt.UTC().Format(time.RFC3339))
	}
	return w.Flush()
}

func revoke(ctx context.Context, c site.Client, inv commands.Invocation) error {
	id := inv.Args[0]
	if err := c.Call(ctx, inv, http.MethodDelete, "tokens/"+url.PathEscape(id), nil, nil, nil); err != nil {
		return err
	}
	_, err := fmt.Fprintf(inv.Err, "the token %s has ended\n", plain(id))
	return err
}

// labelMap is a map of a tenant, in a file and in an answer. The version is that of the map which the file
// changes, 0 for the first one, and the site refuses a file whose map somebody changed since.
type labelMap struct {
	Kind    string            `json:"kind" yaml:"kind"`
	Row     string            `json:"row,omitempty" yaml:"row,omitempty"`
	Version int               `json:"version" yaml:"version"`
	Labels  []rule            `json:"labels,omitempty" yaml:"labels,omitempty"`
	Words   map[string]string `json:"words,omitempty" yaml:"words,omitempty"`
}

type rule struct {
	To        string   `json:"to,omitempty" yaml:"to,omitempty"`
	Kind      string   `json:"kind,omitempty" yaml:"kind,omitempty"`
	From      []string `json:"from" yaml:"from,flow"`
	StripPort bool     `json:"stripPort,omitempty" yaml:"stripPort,omitempty"`
}

// route is where the map of kind and row is.
func route(kind, row string) (string, url.Values, error) {
	if kind != "label" && kind != "severity" && kind != "criticality" {
		return "", nil, fmt.Errorf("%q is no kind of map: label, severity or criticality", kind)
	}
	q := url.Values{}
	if row != "" {
		if kind != "label" {
			return "", nil, fmt.Errorf("a map of the kind %s is for every row", kind)
		}
		q.Set("row", row)
	}
	return "maps/" + kind, q, nil
}

func show(ctx context.Context, c site.Client, inv commands.Invocation) error {
	path, query, err := route(inv.Value("kind"), inv.Value("row"))
	if err != nil {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	var m labelMap
	if err := c.Call(ctx, inv, http.MethodGet, path, query, nil, &m); err != nil {
		return err
	}
	e := yaml.NewEncoder(inv.Out)
	e.SetIndent(2)
	return errors.Join(e.Encode(m), e.Close())
}

// maxFile is the size of the largest request that the routes take.
const maxFile = 256 << 10

func apply(ctx context.Context, c site.Client, inv commands.Invocation) error {
	name := inv.Value("f")
	m, err := read(inv, name)
	if err != nil {
		return fmt.Errorf("the map %s: %w", name, err)
	}
	path, query, err := route(m.Kind, m.Row)
	if err != nil {
		return fmt.Errorf("the map %s: %w", name, err)
	}
	var made labelMap
	if err := c.Call(ctx, inv, http.MethodPut, path, query, struct {
		Version int               `json:"version"`
		Labels  []rule            `json:"labels,omitempty"`
		Words   map[string]string `json:"words,omitempty"`
	}{m.Version, m.Labels, m.Words}, &made); err != nil {
		return err
	}
	of := ""
	if m.Row != "" {
		of = " of the row " + plain(m.Row)
	}
	_, err = fmt.Fprintf(inv.Out, "the %s map%s is at version %d, which holds for new signals\n", m.Kind, of, made.Version)
	return err
}

// read reads the one map of a file, or of stdin for "-".
func read(inv commands.Invocation, name string) (m labelMap, err error) {
	in := inv.In
	if name != "-" {
		if !filepath.IsAbs(name) {
			name = filepath.Join(inv.Dir, name)
		}
		f, err := os.Open(name)
		if err != nil {
			return m, err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	b, err := io.ReadAll(io.LimitReader(in, maxFile+1))
	if err != nil {
		return m, err
	}
	if len(b) > maxFile {
		return m, fmt.Errorf("it is larger than %d bytes", maxFile)
	}
	if json.Valid(b) { // the YAML reader takes no JSON whose escapes name a character by two halves
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		return m, d.Decode(&m)
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true) // a field that nobody reads would be a rule that does nothing
	if err := d.Decode(&m); err != nil {
		return m, err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return m, errors.New("text follows the map")
	}
	return m, nil
}
