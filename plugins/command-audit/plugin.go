// SPDX-License-Identifier: Apache-2.0

// Package commandaudit is the row command-audit of aiops-cli: the commands audit export and audit
// verify (ADR-066 decision 17). audit export prints a chain as the site answers it, a page for each
// line, asked as the caller that its token names. audit verify computes such a chain again on any
// host, with no site, no home and no key, as a third party does (03-c3-kernel.md section 8.5).
//
// audit export reaches the site through dialer, which the cli profile does not compose by itself,
// so the row takes it where it is there and audit verify runs without it. This file holds the row
// and its commands, and internal/site the call and the form of a page.
package commandaudit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/plugins/command-audit/internal/site"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-audit"

// Config is where the site is and who calls it, for a profile whose operator does not say it in
// the environment (AIOPS_API_URL, AIOPS_API_TOKEN), which goes first.
type Config struct {
	// URL is the base address of the listener of the site: https, or http on this host.
	URL string `json:"url"`
	// TokenFile is the absolute path of the file that holds the token of the operator, read at
	// each call.
	TokenFile string `json:"tokenFile" title:"Operator token file" description:"Absolute path of the file containing the operator's API token, read for each call." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if cfg.TokenFile != "" && !filepath.IsAbs(cfg.TokenFile) {
			return errors.New("command-audit: tokenFile is no absolute path")
		}
		if cfg.URL == "" {
			return nil
		}
		if _, err := signin.Address(cfg.URL); err != nil {
			return fmt.Errorf("command-audit: url: %w", err)
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		var dials atomic.Pointer[dialer.Dialer]
		with := c.When([]kernel.Dep{kernel.Need(dialer.Key)}, func(w *kernel.Context) error {
			d := dialer.Key.Of(w)
			dials.Store(&d)
			w.Defer("command-audit dialer", func(context.Context) error { dials.CompareAndSwap(&d, nil); return nil })
			return nil
		})
		r := commands.Key.Of(c)
		return errors.Join(
			r.Register(c, exportSpec(), command(func(ctx context.Context, inv commands.Invocation) error {
				if err := with.Await(ctx); err != nil { // the dialer may just have been mounted
					return err
				}
				d := dials.Load()
				if d == nil {
					return errors.New("the profile composes no dialer, through which alone a command reaches a site: insert {id: dialer-guarded, plugin: aiops/dialer-guarded} in the layer of the profile cli")
				}
				return export(ctx, site.Client{Site: signin.Site{Dial: *d, URL: cfg.URL, TokenFile: cfg.TokenFile}}, inv)
			})),
			r.Register(c, verifySpec(), command(verify)))
	},
})

type command func(ctx context.Context, inv commands.Invocation) error

func (f command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return f(ctx, inv)
}

func exportSpec() commands.Spec {
	return commands.Spec{Path: []string{"audit", "export"}, Summary: "Print an audit chain of the site, one page of JSON for each line.",
		Flags: []commands.Flag{{Name: "tenant", Kind: commands.String, Value: "<id>",
			Usage: "the tenant whose chain it has to be, that of the token; or platform, for the chain of the platform, which the internal listener serves (default: the tenant of the token)"}}}
}

func verifySpec() commands.Spec {
	return commands.Spec{Path: []string{"audit", "verify"}, Summary: "Compute an exported chain again, and find what was changed in it.",
		Args: []string{"<file>"}, Min: 1, Max: 1}
}

// said is what a chain comes to: how many events it has and how far a seal proves them.
func said(tenant string, events int, head int64) string {
	return fmt.Sprintf("%s: %d events, sealed up to %d", plain(tenant), events, head)
}

// plain is s for a terminal, since a site says what is in a page.
func plain(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(s)
	}
	return s
}

// export prints the pages of the chain as the site answers them. One that ends early is what
// audit verify calls partial, unless its last seal is in it.
func export(ctx context.Context, c site.Client, inv commands.Invocation) error {
	tenant := inv.Value("tenant")
	path := "/v1/audit"
	if tenant == audit.Platform {
		path = "/v1/admin/audit"
	}
	n := 0
	for after := int64(0); ; {
		line, err := c.Page(ctx, inv, path, after)
		if err != nil {
			return err
		}
		p, err := site.Read(line)
		switch {
		case err != nil:
			return fmt.Errorf("the site answers what is no page of a chain: %w", err)
		case tenant != "" && p.Tenant != tenant:
			return fmt.Errorf("the token is of %s, and nobody reads the chain of another tenant", plain(p.Tenant))
		case p.After != after:
			return fmt.Errorf("the site answers the page behind the event %d, not the one behind %d", p.After, after)
		}
		if _, err := inv.Out.Write(append(line, '\n')); err != nil {
			return err
		}
		n += len(p.Events)
		if len(p.Events) < site.PageSize {
			_, err := fmt.Fprintln(inv.Err, said(p.Tenant, n, p.Head.Seq))
			return err
		}
		if next := p.Events[len(p.Events)-1].Seq; next > after {
			after = next
			continue
		}
		return errors.New("the site answers a page that does not go on")
	}
}

// verify reads the pages of a file, or of stdin for "-", and computes the chain again. It proves
// what stands before the last seal: an event behind that is counted and not proven.
//
// ponytail: it holds the whole export, as audit.Verify takes its pages at once. Fold page by page
// once a chain is too large for that.
func verify(_ context.Context, inv commands.Invocation) error {
	in := inv.In
	if name := inv.Args[0]; name != "-" {
		if !filepath.IsAbs(name) {
			name = filepath.Join(inv.Dir, name)
		}
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	var pages []audit.Page
	n := 0
	for d := json.NewDecoder(bufio.NewReader(in)); ; {
		var raw json.RawMessage
		err := d.Decode(&raw)
		if errors.Is(err, io.EOF) {
			break
		}
		var p audit.Page
		if err == nil {
			p, err = site.Read(raw)
		}
		if err != nil {
			return fmt.Errorf("the page %d is no page of a chain: %w", len(pages)+1, err)
		}
		pages, n = append(pages, p), n+len(p.Events)
	}
	if len(pages) == 0 {
		return errors.New("the file holds no page of a chain")
	}
	if err := audit.Verify(pages[0], pages[1:]...); err != nil {
		return err
	}
	if first := pages[0]; first.After > 0 {
		fmt.Fprintf(inv.Err, "the export begins behind the event %d: compare the hash %x with one that you hold\n", first.After, first.Prev)
	}
	_, err := fmt.Fprintln(inv.Out, said(pages[0].Tenant, n, pages[len(pages)-1].Head.Seq))
	return err
}
