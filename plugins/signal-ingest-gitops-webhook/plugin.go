// SPDX-License-Identifier: Apache-2.0

// Package signalingestgitopswebhook is the row signal-ingest-gitops-webhook of the Change pillar:
// the contribution to signals that reads what was changed outside this platform (05-c3-pillars.md
// section 6). It takes two payloads on each of its routes: the event of a GitOps toolkit whose
// notification controller posts one JSON for all, and change/1, the JSON below, which a pipeline
// writes by hand and which the notification template in senders/ writes for a controller that posts
// what it is told.
//
//	{"schema": "change/1", "source": "ci", "app": "cart", "revision": "4f2c1d", "outcome": "synced",
//	 "cluster": "prod", "namespace": "shop", "resources": [{"kind": "Deployment", "name": "cart-web"}],
//	 "service": "cart", "host": "db01", "at": "2026-01-02T03:04:05Z", "message": "...", "url": "..."}
//
// A change is on the entities that the payload names, and on none that is worked out from a name:
// the name of an application is no service, and only the label map of a tenant makes it one. The
// route signed asks for a signature of the body beside the token.
package signalingestgitopswebhook

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the row registers under.
const (
	ID   = "aiops/signal-ingest-gitops-webhook"
	Name = "gitops-webhook"
)

const schema = "change/1"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{signals.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		// The senders say what happened and never that it is over.
		return signals.Key.Of(c).Register(c, Name, signals.Reader(c, &signals.RouteList{Routes: []signals.Route{
			{Family: "gitops", Auth: signals.Bearer(), NoResolve: true, DefaultLabelMap: signals.SameNames()},
			{Suffix: "signed", Family: "gitops-signed", Auth: signals.HMAC(signals.Signature{Header: "X-Signature", Prefix: "sha256="}), NoResolve: true, DefaultLabelMap: signals.SameNames()},
		}}, parse))
	},
})

// change is change/1, and what the event of a controller is turned into.
type change struct {
	Schema    string            `json:"schema"`
	Source    string            `json:"source"`
	App       string            `json:"app"`
	Revision  string            `json:"revision"`
	Outcome   signals.Outcome   `json:"outcome"`
	Cluster   string            `json:"cluster"`
	Namespace string            `json:"namespace"`
	Env       string            `json:"env"`
	Service   string            `json:"service"`
	Host      string            `json:"host"`
	Resources []resource        `json:"resources"`
	At        time.Time         `json:"at"`
	Actor     string            `json:"actor"`
	Message   string            `json:"message"`
	URL       string            `json:"url"`
	Labels    map[string]string `json:"labels"`
}

type resource struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// event is the JSON of the notification controller. Its metadata has the revision and what the
// site adds to its alerts, of which senders/ names cluster, namespace and env.
type event struct {
	InvolvedObject      *resource         `json:"involvedObject"`
	Severity            string            `json:"severity"`
	Timestamp           time.Time         `json:"timestamp"`
	Message             string            `json:"message"`
	Reason              string            `json:"reason"`
	Metadata            map[string]string `json:"metadata"`
	ReportingController string            `json:"reportingController"`
}

func parse(raw *signals.RawGroup) (*signals.Parsed, error) {
	var e event
	if err := signals.Decode(raw.Body, &e); err != nil {
		return nil, err
	}
	var c change
	if e.InvolvedObject != nil {
		var is bool
		if c, is = e.change(); !is {
			return &signals.Parsed{}, nil
		}
	} else if err := signals.Decode(raw.Body, &c); err != nil {
		return nil, err
	} else if c.Schema != schema {
		return nil, fmt.Errorf("%w: it is neither %s nor the event of a controller", signals.ErrPayload, schema)
	}
	if c.App == "" || c.Source == "" {
		return nil, fmt.Errorf("%w: it does not say what was changed, or by which sender", signals.ErrPayload)
	}
	out := &signals.Parsed{Signals: []signals.Signal{c.signal(raw.Received)}}
	if err := out.Check(); err != nil {
		return nil, err
	}
	return out, nil
}

func (c change) signal(received time.Time) signals.Signal {
	labels := maps.Clone(c.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	for name, v := range map[string]string{"app": c.App, "source": c.Source, "cluster": c.Cluster, "namespace": c.Namespace, "env": c.Env, "service": c.Service} {
		if v != "" {
			labels[name] = v
		}
	}
	at := c.At
	if at.IsZero() {
		at = received
	}
	// The controllers send again what they sent, so what makes a change one is what was changed to
	// what with which outcome, and where (05-c3-pillars.md section 6.1): one revision goes to one
	// environment after the other, and not every pipeline names a cluster.
	id := strings.Join([]string{c.Source, c.Cluster, c.Env, c.App}, "/")
	sum := sha256.Sum256([]byte(id + "\x00" + c.Revision + "\x00" + string(c.Outcome)))
	return signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: id, IdempotencyKey: hex.EncodeToString(sum[:16]), Labels: labels, StartsAt: at.UTC(), URL: c.URL, Targets: c.targets(),
		Change: &signals.ChangeDetail{Source: c.Source, App: c.App, Revision: c.Revision, Outcome: c.Outcome, Actor: c.Actor, Summary: c.Message}}
}

// targets are the entities that the payload names, none derived from another (ADR-025 decision 8).
// What lacks a part of its place, such as a namespace of no cluster, is no reference.
func (c change) targets() (out []entity.Ref) {
	add := func(kind entity.Kind, parts ...string) {
		if r, err := entity.New(kind, parts...); err == nil && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if c.Service != "" {
		add(entity.Service, cmp.Or(c.Env, c.Cluster), c.Namespace, c.Service)
	}
	for _, r := range c.Resources {
		switch r.Kind { // a pod or a config map is no workload
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "CronJob", "Job":
			add(entity.Workload, c.Cluster, cmp.Or(r.Namespace, c.Namespace), r.Kind, r.Name)
		}
	}
	if c.Host != "" {
		if r, err := entity.Parse(c.Host); err == nil && r.Kind() == entity.Host {
			out = append(out, r)
		} else {
			add(entity.Host, "ext", c.Host)
		}
	}
	add(entity.Namespace, c.Cluster, c.Namespace)
	add(entity.Cluster, c.Cluster)
	return out
}

// applied is one line of the message of a controller that applied something:
// "Deployment/shop/cart-web configured", or "Namespace/shop created" for an object of no namespace.
const applied = `(?m)^([A-Z][A-Za-z]+)/(?:([^/\s]+)/)?([^/\s]+) (?:created|configured|deleted)$`

// change reads the event, and says whether it reports one: a controller also tells of a new
// artifact, or that it waits for another object.
func (e event) change() (change, bool) {
	o := e.InvolvedObject
	c := change{Source: e.ReportingController, Cluster: e.Metadata["cluster"], Namespace: e.Metadata["namespace"], Env: e.Metadata["env"], At: e.Timestamp, Message: e.Message}
	if o.Name != "" {
		c.App = o.Namespace + "/" + o.Name
	}
	for _, key := range slices.Sorted(maps.Keys(e.Metadata)) {
		if key == "revision" || strings.HasSuffix(key, "/revision") {
			c.Revision = e.Metadata[key]
		}
	}
	for _, m := range regexp.MustCompile(applied).FindAllStringSubmatch(e.Message, -1) {
		c.Resources = append(c.Resources, resource{Kind: m[1], Namespace: m[2], Name: m[3]})
	}
	switch {
	case o.Kind != "Kustomization" && o.Kind != "HelmRelease":
		return c, false
	case e.Reason == "ReconciliationSucceeded" && len(c.Resources) == 0:
		// The controller looked and all was as it should be. It says so at each interval, for the revision
		// that it applied days ago too. What it applied it told in an event with a line for each object.
		return c, false
	case e.Severity == "error" && e.Reason == "HealthCheckFailed":
		c.Outcome = signals.Degraded
	case e.Severity == "error":
		c.Outcome = signals.Failed
	case strings.HasSuffix(e.Reason, "Succeeded") || len(c.Resources) > 0:
		c.Outcome = signals.Synced
	default:
		return c, false
	}
	return c, true
}
