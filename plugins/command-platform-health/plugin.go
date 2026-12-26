// SPDX-License-Identifier: Apache-2.0

// Package commandplatformhealth is the row command-platform-health of aiops-stack-cli: the command
// platform-health test (ADR-021 decision 9). It posts one alert with the labels of the rule group
// platform-page-path to the alert router, so that a person can say that it arrived. Neither watcher of
// the page path can prove that a mailbox is read.
//
// The alert does not cross the kernel, and neither does the command: it asks the alert router alone,
// which only the backends and the gateway reach in a site, so the command runs beside them or through
// a forwarded port.
package commandplatformhealth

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
	"slices"
	"strconv"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-platform-health"

// Config is where the alert router is, for a profile whose operator does not say it at each call.
type Config struct {
	// URL is the base address of the alert router, under which its API v2 is.
	URL string `json:"url"`
}

// URLVariable names the alert router where no flag does.
const URLVariable = "AIOPS_ALERT_ROUTER_URL"

const (
	oneCall = 30 * time.Second
	largest = 1 << 20
	// lasts is how long the alert fires: longer than the route waits for others of its group, so that
	// it is told, and then its end is told too.
	lasts = 5 * time.Minute
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if cfg.URL == "" {
			return nil
		}
		_, err := address(cfg.URL)
		return err
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return commands.Key.Of(c).Register(c, spec(), command{dialer.Key.Of(c), cfg.URL})
	},
})

func spec() commands.Spec {
	return commands.Spec{Path: []string{"platform-health", "test"}, Summary: "Send a test alert to whoever hears that the kernel is dead, by the way of the alert router.",
		Flags: []commands.Flag{
			{Name: "url", Kind: commands.String, Value: "<url>", Usage: "the alert router, such as http://metrics-store:8080/alertmanager from beside the backends, or a forwarded port of it (default: " + URLVariable + ")"},
			{Name: "tenant", Kind: commands.String, Value: "<id>", Default: "default", Usage: "the tenant whose alert router it is, for one that has several"},
		}}
}

// address reads the base address of an alert router. No secret goes there, so http is good.
func address(text string) (*url.URL, error) {
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("command-platform-health: %q is no address of an alert router", text)
	}
	return u, nil
}

type command struct {
	dials dialer.Dialer
	url   string
}

// alert is one of the API v2 of an alert router.
type alert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	from, _ := inv.Env(URLVariable)
	at := cmp.Or(inv.Value("url"), from, x.url)
	if at == "" {
		return fmt.Errorf("%w: --url names the alert router: nothing but the backends and the gateway reaches it, so run this beside them or forward its port", commands.ErrUsage)
	}
	base, err := address(at)
	if err != nil {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	c := dialer.Client(x.dials, oneCall)
	defer c.CloseIdleConnections()
	call := func(method string, to *url.URL, body []byte) ([]byte, error) {
		r, err := http.NewRequestWithContext(ctx, method, to.String(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Scope-OrgID", inv.Value("tenant"))
		resp, err := c.Do(r)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(io.LimitReader(resp.Body, largest))
		if err == nil && resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("the alert router answers %s: %q", resp.Status, b[:min(len(b), 300)])
		}
		return b, err
	}
	now := time.Now().UTC()
	// The route groups by the key, so a test of its own key is told at once, whatever was told before.
	key := "test-" + strconv.FormatInt(now.UnixMilli(), 36)
	body, err := json.Marshal([]alert{{
		Labels: map[string]string{"alertname": "PlatformHealthTest", "rule_group": "platform-page-path", "severity": "critical", "key": key},
		Annotations: map[string]string{"summary": "This is a test that an operator started, and nothing is broken. It takes the way of the alert that says that the kernel is dead. " +
			"Tell whoever runs the platform that it arrived, with the word " + key + "."},
		StartsAt: now, EndsAt: now.Add(lasts)}})
	if err != nil {
		return err
	}
	to := base.JoinPath("api/v2/alerts")
	if _, err := call(http.MethodPost, to, body); err != nil {
		return err
	}
	// The router says by its own routes who gets it.
	to.RawQuery = url.Values{"filter": {`key="` + key + `"`}}.Encode()
	b, err := call(http.MethodGet, to, nil)
	if err != nil {
		return fmt.Errorf("the alert is posted, and who gets it is not known: %w", err)
	}
	var got []struct {
		Receivers []struct{ Name string }
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got) != 1 {
		return errors.New("the alert is posted, and the alert router does not list it: is this the address of another one?")
	}
	var names []string
	for _, r := range got[0].Receivers {
		names = append(names, strconv.Quote(r.Name))
	}
	if len(names) == 0 || slices.Equal(names, []string{`"nobody"`}) {
		return errors.New("the alert router hands the alert to nobody: platformHealth.receiver is none, or this router has no route for the group platform-page-path")
	}
	if _, err := fmt.Fprintf(inv.Out, "the alert router hands the test alert to the receiver %s, which hears of it within a minute and of its end after %d\n", strings.Join(names, ", "), int(lasts.Minutes())); err != nil {
		return err
	}
	_, err = fmt.Fprintf(inv.Err, "ask the person behind it for the word %s: nothing else proves that somebody reads it\n", key)
	return err
}
