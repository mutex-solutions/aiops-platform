// SPDX-License-Identifier: Apache-2.0

// Package core is the row tool-kubernetes-read (ADR-053 decisions 9 to 15). This file has the config and
// the way of a call, reads.go the operations, node.go the one on a node, objects.go what is shown of an
// object, and cluster.go the credential and the requests.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"k8s.io/client-go/rest"
)

// Name is the name of the tool.
const Name = "tool-kubernetes-read"

// maxCap is the highest byte cap. An answer is held in memory whole.
const maxCap = 64 << 20

// Config is the row config.
type Config struct {
	// Pillars are the pillars whose runs get the tool, beside those that name it.
	Pillars []string `json:"pillars" title:"Pillars" description:"Pillars whose runs can use the read tool."`
	// Kubeconfig is the name of the secret that holds a read-only kubeconfig: that of the tenant of the
	// call in the scope of this row, read for each call. With none the tool reads the cluster that the
	// kernel runs in with the ServiceAccount of its pod, for the tenant of a site with one and for no
	// other.
	Kubeconfig string `json:"kubeconfig" title:"Kubeconfig secret name" description:"Name of the tenant secret holding a read-only kubeconfig, not its contents or a reference expression. Leave blank to use the pod's service account on a single-tenant site."`
	// LinkTemplate is the URL of a page that shows what a call read, where the site has one. It may
	// hold {operation}, {kind}, {namespace}, {name}, {from} and {to}.
	LinkTemplate string `json:"linkTemplate" title:"Query result link" description:"URL template with any of {operation}, {kind}, {namespace}, {name}, {from}, and {to}. Leave blank to omit links."`
	// Timeout bounds one call, every request of it included.
	Timeout time.Duration `json:"timeout" default:"30s" title:"Query timeout" description:"Maximum time for one tool call, including all requests to the cluster."`
	// MaxBytes is the size of the largest answer of the cluster.
	MaxBytes int64 `json:"maxBytes" default:"8388608" title:"Response size limit" description:"Maximum size of a response of the cluster in bytes."`
}

// Validate refuses a config under which no call is served. No error repeats a value.
func Validate(cfg *Config) error {
	if err := (tools.Options{Pillars: cfg.Pillars}).Check(); err != nil {
		return err
	}
	link, err := url.Parse(regexp.MustCompile(`\{[^{}]*\}`).ReplaceAllString(cfg.LinkTemplate, "x"))
	switch {
	case cfg.Kubeconfig != "" && secrets.CheckName(cfg.Kubeconfig) != nil:
		return errors.New("kubeconfig must be the name of a secret, and not a kubeconfig")
	case cfg.LinkTemplate != "" && (err != nil || link.Scheme != "http" && link.Scheme != "https" || link.Hostname() == "" || link.User != nil):
		return errors.New("linkTemplate must be an http or https URL with a host and no user")
	case strings.ContainsAny(cfg.link(&args{}, answer{}), "{}"):
		return errors.New("linkTemplate may hold {operation}, {kind}, {namespace}, {name}, {from} and {to} alone")
	case cfg.Timeout <= 0:
		return errors.New("timeout must be more than 0")
	case cfg.MaxBytes < 1 || cfg.MaxBytes > maxCap:
		return errors.New("maxBytes must be from 1 to 67108864")
	}
	return nil
}

// link is the page of what a call read, "" with no template.
func (cfg *Config) link(a *args, got answer) string {
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return url.QueryEscape(t.Format(time.RFC3339))
	}
	kind, name := a.Kind, a.Name
	switch a.Operation {
	case "logs":
		kind, name = "Pod", a.Pod
	case "node":
		kind = "Node"
	}
	return strings.NewReplacer("{operation}", a.Operation, "{kind}", kind, "{namespace}", a.Namespace, "{name}", name,
		"{from}", stamp(got.from), "{to}", stamp(got.to)).Replace(cfg.LinkTemplate)
}

// Apply registers the tool on c.
func Apply(c *kernel.Context, cfg *Config) error { return apply(c, cfg, rest.InClusterConfig) }

func apply(c *kernel.Context, cfg *Config, inCluster func() (*rest.Config, error)) error {
	if err := Validate(cfg); err != nil {
		return err
	}
	t := &tool{Config: *cfg, act: c, dialer: dialer.Key.Of(c), secrets: secrets.Key.Of(c), clk: clock.Key.Of(c), inCluster: inCluster}
	c.Go("calls that end with the row", func(std context.Context) error {
		<-std.Done()
		t.running.Range(func(_, cancel any) bool { cancel.(context.CancelFunc)(); return true })
		return nil
	})
	return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars}, t)
}

type tool struct {
	Config
	act     *kernel.Context
	dialer  dialer.Dialer
	secrets secrets.Secrets
	clk     clock.Clock
	// inCluster reads the ServiceAccount of the pod, its token among it, which the kubelet renews.
	inCluster func() (*rest.Config, error)
	running   sync.Map // the cancel functions of the calls under way
}

// args are the arguments of every operation.
type args struct {
	Operation, Kind, Namespace, Name, Pod, Container string
	Selector                                         map[string]string
	Since, Until                                     string
	Limit                                            int64
	Previous                                         bool
}

// given names the fields that hold something. A model that fills every field leaves the others empty.
func (a *args) given() (out []string) {
	for name, is := range map[string]bool{"kind": a.Kind != "", "namespace": a.Namespace != "", "name": a.Name != "", "pod": a.Pod != "", "container": a.Container != "",
		"selector": len(a.Selector) > 0, "since": a.Since != "", "until": a.Until != "", "limit": a.Limit != 0, "previous": a.Previous} {
		if is {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// operation is one of the closed list of ADR-053 decision 9.
type operation struct {
	name        string
	needs, more []string // the fields that it cannot do without, and those that it takes beside them
	most        int64    // the highest limit
	do          func(*read) (answer, error)
}

func operations() []operation {
	return []operation{
		{"get", []string{"kind", "name"}, []string{"namespace"}, 0, (*read).get},
		{"list", []string{"kind"}, []string{"namespace", "selector", "limit"}, 100, (*read).list},
		{"events", []string{"since", "limit"}, []string{"namespace", "name"}, 200, (*read).events},
		{"logs", []string{"namespace", "pod", "since", "limit"}, []string{"container", "previous"}, 500, (*read).logs},
		{"rollout", []string{"kind", "namespace", "name"}, nil, 0, (*read).rollout},
		{"node", []string{"name", "since", "limit"}, []string{"until"}, 100, (*read).node},
	}
}

// named is the form of the name of an object of every kind here, or nothing. So no name leads a path
// of the API elsewhere.
const named = `^([a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?)?$`

// longest is how far back events, logs and node reach.
const longest = 24 * time.Hour

// spec is what the tool says of itself. An object has one state, so get, list and rollout take no
// time.
func spec() *tools.ToolSpec {
	const name = `{"type":"string","pattern":"` + named + `"%s}`
	var ops []tools.Operation
	var names []string
	for _, o := range operations() {
		ops, names = append(ops, tools.Operation{Name: o.name, Needs: o.needs}), append(names, o.name)
	}
	quoted := func(s []string) string { b, _ := json.Marshal(s); return string(b) }
	return &tools.ToolSpec{
		Name: Name,
		Description: "Reads one Kubernetes cluster. get: one object with its state. list: a table of the objects of a kind (at most 100). " +
			"events: what the cluster reported, the newest first (at most 200, back to 24 hours). logs: the end of a pod log (at most 500 lines, back to 24 hours; " +
			"previous for the container before its last restart). rollout: a Deployment, StatefulSet or DaemonSet with its revisions. " +
			"node: what started, ended or restarted on one node, of every namespace, the oldest first (at most the last 100, back to 24 hours). Ask it where a container was killed, " +
			"above all for memory, or a node is short of something, for the minutes before until just after: the trigger may be another pod that had just started there. " +
			"With no namespace, list and events read all of them. Secrets are not readable, and a ConfigMap shows a size and a hash for each value.",
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["operation"],"properties":{` +
			`"operation":{"type":"string","enum":` + quoted(names) + `},` +
			`"kind":{"type":"string","enum":` + quoted(offered()) + `},` +
			`"namespace":` + fmt.Sprintf(name, "") + `,"name":` + fmt.Sprintf(name, `,"description":"Of the object; for events, of the object that they are about; for node, of the node."`) + `,` +
			`"pod":` + fmt.Sprintf(name, "") + `,"container":` + fmt.Sprintf(name, "") + `,"previous":{"type":"boolean"},` +
			`"selector":{"type":"object","additionalProperties":{"type":"string"},"description":"Labels that must match."},` +
			`"since":{"type":"string","description":"UTC, RFC 3339, such as 2026-12-23T07:00:00Z."},` +
			`"until":{"type":"string","description":"For node: the end of the time, as since has it. Without it, now."},` +
			`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The most entries to return."}}}`),
		Operations:    ops,
		Effects:       tools.Read,
		Signal:        tools.Platform,
		Prerequisites: []string{"a cluster to read: the kubeconfig of the tenant as a secret of this row, or the cluster that the kernel runs in"},
		Dialect:       "Kubernetes API",
		ScopeNote:     "one cluster: the state of its objects, their events and pod logs; no Secret and no value of a ConfigMap",
	}
}

// offered are the kinds that get and list take. The events of a cluster are a store of things that
// happened, so they are read with a time range and a limit, through the operation events alone.
func offered() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(kinds())), func(k string) bool { return k == "Event" })
}

// Describe returns the spec. For a tenant it says too whether there is a credential, and calls no
// cluster.
func (t *tool) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	leave, ok := t.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "" {
		if _, err := t.held(ctx); err != nil {
			return nil, err
		}
	}
	return spec(), ctx.Err()
}

// refusal is the text of a call that the tool does not serve as it was asked.
type refusal string

func (r refusal) Error() string { return string(r) }

func refuse(format string, a ...any) error { return refusal(fmt.Sprintf(format, a...)) }

// answer is what an operation read.
type answer struct {
	asked, body string
	notes       []string
	from, to    time.Time
}

func (t *tool) Invoke(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	leave, ok := t.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	within, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	t.running.Store(&cancel, cancel)
	defer t.running.Delete(&cancel)
	if t.act.Std().Err() != nil { // the row unloads, and may have ended the calls before this one was there
		return nil, kernel.ErrInactive
	}
	res, err := t.serve(within, req)
	var no refusal
	switch {
	case err == nil:
		return res, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case t.act.Std().Err() != nil:
		return nil, kernel.ErrInactive
	case errors.As(err, &no):
		return &tools.InvokeResult{Status: tools.Refused, Body: string(no)}, nil
	}
	return nil, err
}

func (t *tool) serve(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	var a args
	if err := json.Unmarshal(req.Args, &a); err != nil {
		return nil, refuse("The arguments do not fit the tool.")
	}
	ops := operations()
	i := slices.IndexFunc(ops, func(o operation) bool { return o.name == a.Operation })
	if i < 0 {
		return nil, refuse("There is no such operation.")
	}
	r := &read{args: a, now: t.clk.Now().UTC().Truncate(time.Second)}
	if err := r.check(ops[i]); err != nil {
		return nil, err
	}
	var err error
	if r.cluster, err = t.connect(ctx); err != nil {
		return nil, err
	}
	defer r.cluster.close()
	r.ctx = ctx
	got, err := ops[i].do(r)
	if err != nil {
		return nil, err
	}
	return &tools.InvokeResult{
		Body:      fmt.Sprintf("%s, read at %s\n%s", got.asked, r.now.Format(time.RFC3339), got.body),
		Notes:     slices.Concat(got.notes, r.over, r.cluster.warnings),
		Reference: &tools.Reference{Query: got.asked, From: got.from, To: got.to, Link: t.link(&a, got)},
	}, nil
}

// check refuses what the schema cannot say, before anything leaves for the cluster.
func (r *read) check(o operation) error {
	given := r.given()
	for _, f := range o.needs {
		if !slices.Contains(given, f) {
			return refuse("The operation %s needs %s, and there is no %s.", o.name, strings.Join(o.needs, ", "), f)
		}
	}
	takes := slices.Concat(o.needs, o.more)
	if over := slices.DeleteFunc(given, func(f string) bool { return slices.Contains(takes, f) }); len(over) > 0 {
		r.over = []string{fmt.Sprintf("The operation %s takes %s. What the call says beside them changed nothing: %s.", o.name, strings.Join(takes, ", "), strings.Join(over, ", "))}
	}
	segment := regexp.MustCompile(named)
	for _, name := range []string{r.Namespace, r.Name, r.Pod, r.Container} {
		if !segment.MatchString(name) {
			return refuse("A namespace, a name, a pod and a container are lower case letters, digits, hyphens and dots.")
		}
	}
	if r.Limit > o.most && o.most > 0 {
		return refuse("The operation %s returns at most %d entries.", o.name, o.most)
	}
	if r.Limit < 1 {
		r.Limit = o.most
	}
	if slices.Contains(takes, "kind") {
		if !slices.Contains(offered(), r.Kind) { // the kind is in no path, so nothing else is reached
			return refuse("The tool reads %s, and no other kind.", strings.Join(offered(), ", "))
		}
		if r.kind = kinds()[r.Kind]; r.kind.wide {
			r.Namespace = "" // the kind has none
		} else if slices.Contains(o.needs, "name") && r.Namespace == "" {
			return refuse("A %s is in a namespace. Name it.", r.Kind)
		}
	}
	if !slices.Contains(takes, "since") {
		return nil
	}
	var err error
	switch r.since, err = time.Parse(time.RFC3339, r.Since); {
	case err != nil:
		return refuse("since must be a time in RFC 3339, such as 2026-12-23T07:00:00Z.")
	case r.since.After(r.now):
		return refuse("since is in the future: it is %s now.", r.now.Format(time.RFC3339))
	case r.now.Sub(r.since) > longest:
		return refuse("The operation %s reaches back 24 hours at most, and it is %s now.", o.name, r.now.Format(time.RFC3339))
	}
	r.since, r.until = r.since.UTC(), r.now
	if r.Until != "" && slices.Contains(takes, "until") {
		switch until, err := time.Parse(time.RFC3339, r.Until); {
		case err != nil:
			return refuse("until must be a time in RFC 3339, such as 2026-12-23T07:00:00Z.")
		case until.Before(r.since):
			return refuse("until is before since.")
		case until.Before(r.now):
			r.until = until.UTC()
		}
	}
	return nil
}
