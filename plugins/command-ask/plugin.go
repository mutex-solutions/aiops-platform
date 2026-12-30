// SPDX-License-Identifier: Apache-2.0

// Package commandask is the row command-ask of aiopsctl: the command ask, by which a person asks the
// agent of a pillar a question (05-c3-pillars.md section 2.5; ADR-061 decision 30). It calls the route
// /v1/ask of a site (ask-api) as the caller that its token names. The answer is all that it prints on
// stdout, with what the answer cites below it; what the run does meanwhile goes to stderr.
//
// This file holds the row and the command, and internal/site the call.
package commandask

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/plugins/command-ask/internal/site"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-ask"

// Config is where the site is and who asks, for a profile whose operator does not say it in the
// environment (AIOPS_API_URL, AIOPS_API_TOKEN), which goes first.
type Config struct {
	// URL is the base address of the public listener of the site: https, or http on this host.
	URL string `json:"url"`
	// TokenFile is the absolute path of the file that holds the token of the person, read at each call.
	TokenFile string `json:"tokenFile" title:"API token file" description:"Absolute path of the file containing the caller's API token, read for each call." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if cfg.TokenFile != "" && !filepath.IsAbs(cfg.TokenFile) {
			return errors.New("command-ask: tokenFile is no absolute path")
		}
		if cfg.URL == "" {
			return nil
		}
		if _, err := signin.Address(cfg.URL); err != nil {
			return fmt.Errorf("command-ask: url: %w", err)
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return commands.Key.Of(c).Register(c, spec(), command{site.Client{Site: signin.Site{Dial: dialer.Key.Of(c), URL: cfg.URL, TokenFile: cfg.TokenFile}}})
	},
})

func spec() commands.Spec {
	return commands.Spec{Path: []string{"ask"}, Summary: "Ask the agent of a pillar a question, and print its answer with what it cites.", Args: []string{"[<question>]"}, Max: 1, Flags: []commands.Flag{
		{Name: "pillar", Kind: commands.String, Value: "<id>", Usage: "whose agent is asked (default: that of the site)"},
		{Name: "about", Kind: commands.String, Value: "<reference>", Usage: "what the question is about, an entity or an incident"},
		{Name: "follows", Kind: commands.String, Value: "<run>", Usage: "go on from this run: its question, and its answer or what it read without one"},
		{Name: "run", Kind: commands.String, Value: "<run>", Usage: "ask nothing, and show this run again, from its start to its end"},
		{Name: "cancel", Kind: commands.String, Value: "<run>", Usage: "ask nothing, and end this run, which else goes on when this command is cut off"},
		{Name: "quiet", Kind: commands.Bool, Usage: "say nothing of what the run does"},
	}}
}

type command struct{ client site.Client }

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{commands.ErrUsage}, a...)...)
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	method, path, body := "POST", "v1/ask", any(nil)
	switch run, end := inv.Value("run"), inv.Value("cancel"); {
	case run != "" && end != "":
		return usage("--run shows a run and --cancel ends one")
	case run+end != "" && (len(inv.Args) > 0 || inv.Value("pillar")+inv.Value("about")+inv.Value("follows") != ""):
		return usage("--run and --cancel name a run, and each takes no question")
	case run != "":
		method, path = "GET", "v1/ask/"+url.PathEscape(run)
	case end != "":
		method, path = "DELETE", "v1/ask/"+url.PathEscape(end)
	case len(inv.Args) == 0 || strings.TrimSpace(inv.Args[0]) == "":
		return usage("ask takes a question, in quotes, or --run or --cancel")
	default:
		body = map[string]string{"question": inv.Args[0], "pillar": inv.Value("pillar"), "subject": inv.Value("about"), "follows": inv.Value("follows")}
	}
	say := func(format string, a ...any) {
		if !inv.Bool("quiet") {
			fmt.Fprintln(inv.Err, plain(fmt.Sprintf(format, a...)))
		}
	}
	cites := map[string]*harnesses.ToolResult{}
	began := func(run string) {
		if method == "POST" {
			say("run %s: it goes on without this command; --run shows it again, and --cancel ends it", run)
		}
	}
	id, end, err := x.client.Ask(ctx, inv, method, path, body, began, func(s *harnesses.Written) {
		switch {
		case s.ToolCall != nil:
			say("%s %s", s.ToolCall.Name, s.ToolCall.Args)
		case s.ToolResult != nil:
			cites[s.ToolResult.Result] = s.ToolResult
			if st := s.ToolResult.Status; st != "ok" && st != "" {
				say("%s: %s", cmp.Or(s.ToolResult.Tool, "a tool"), st)
			}
		case s.Message != nil:
			say("%s", s.Message.Text)
		}
	})
	if err != nil {
		if id != "" {
			return fmt.Errorf("the run %s: %w; aiopsctl ask --run %s shows what there is", id, err, id)
		}
		return err
	}
	if end == nil {
		say("the run %s has ended", inv.Value("cancel"))
		return nil
	}
	if end.Instead != "" {
		fmt.Fprintln(inv.Err, plain(fmt.Sprintf("the harness %s answered, in place of %s, which is not active or has no questions", end.Harness, end.Instead)))
	}
	if end.Answer == nil {
		if end.Digest != "" {
			fmt.Fprintln(inv.Err, plain(end.Digest))
			fmt.Fprintf(inv.Err, "aiopsctl ask --follows %s goes on from what it read\n", end.Run)
		}
		return fmt.Errorf("the run %s gave no answer: it ended as %s%s", end.Run, end.StoppedBy, plain(because(end.Failure)))
	}
	if _, err := fmt.Fprintln(inv.Out, plain(end.Answer.Text)); err != nil {
		return err
	}
	for i, line := range sources(end.Answer.Text, cites) {
		if i == 0 {
			line = "\n" + line
		}
		if _, err := fmt.Fprintln(inv.Out, line); err != nil {
			return err
		}
	}
	if end.StoppedBy.Partial() {
		fmt.Fprintf(inv.Err, "the answer is incomplete: the run was stopped by %s\n", end.StoppedBy)
	}
	say("run %s", end.Run)
	return nil
}

func because(failure string) string {
	if failure == "" {
		return ""
	}
	return ": " + failure
}

// sources is one line for each result that the answer cites, in the order of the text. An id that the
// run does not have stands in the answer as it is.
func sources(answer string, results map[string]*harnesses.ToolResult) (out []string) {
	cited, said := regexp.MustCompile(`\[(r[0-9]+)\]`), map[string]bool{}
	for _, m := range cited.FindAllStringSubmatch(answer, -1) {
		r := results[m[1]]
		if r == nil || said[m[1]] {
			continue
		}
		said[m[1]] = true
		line := "[" + m[1] + "] " + r.Tool
		if ref := r.Reference; ref != nil {
			for _, part := range []string{ref.Query, span(ref.From, ref.To), ref.Link} {
				if part != "" {
					line += ", " + strings.ReplaceAll(part, "\n", " ")
				}
			}
		}
		out = append(out, plain(line))
	}
	return out
}

func span(from, to time.Time) string {
	if from.IsZero() || to.IsZero() {
		return ""
	}
	return from.UTC().Format(time.RFC3339) + " to " + to.UTC().Format(time.RFC3339)
}

// plain is s for a terminal: a model wrote it, or somebody whose text a model read.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '\uFFFD'
	}, s)
}
