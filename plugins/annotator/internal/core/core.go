// SPDX-License-Identifier: Apache-2.0

// Package core is what the row annotator does. This file has its config, its work and its view, text.go
// what an annotation says, and server.go the calls of the dashboard server.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// URL is where the API of the dashboard server begins, http or https, such as http://dashboard-ui:3000.
	URL string `json:"url" title:"Dashboard server URL" description:"HTTP or HTTPS base URL of the dashboard API."`
	// Auth is the credential for it.
	Auth Auth `json:"auth" title:"Dashboard authentication" description:"Select the secret that holds the dashboard service account token."`
	// CA is the PEM text of the authorities to trust in place of those of the system.
	CA string `json:"ca" title:"Trusted certificates" description:"PEM certificates to trust instead of the system certificate authorities."`
	// Timeout bounds one call.
	Timeout time.Duration `json:"timeout" default:"10s" title:"Request timeout" description:"Maximum time for one dashboard API request."`
	// Pages are the links of the annotations.
	Pages Pages `json:"pages" title:"Annotation links" description:"Page templates for incident and change links in annotations."`
}

// Auth is the credential for the server.
type Auth struct {
	// Secret is the name of the secret of the tenant, in the scope of this row, that holds the token of a
	// service account of its organisation. It is read for each write (00-decisions.md section 5.4).
	Secret string `json:"secret" default:"annotation-token" title:"Token secret name" description:"Name of the tenant secret holding the dashboard token, not its value or a reference expression."`
}

// Pages are the pages of an incident and of a change, as Annotation.Link takes them, with {id} in the
// place of the id. The defaults are the dashboards of aiops-dashboards. "" is no link.
type Pages struct {
	Incident string `json:"incident" default:"/d/aiops-incident?var-incident={id}" title:"Incident page" description:"Incident page template. Use {id} for the incident ID or leave blank to omit the link."`
	Change   string `json:"change" default:"/d/aiops-changes?var-change={id}" title:"Change page" description:"Change page template. Use {id} for the change ID or leave blank to omit the link."`
}

// Validate checks a config.
func Validate(cfg *Config) error {
	_, err := roots(cfg)
	switch {
	case !base(cfg.URL):
		return errors.New("url must be an http or https URL with a host, and with no credential, query or fragment")
	case secrets.CheckName(cfg.Auth.Secret) != nil:
		return errors.New("auth.secret must be the name of a secret")
	case cfg.Timeout <= 0:
		return errors.New("timeout must be more than 0")
	case err != nil:
		return err
	}
	for name, page := range map[string]string{"incident": cfg.Pages.Incident, "change": cfg.Pages.Change} {
		a := annotations.Annotation{Key: "x", At: time.Unix(1, 0), Text: "x", Link: of(page, "x")}
		if a.Check() != nil || page != "" && !strings.Contains(page, "{id}") {
			return fmt.Errorf("pages.%s must be an http or https URL, or a path from the root of the server, with {id} in it", name)
		}
	}
	return nil
}

// Kind is the job of one event.
const Kind = "annotate"

// cut is the end of a text that is too long.
const cut = "\n[cut]"

type row struct {
	act     *kernel.Context
	cfg     *Config
	log     *slog.Logger
	jobs    jobs.Jobs
	pii     pii.PII
	secrets secrets.Secrets
	http    *http.Client
	turn    chan struct{} // of the write that is under way
	nowhere sync.Map      // the tenants with no credential that the log has named

	mu    sync.Mutex
	cases incidents.Incidents // nil while there is none, as the ledger is
	book  changes.Changes
}

// Apply provides annotations on c and follows the events.
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: cfg, log: kernel.LoggerKey.Of(c).For(c), jobs: jobs.Key.Of(c), pii: pii.Key.Of(c), secrets: secrets.Key.Of(c), http: dialer.Client(dialer.Key.Of(c), cfg.Timeout), turn: make(chan struct{}, 1)}
	// A redirect would carry the credential to where no config points.
	r.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	pool, err := roots(cfg)
	if err != nil {
		return err
	}
	if pool != nil {
		dialer.Trust(r.http, pool)
	}
	c.Defer("connections to the dashboard server", func(context.Context) error { r.http.CloseIdleConnections(); return nil })
	out := events.Key.Of(c)
	follow := func(w *kernel.Context, topics ...string) error {
		for _, topic := range topics {
			if err := out.Subscribe(w, topic, r.heard); err != nil {
				return err
			}
		}
		return nil
	}
	// The subscriptions outlive a provider that is away: the outbox keeps what they missed.
	c.When([]kernel.Dep{kernel.Need(incidents.Key)}, func(w *kernel.Context) error {
		r.set(func() { r.cases = incidents.Key.Of(w) })
		w.Defer("incidents", func(context.Context) error { r.set(func() { r.cases = nil }); return nil })
		return follow(w, incidents.TopicOpened, incidents.TopicCompleted, incidents.TopicResolved, incidents.TopicMerged)
	})
	c.When([]kernel.Dep{kernel.Need(changes.Key)}, func(w *kernel.Context) error {
		r.set(func() { r.book = changes.Key.Of(w) })
		w.Defer("changes", func(context.Context) error { r.set(func() { r.book = nil }); return nil })
		return follow(w, changes.TopicApplied, changes.TopicVerdict, changes.TopicTold)
	})
	if err := r.jobs.Handle(c, Kind, r.annotate); err != nil {
		return err
	}
	return annotations.Key.Provide(c, view{r})
}

func (r *row) set(fn func()) { r.mu.Lock(); defer r.mu.Unlock(); fn() }

// work is an event as its job has it.
type work struct {
	Topic   string          `json:"topic"`
	Payload json.RawMessage `json:"payload"`
}

// heard leaves the annotation of an event to a job.
func (r *row) heard(ctx context.Context, e events.Event) error {
	payload, err := json.Marshal(work{e.Topic, e.Payload})
	if err != nil {
		return fmt.Errorf("annotator: the event %s does not read: %w", e.ID, err)
	}
	_, err = r.jobs.Enqueue(ctx, jobs.Job{Kind: Kind, Payload: payload, Unique: e.ID})
	return err
}

// take puts the ledger read in the same turn as the write, so an older answer cannot be written last.
func (r *row) take(ctx context.Context) error {
	select {
	case r.turn <- struct{}{}:
		if ctx.Err() == nil {
			return nil
		}
		<-r.turn
	case <-ctx.Done():
	}
	return ctx.Err()
}

// annotate is one attempt of a job. The annotation says how things are now, whichever event it is of, so
// that of a change stays right where its two events come in the other order.
func (r *row) annotate(ctx context.Context, job jobs.Job) error {
	var w work
	if err := json.Unmarshal(job.Payload, &w); err != nil {
		return err
	}
	if err := r.take(ctx); err != nil {
		return err
	}
	defer func() { <-r.turn }()
	a, err := r.says(ctx, w)
	if err != nil || a == nil {
		return err
	}
	a.Text = shorter(a.Text, annotations.MaxText)
	_, err = r.write(ctx, *a)
	if errors.Is(err, annotations.ErrNowhere) {
		h, _ := tenants.FromContext(ctx)
		if _, named := r.nowhere.LoadOrStore(h.Tenant(), true); !named {
			r.log.WarnContext(ctx, "the tenant has no annotations: nobody put the token of its organisation of the dashboard server", "tenant", h.Tenant(), "secret", r.cfg.Auth.Secret)
		}
		return nil
	}
	if errors.Is(err, errRefused) { // and will the next time
		r.log.WarnContext(ctx, "an annotation is left out", "topic", w.Topic, "key", a.Key, "error", err)
		return nil
	}
	return err
}

// shorter is text in max bytes.
func shorter(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return strings.ToValidUTF8(text[:max-len(cut)], "") + cut
}

// view is what the row serves: the methods of annotations.Annotations and no other.
type view struct{ r *row }

func (v view) Write(ctx context.Context, a annotations.Annotation) (string, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return "", fmt.Errorf("annotator after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := v.r.take(ctx); err != nil {
		return "", err
	}
	defer func() { <-v.r.turn }()
	return v.r.write(ctx, a)
}
