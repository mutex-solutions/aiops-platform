// SPDX-License-Identifier: Apache-2.0

// Package commandharness is the row command-harness of the optional bundle aiops-harness-external-cli: the
// commands harness setup and harness revoke (ADR-003 decision 7; ADR-012 decisions 10 and 14). The first makes the key of
// the process of an external harness and writes its settings, the second deletes the key.
package commandharness

import (
	"bytes"
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/command-harness/internal/settings"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

const (
	// ID is the plugin id.
	ID = "aiops/command-harness"
	// TokenVariable has the token of the administrator. It is in no flag, since the arguments of a process
	// are for every user of the host to read.
	TokenVariable = "AIOPS_API_TOKEN"

	instance  = "harness-sidecar"
	callWait  = time.Minute
	maxAnswer = 1 << 20
)

// Config is where the site is and who asks, for a profile whose operator does not say it at each call. The
// flag --url and the environment go first.
type Config struct {
	// URL is the address of the internal listener of the site, as this host reaches it.
	URL string `json:"url"`
	// TokenFile is the absolute path of the file that holds the token of the administrator.
	TokenFile string `json:"tokenFile" title:"Administrator token file" description:"Absolute path of the file containing the administrator's API token." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if cfg.TokenFile != "" && !filepath.IsAbs(cfg.TokenFile) {
			return errors.New("tokenFile is no absolute path")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r, d := commands.Key.Of(c), dialer.Key.Of(c)
		at := []commands.Flag{
			{Name: "url", Kind: commands.String, Value: "<url>", Usage: "the internal listener of the site, as this host reaches it"},
			{Name: "ca", Kind: commands.String, Value: "<file>", Usage: "the authorities of its certificate, in PEM (default: those of the system)"},
		}
		return errors.Join(
			r.Register(c, commands.Spec{Path: []string{"harness", "setup"}, Summary: "Make a new key for the process of an external harness, in the place of the one that it had, and write the settings that the process starts with.",
				Flags: append(slices.Clone(at),
					commands.Flag{Name: "gateway-url", Kind: commands.String, Value: "<url>", Usage: "the internal listener as the process reaches it (default: --url)"},
					commands.Flag{Name: "out", Kind: commands.String, Value: "<dir>", Default: "harness-sidecar", Usage: "the directory for the three files, which hold the key"},
					commands.Flag{Name: "tools", Kind: commands.String, Value: "<request|facade>", Default: "request", Usage: "how the process reaches the tools, as tools of the row harness-external says"},
					commands.Flag{Name: "tier", Kind: commands.String, Value: "<fast|standard|deep>", Default: "standard", Usage: "the tier of its models, as tier of the row says"},
					commands.Flag{Name: "max-steps", Kind: commands.String, Value: "<n>", Default: "20", Usage: "the steps of one request of the process; the caps of a run hold beside it"})}, command{site{d, *cfg}, setup}),
			r.Register(c, commands.Spec{Path: []string{"harness", "revoke"}, Summary: "Delete the key of the process of an external harness, which ends the run that is open for it.", Flags: at}, command{site{d, *cfg}, revoke}),
		)
	},
})

type site struct {
	dial dialer.Dialer
	Config
}

type command struct {
	at  site
	run func(context.Context, site, commands.Invocation) error
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return x.run(ctx, x.at, inv)
}

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: %w", commands.ErrUsage, fmt.Errorf(format, a...))
}

// address reads the address of a listener. The key and the token go over TLS, or stay on this host.
func address(flag, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, usage("--%s is the address of a listener, such as https://kernel.aiops.svc:8081", flag)
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && u.Hostname() != "localhost" && !ip.IsLoopback() {
		return nil, usage("--%s is not https, and a key would go over the network in clear", flag)
	}
	return u, nil
}

func authorities(inv commands.Invocation) ([]byte, *x509.CertPool, error) {
	name := inv.Value("ca")
	if name == "" {
		return nil, nil, nil
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(inv.Dir, name)
	}
	pem, err := os.ReadFile(name)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, nil, usage("--ca has no certificate in PEM")
	}
	return pem, pool, nil
}

// call makes one request for the key of the instance.
func call(ctx context.Context, d site, inv commands.Invocation, method string, out any) ([]byte, error) {
	at, err := address("url", cmp.Or(inv.Value("url"), d.URL))
	if err != nil {
		return nil, err
	}
	pem, pool, err := authorities(inv)
	if err != nil {
		return nil, err
	}
	token, _ := inv.Env(TokenVariable)
	if token == "" && d.TokenFile != "" {
		b, err := os.ReadFile(d.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("the token: %w", err)
		}
		token = string(b)
	}
	if token = strings.TrimSpace(token); token == "" || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, fmt.Errorf("no token: set %[1]s to that of an administrator of the tenant; for a sign-in, %[1]s=$(aiopsctl token)", TokenVariable)
	}
	r, err := http.NewRequestWithContext(ctx, method, at.JoinPath("v1/admin/harness-keys", instance).String(), nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	h := dialer.Client(d.dial, callWait)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if pool != nil {
		dialer.Trust(h, pool)
	}
	defer h.CloseIdleConnections()
	got, err := h.Do(r)
	if err != nil {
		return nil, err
	}
	defer func() { _ = got.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(got.Body, maxAnswer))
	switch {
	case err != nil:
		return nil, err
	case got.StatusCode == http.StatusNotFound:
		return nil, errors.New("the site serves no keys: turn surface.enabled of the row llm-gateway on, and give the address of the internal listener")
	case got.StatusCode == http.StatusForbidden || got.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("%s: a key takes the permission secrets.write", got.Status)
	case got.StatusCode/100 != 2:
		return nil, fmt.Errorf("the site answers %s", got.Status)
	case out == nil:
		return pem, nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return nil, fmt.Errorf("the site answers what is no key: %w", err)
	}
	return pem, nil
}

func setup(ctx context.Context, d site, inv commands.Invocation) error {
	tools, tier := inv.Value("tools"), inv.Value("tier")
	steps, err := strconv.Atoi(inv.Value("max-steps"))
	switch {
	case tools != "request" && tools != "facade":
		return usage("--tools is request or facade")
	case !slices.Contains([]string{"fast", "standard", "deep"}, tier):
		return usage("--tier is fast, standard or deep")
	case err != nil || steps < 1:
		return usage("--max-steps is a number above 0")
	}
	gateway, err := address("gateway-url", cmp.Or(inv.Value("gateway-url"), inv.Value("url"), d.URL))
	if err != nil {
		return err
	}
	dir := inv.Value("out")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(inv.Dir, dir)
	}
	// Before the key: a second one ends what the first one opens.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var made struct {
		Tenant, Key string
		Models      map[string]struct{ ContextTokens, OutputTokens int64 }
	}
	pem, err := call(ctx, d, inv, http.MethodPut, &made)
	if err != nil {
		return err
	}
	of, ok := made.Models[tier]
	if made.Tenant == "" || made.Key == "" || !ok {
		return errors.New("the site answers with no key for a model of the tier " + tier)
	}
	files, err := settings.Files(settings.Of{Tenant: made.Tenant, Key: made.Key, Tier: tier, Gateway: gateway.String(), CA: pem, Facade: tools == "facade", MaxSteps: steps,
		ContextTokens: of.ContextTokens, OutputTokens: of.OutputTokens})
	if err != nil {
		return err
	}
	for name, b := range files {
		if err := write(filepath.Join(dir, name), b); err != nil {
			return fmt.Errorf("%w; the key is made and the one before is void: run the command again", err)
		}
	}
	_, err = fmt.Fprintf(inv.Out, "The settings of the process %s are in %s, for the tenant %s. They hold its key: keep them as a secret. Mount config.yaml and model_list.yaml at %s, start the process with the variables of harness.env, and restart it if it runs.\n",
		instance, inv.Value("out"), made.Tenant, settings.Dir)
	return err
}

// write replaces the file with one that its owner alone reads.
func write(name string, b []byte) error {
	if was, err := os.ReadFile(name); err == nil && bytes.Equal(was, b) {
		return os.Chmod(name, 0o600)
	}
	if err := os.WriteFile(name+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(name+".new", name)
}

func revoke(ctx context.Context, d site, inv commands.Invocation) error {
	if _, err := call(ctx, d, inv, http.MethodDelete, nil); err != nil {
		return err
	}
	_, err := fmt.Fprintf(inv.Out, "The key of %s is deleted. Its process reaches no model and no tool any more.\n", instance)
	return err
}
