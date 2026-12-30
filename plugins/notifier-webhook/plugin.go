// SPDX-License-Identifier: Apache-2.0

// Package notifierwebhook is the row notifier-webhook of aiops-base: a contribution to notifiers
// that posts each message as JSON to a URL (06-c3-chatops-oncall.md sections 1.1 and 1.4;
// 07-c4-plugin-sdk.md section 3.2). A notice goes to the URL of the tenant, and a page to its
// recipient. Only the dispatcher of notifiers calls it, after the scrub, and every connection is
// one of dialer. A connector pack may insert rows of it, each with a URL of its own.
//
// # The request
//
// The body is one JSON object, the type payload below, or what preset or template of the row makes of the
// notice, for a chat service that takes a form of its own (internal/shape). The header Idempotency-Key has its id,
// the same each time that a message is sent again, so that a receiver takes it once. Where the
// tenant has the secret signing-key, the header X-Aiops-Signature is "sha256=" and the hex form of
// the HMAC-SHA-256 of the body under it, and sentAt in the body says how old the request is. An
// answer of 2xx means delivered. No redirect is followed.
package notifierwebhook

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/notifier-webhook/internal/shape"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the row of aiops-base, whose id is row, registers under.
const (
	ID   = "aiops/" + row
	Name = "webhook"
	row  = "notifier-webhook"
)

const (
	// signingKey is the secret of the row that signs what it sends for the tenant.
	signingKey = "signing-key"
	// remember is how long a delivery is known, so that the message is not sent again.
	remember = 7 * 24 * time.Hour
	// brief bounds a call of kv, which no message waits for longer.
	brief = 2 * time.Second
	// maxWait bounds the wait that a target may ask for.
	maxWait = time.Hour
)

// Config is the row config.
type Config struct {
	// URL is where the notices of the tenant go, http or https. It is often a credential, so it
	// may be ${secret:webhook-url}, and no error or log line holds it. With none the tenant gets no
	// notice, and a page still reaches a recipient whose address is a URL.
	URL plugin.Volatile[string] `json:"url" title:"Webhook URL" description:"HTTP or HTTPS delivery URL supplied by the receiver; leave blank to skip notices to this webhook." aiops:"tenant,secret"`
	// Preset is the form of the body for the service at the URL: discord, or teams, the incoming webhooks of the
	// two. With none the body is the JSON object of this product. A form goes with the url: a tenant that sets its
	// own url sets its own form, and one that does not has that of the site.
	Preset plugin.Volatile[string] `json:"preset" title:"Payload preset" description:"Choose discord or teams. Leave blank for the platform's JSON payload or use a custom template." aiops:"tenant"`
	// Template is the body for any other service: a text of JSON with {{title}}, {{body}}, {{fields}}, {{severity}},
	// {{kind}}, {{class}}, {{pillar}}, {{incidentKey}}, {{id}}, {{sentAt}} or {{recipient}} inside its strings.
	Template plugin.Volatile[string] `json:"template" title:"Payload template" description:"Custom JSON body with placeholders such as {{title}} and {{body}}; leave blank to use the preset or standard payload." aiops:"tenant"`
	// Timeout bounds one request, its answer included.
	Timeout time.Duration `json:"timeout" default:"10s" title:"Request timeout" description:"Maximum time for a webhook request and its response; defaults to 10s."`
	// Receives are the classes that the row takes: incidents, approvals, digests, pages.
	Receives []string `json:"receives" title:"Notification classes" description:"Choose incidents, approvals, digests, or pages; an empty list sends none."`
}

func validate(cfg *Config) error {
	if cfg.Timeout <= 0 {
		return errors.New("timeout must be more than 0")
	}
	if u := cfg.URL.Get(); u != "" && !isURL(u) {
		return errors.New("url must be an http or https URL with a host")
	}
	if err := shape.Check(cfg.Preset.Get(), cfg.Template.Get()); err != nil {
		return err
	}
	_, err := notifiers.Receives(cfg.Receives)
	return err
}

func isURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(notifiers.Key), kernel.Need(tenants.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Key),
		kernel.Need(kv.Key), kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{notifiers.Key},
	Durable:   durable.Spec{KV: true, Secrets: true},
	Validate:  validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		o, err := notifiers.Receives(cfg.Receives)
		if err != nil {
			return err
		}
		log := kernel.LoggerKey.Of(c).For(c)
		if cfg.URL.Get() == "" && slices.ContainsFunc(o.Receives, func(x notifiers.Class) bool { return x != notifiers.Page }) {
			log.Info("notifier-webhook has no url: a tenant that sets none gets no notice from it")
		}
		hc := dialer.Client(dialer.Key.Of(c), cfg.Timeout)
		// A redirect would carry the message, and its signature, to where no config points.
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c.Defer("connections to webhooks", func(context.Context) error { hc.CloseIdleConnections(); return nil })
		s := &sender{act: c, name: name(c), site: cfg, cfg: tenants.ConfigFor[Config](c), http: hc, secrets: secrets.Key.Of(c), kv: kv.Key.Of(c),
			log: log, wait: map[place]time.Time{}}
		var out notifiers.Notifier = s // a Bound too
		return notifiers.Key.Of(c).Register(c, s.name, o, out)
	},
})

// name is Name for the row of aiops-base, and the composed id for any other, such as one that a
// pack inserted.
func name(c *kernel.Context) string {
	entry, _ := composition.RowOf(c)
	if id := tenants.RowID(entry); id != "" && id != row {
		return id
	}
	return Name
}

type sender struct {
	act     *kernel.Context
	name    string
	site    *Config // with the fields of no tenant
	cfg     func(context.Context) (*Config, error)
	http    *http.Client
	secrets secrets.Secrets
	kv      kv.KV
	log     *slog.Logger

	turns notifiers.Turns

	mu   sync.Mutex
	wait map[place]time.Time // until when a target asked for no more notices
}

// place is a URL as a tenant uses it.
type place struct{ tenant, url string }

// Capabilities says that a page reaches its recipient, and nothing else.
func (*sender) Capabilities() notifiers.Capabilities { return notifiers.Capabilities{Direct: true} }

// Reaches reports whether the tenant has a url. Where the config does not read, Send says why.
func (s *sender) Reaches(ctx context.Context) bool {
	cfg, err := s.cfg(ctx)
	return err != nil || cfg.URL.Get() != ""
}

// form returns the preset and the template for the url of cfg, each of who set that url. The template of the site may
// hold a key, which is not for the address of a tenant, and a tenant gives the address of the site no other body. A
// field that the tenant does not set is the Volatile of the site.
func (s *sender) form(cfg *Config) (preset, template string) {
	if cfg.URL == s.site.URL {
		return s.site.Preset.Get(), s.site.Template.Get()
	}
	if cfg.Preset != s.site.Preset {
		preset = cfg.Preset.Get()
	}
	if cfg.Template != s.site.Template {
		template = cfg.Template.Get()
	}
	return preset, template
}

// payload is the body of a request with no preset and no template. A receiver ignores a field that it does not know.
type payload struct {
	ID          string  `json:"id"`     // of the message, as in Idempotency-Key
	SentAt      string  `json:"sentAt"` // of this request, in RFC 3339
	Class       string  `json:"class"`  // incident, approval, digest or page
	Kind        string  `json:"kind"`
	Pillar      string  `json:"pillar"`
	IncidentKey string  `json:"incidentKey"`
	Severity    string  `json:"severity"`
	Title       string  `json:"title"`
	Body        string  `json:"body"`
	Fields      []field `json:"fields"`
	// Recipient is there for a page whose address is no URL, such as a telephone number: the
	// gateway at the URL of the tenant passes it on.
	Recipient *recipient `json:"recipient,omitempty"`
}

type field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type recipient struct {
	Address string `json:"address"`
}

// Send posts n. What was delivered is kept in kv, so a repeat posts nothing. Two repeats at the
// same time in two processes, and one after a delivery that nobody could record, post twice, and the receiver has
// Idempotency-Key to tell.
func (s *sender) Send(ctx context.Context, n notifiers.Notification) (id string, err error) {
	leave, ok := s.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	defer func() { // whatever failed under a context that has ended, that is what the caller hears
		if err != nil {
			err = cmp.Or(ctx.Err(), err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cfg, err := s.cfg(ctx)
	if err != nil {
		return "", err
	}
	h, _ := tenants.FromContext(ctx)
	id = messageID(h.Tenant(), s.name, n.DedupeKey)
	done, err := s.turns.Take(ctx, id)
	if err != nil {
		return "", err
	}
	defer done()
	if sent, err := s.sent(ctx, id); err != nil {
		s.log.Warn("notifier-webhook cannot tell whether a message was sent, and sends it", "tenant", h.Tenant(), "message", id, "error", err)
	} else if sent {
		return id, nil
	}
	p := payload{ID: id, SentAt: time.Now().UTC().Format(time.RFC3339), Class: string(n.Class), Kind: n.Kind, Pillar: n.Pillar,
		IncidentKey: n.IncidentKey, Severity: n.Severity, Title: n.Title, Body: n.Body, Fields: make([]field, len(n.Fields))}
	for i, f := range n.Fields {
		p.Fields[i] = field(f)
	}
	to := cfg.URL.Get()
	preset, template := s.form(cfg)
	if n.Recipient != nil {
		switch a := n.Recipient.Address; {
		case isURL(a):
			to, preset, template = a, "", "" // the two are the form of what is at the url of the tenant
		case strings.Contains(a, "://"):
			return "", fmt.Errorf("notifier-webhook: %w: that of the recipient is a URL that is not http or https, or has no host", notifiers.ErrAddress)
		case !shape.Passes(preset, template): // everybody in the channel would read who is paged, and nobody would be
			return "", fmt.Errorf("notifier-webhook: %w: the url of the tenant is that of a chat, which passes no page on", notifiers.ErrAddress)
		default:
			p.Recipient = &recipient{a}
		}
	}
	if to == "" {
		return "", errors.New("notifier-webhook: the row has no url for the tenant")
	}
	body, err := json.Marshal(p)
	if preset != "" || template != "" {
		body, err = shape.Body(preset, template, n, p.ID, p.SentAt)
	}
	if err != nil {
		return "", fmt.Errorf("notifier-webhook: %w", err)
	}
	at := place{h.Tenant(), to}
	if n.Class != notifiers.Page { // a page is never held back
		if err := s.held(at); err != nil {
			return "", err
		}
	}
	if err := s.post(ctx, at, id, body); err != nil && n.Recipient != nil && p.Recipient == nil { // at a URL of one person
		return "", fmt.Errorf("%w: %w", notifiers.ErrAddress, err)
	} else if err != nil {
		return "", err
	}
	// The message is out, whatever becomes of the call.
	within, cancel := context.WithTimeout(context.WithoutCancel(ctx), brief)
	defer cancel()
	if err := s.kv.Set(within, "sent/"+id, nil, remember); err != nil {
		s.log.Warn("notifier-webhook cannot record that a message was sent", "tenant", h.Tenant(), "message", id, "error", err)
	}
	return id, nil
}

func (s *sender) sent(ctx context.Context, id string) (bool, error) {
	within, cancel := context.WithTimeout(ctx, brief)
	defer cancel()
	_, ok, err := s.kv.Get(within, "sent/"+id)
	return ok, err
}

// messageID is one value for each (tenant, notifier, dedupe key), and says none of them.
func messageID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func (s *sender) post(ctx context.Context, to place, id string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("notifier-webhook: the url makes no request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "aiops-notifier-webhook")
	req.Header.Set("Idempotency-Key", id)
	switch key, err := s.secrets.Get(ctx, signingKey); {
	case errors.Is(err, secrets.ErrNotFound):
	case err != nil:
		return fmt.Errorf("notifier-webhook: the secret %s: %w", signingKey, err)
	case len(key) == 0:
		return fmt.Errorf("notifier-webhook: the secret %s is empty", signingKey)
	default:
		mac := hmac.New(sha256.New, key)
		mac.Write(body)
		req.Header.Set("X-Aiops-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("notifier-webhook: %w", failure(err))
	}
	defer res.Body.Close()
	_, _ = io.CopyN(io.Discard, res.Body, 64<<10) // the connection serves the next message
	switch code := res.StatusCode; {
	case code >= 200 && code <= 299:
		return nil
	case code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable:
		if wait := s.hold(to, res.Header.Get("Retry-After")); wait > 0 {
			return fmt.Errorf("notifier-webhook: the target answers %d and asks to wait %s", code, wait.Round(time.Second))
		}
	case code >= 300 && code <= 399:
		return fmt.Errorf("notifier-webhook: the target answers %d, a redirect, and none is followed", code)
	}
	return fmt.Errorf("notifier-webhook: the target answers %d", res.StatusCode)
}

// hold keeps the notices of the tenant from a target that asked for it with Retry-After, which
// is a number of seconds or a date, and returns for how long.
func (s *sender) hold(at place, after string) time.Duration {
	wait := time.Duration(0)
	if n, err := strconv.ParseFloat(after, 64); err == nil && n > 0 { // some services send a fraction
		wait = time.Duration(min(n, maxWait.Seconds()) * float64(time.Second))
	} else if t, err := http.ParseTime(after); err == nil {
		wait = time.Until(t)
	}
	if wait = min(wait, maxWait); wait <= 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for p, until := range s.wait {
		if now.After(until) {
			delete(s.wait, p)
		}
	}
	s.wait[at] = now.Add(wait)
	return wait
}

// held is an error while a target has asked for no more notices.
func (s *sender) held(at place) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if left := time.Until(s.wait[at]); left > 0 {
		return fmt.Errorf("notifier-webhook: the target asked to wait, for %s more", left.Round(time.Second))
	}
	return nil
}

// failure says why a request got no answer. The error of net/http holds the URL, which may be a
// credential or the address of a person, so nothing of its text is kept, and those of dialer that a
// caller may look for are passed on.
func failure(err error) error {
	var (
		name    *net.DNSError
		cert    *tls.CertificateVerificationError
		sys     syscall.Errno
		expires interface{ Timeout() bool }
	)
	switch {
	case errors.Is(err, dialer.ErrRefused):
		return dialer.ErrRefused
	case errors.Is(err, kernel.ErrInactive):
		return kernel.ErrInactive
	case errors.As(err, &name):
		return errors.New("the name of the target does not resolve")
	case errors.As(err, &cert):
		return errors.New("the certificate of the target does not check out")
	case errors.As(err, &sys):
		return fmt.Errorf("the target is not reached: %w", sys)
	case errors.As(err, &expires) && expires.Timeout():
		return errors.New("the target gives no answer in time")
	}
	return errors.New("the connection to the target failed")
}
