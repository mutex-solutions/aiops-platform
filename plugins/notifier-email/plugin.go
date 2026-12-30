// SPDX-License-Identifier: Apache-2.0

// Package notifieremail is the row notifier-email of aiops-base: a contribution to notifiers that
// hands each message to a mail relay over SMTP (06-c3-chatops-oncall.md sections 1.1 and 1.4). A
// notice goes to the addresses of the tenant, and a page to its recipient alone. Only the
// dispatcher of notifiers calls it, after the scrub, and every connection is one of dialer. A mail
// is plain text and stands alone, so it names its incident.
package notifieremail

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/smtp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/notifier-email/internal/relay"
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
	Name = "email"
	row  = "notifier-email"
)

const (
	// password is the secret of the row, of the tenant that a mail is for, that goes with Username.
	password = "password"
	// remember is how long a delivery is known, so that the message is not sent again.
	remember = 7 * 24 * time.Hour
	// brief bounds a call of kv, which no message waits for longer.
	brief = 2 * time.Second
	// patience is how many attempts an address has that the relay refuses for now, while the
	// others have the mail. With the backoff of a job they last a quarter of an hour, which is
	// longer than a relay makes a stranger wait.
	patience = 6
)

// Config is the row config.
type Config struct {
	// Host is the relay, and Port its port: 587, 465 or 25 by TLS when it is 0.
	Host string `json:"host" title:"SMTP relay host" description:"Hostname or IP address of the mail relay."`
	Port int    `json:"port" title:"SMTP relay port" description:"Relay port. Use 0 to select the default for the TLS mode."`
	// TLS is starttls, which refuses a relay that does not offer it, implicit, for a relay that
	// begins with TLS, or none, which sends every mail in the clear.
	TLS string `json:"tls" default:"starttls" title:"TLS mode" description:"Choose starttls to require a TLS upgrade, implicit to start with TLS, or none for unauthenticated plaintext."`
	// From is the sender, an address with or without a name.
	From string `json:"from" title:"From address" description:"Sender email address, optionally with a display name."`
	// To are the addresses that the notices of the tenant go to. With none the tenant gets no notice, and
	// a page still reaches its recipient.
	To plugin.Volatile[[]string] `json:"to" title:"Recipients" description:"Email addresses that receive tenant notices. Paging can still use its own recipient." aiops:"tenant"`
	// Username is that of the relay, whose password is the secret password. With none the row
	// does not log in.
	Username string `json:"username" title:"Relay username" description:"SMTP username. The password is read from the tenant secret named password. Leave blank to send without signing in."`
	// Timeout bounds one mail, from the dial to the answer of the relay.
	Timeout time.Duration `json:"timeout" default:"30s" title:"Send timeout" description:"Maximum time from connecting to the relay through its response to one message."`
	// Receives are the classes that the row takes: incidents, approvals, digests, pages.
	Receives []string `json:"receives" title:"Notification classes" description:"Send the selected classes by email: incidents, approvals, digests, or pages."`
}

func validate(cfg *Config) error {
	from, err := mail.ParseAddress(cfg.From)
	switch {
	case cfg.Host == "" || strings.ContainsFunc(cfg.Host, func(r rune) bool { return r <= ' ' || r == '/' || r == '@' || r == 0x7f }):
		return errors.New("host must be the name or the address of a mail relay")
	case cfg.Port < 0 || cfg.Port > 65535:
		return errors.New("port must be from 1 to 65535, or 0 for that of tls")
	case relay.Port(cfg.TLS) == 0:
		return errors.New("tls must be starttls, implicit or none")
	case err != nil || !relay.IsAddress(from.Address):
		return errors.New("from must be a mail address")
	case cfg.Username != "" && cfg.TLS == "none":
		return errors.New("username needs tls: the password would cross the network in the clear")
	case cfg.Timeout <= 0:
		return errors.New("timeout must be more than 0")
	}
	for i, to := range cfg.To.Get() {
		if !relay.IsAddress(to) {
			return fmt.Errorf("to[%d] must be a mail address with no name", i)
		}
	}
	_, err = notifiers.Receives(cfg.Receives)
	return err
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
		if len(cfg.To.Get()) == 0 && slices.ContainsFunc(o.Receives, func(x notifiers.Class) bool { return x != notifiers.Page }) {
			log.Info("notifier-email has no address in to: a tenant that sets none gets no notice from it")
		}
		s := &sender{act: c, name: name(c), cfg: tenants.ConfigFor[Config](c), dialer: dialer.Key.Of(c), secrets: secrets.Key.Of(c),
			kv: kv.Key.Of(c), log: log}
		var out notifiers.Notifier = s // a Bound too
		return notifiers.Key.Of(c).Register(c, s.name, o, out)
	},
})

// name is Name for the row of aiops-base, and the composed id for any other.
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
	cfg     func(context.Context) (*Config, error)
	dialer  dialer.Dialer
	secrets secrets.Secrets
	kv      kv.KV
	log     *slog.Logger
	turns   notifiers.Turns
}

// Capabilities says that a page reaches its recipient, and nothing else.
func (*sender) Capabilities() notifiers.Capabilities { return notifiers.Capabilities{Direct: true} }

// Reaches reports whether the tenant has an address in to. Where the config does not read, Send says why.
func (s *sender) Reaches(ctx context.Context) bool {
	cfg, err := s.cfg(ctx)
	return err != nil || len(cfg.To.Get()) > 0
}

// Send mails n and returns the Message-ID. What was delivered is kept in kv, so a repeat mails
// nothing, or goes to the addresses alone that the relay refused for now. Two repeats at the same time in two processes, and one after a delivery that nobody could
// record, mail twice, under one Message-ID, by which a mail store that looks for duplicates finds them.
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
	key := "sent/" + digest(h.Tenant(), s.name, n.DedupeKey)
	done, err := s.turns.Take(ctx, key)
	if err != nil {
		return "", err
	}
	defer done()
	was, err := s.sent(ctx, key)
	if err != nil {
		s.log.Warn("notifier-email cannot tell whether a message was sent, and sends it", "tenant", h.Tenant(), "error", err)
	} else if was.id != "" && was.tries == 0 {
		return was.id, nil
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return "", errors.New("notifier-email: from is no mail address")
	}
	to := cfg.To.Get()
	if n.Recipient != nil {
		to = []string{n.Recipient.Address}
	}
	if len(to) == 0 {
		return "", errors.New("notifier-email: the row has no address in to for the tenant")
	}
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	id = strings.TrimPrefix(key, "sent/") + "@" + domain
	text, err := relay.Compose(n, from, to, id, time.Now())
	if err != nil {
		return "", fmt.Errorf("notifier-email: %w", err)
	}
	login, err := s.login(ctx, cfg)
	if err != nil {
		return "", err
	}
	within, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	var left []string
	var at []int // where each of left is in to
	for i, a := range to {
		if !slices.Contains(was.over, digest(a)) {
			left, at = append(left, a), append(at, i)
		}
	}
	var refused []relay.Refusal
	if len(left) > 0 {
		refused, err = relay.Deliver(within, s.dialer, relay.Relay{Host: cfg.Host, Port: cfg.Port, TLS: cfg.TLS, Login: login}, relay.Mail{Helo: domain, From: from.Address, To: left, Text: text})
	}
	// Once somebody has the mail, that nobody else takes it is no failure.
	if err != nil && (len(was.over) == 0 || len(refused) < len(left)) {
		return "", fmt.Errorf("notifier-email: %w", err)
	}
	now, wait, late, gone := was.after(id, left, at, refused)
	// The message is out, whatever becomes of the call.
	after, stop := context.WithTimeout(context.WithoutCancel(ctx), brief)
	defer stop()
	if err := s.kv.Set(after, key, now.text(), remember); err != nil {
		s.log.Warn("notifier-email cannot record that a message was sent", "tenant", h.Tenant(), "message", id, "error", err)
		gone, wait = append(gone, late...), nil // the next attempt would mail those again who have it
	}
	if len(gone) > 0 {
		s.log.Warn("the relay refuses some of the addresses in to: the others have the mail", "tenant", h.Tenant(), "message", id, "refused", len(gone), "at", gone)
	}
	if wait != nil {
		return "", wait
	}
	return id, nil
}

// record is what kv holds of a message: its id, and while addresses wait the attempts that were
// made and the digests of the addresses that do not wait.
type record struct {
	id    string
	tries int
	over  []string
}

// after is the record behind an attempt at the addresses left, each of which is in to at the place
// in at. wait names one that waits, nil for none, late are the places of all that wait, and gone
// those of the ones given up.
func (r record) after(id string, left []string, at []int, refused []relay.Refusal) (now record, wait error, late, gone []int) {
	now = record{id: id, tries: r.tries + 1, over: slices.Clone(r.over)}
	for i, a := range left {
		no := slices.IndexFunc(refused, func(x relay.Refusal) bool { return x.At == i })
		switch {
		case no >= 0 && refused[no].ForNow() && now.tries < patience:
			wait = fmt.Errorf("notifier-email: %w: to[%d]: the relay answers %d, and others have the mail", notifiers.ErrAddress, at[i], refused[no].Code)
			late = append(late, at[i])
			continue
		case no >= 0:
			gone = append(gone, at[i])
		}
		now.over = append(now.over, digest(a))
	}
	if wait == nil {
		now = record{id: id}
	}
	return now, wait, late, gone
}

func (r record) text() []byte {
	if r.tries == 0 {
		return []byte(r.id)
	}
	return fmt.Appendf(nil, "%s %d %s", r.id, r.tries, strings.Join(r.over, " "))
}

func (s *sender) sent(ctx context.Context, key string) (r record, err error) {
	within, cancel := context.WithTimeout(ctx, brief)
	defer cancel()
	b, _, err := s.kv.Get(within, key)
	if f := strings.Fields(string(b)); err == nil && len(f) > 0 {
		if r.id = f[0]; len(f) > 1 {
			r.over = f[2:]
			r.tries, err = strconv.Atoi(f[1])
		}
	}
	return r, err
}

// digest is one value for each (tenant, notifier, dedupe key), and says none of them.
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// login returns what the row shows the relay, nil where it has no username.
func (s *sender) login(ctx context.Context, cfg *Config) (smtp.Auth, error) {
	if cfg.Username == "" {
		return nil, nil
	}
	b, err := s.secrets.Get(ctx, password)
	if err != nil {
		return nil, fmt.Errorf("notifier-email: the secret %s: %w", password, err)
	}
	return smtp.PlainAuth("", cfg.Username, string(b), cfg.Host), nil
}
