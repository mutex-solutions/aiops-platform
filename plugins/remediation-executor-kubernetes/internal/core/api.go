// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/client-go/rest"
)

// siteTenant is the tenant of a site with one. Tenant create refuses its id (00-decisions.md section 5.1).
const siteTenant = "default"

// longest is the size of the largest answer that is read.
const longest = 16 << 20

// api is an API server with a credential, or with the client of a lease.
type api struct {
	rc    *rest.RESTClient
	http  *http.Client
	token string // of a read, which no error repeats
}

// place is where a target is: its cluster with the names of the object, whose namespace and kind are "" for
// a node.
type place struct{ cluster, space, kind, name string }

func placeOf(target entity.Ref) place {
	p := target.Parts()
	if target.Kind() == entity.Host {
		return place{cluster: p[1], name: p[2]}
	}
	return place{p[0], p[1], strings.ToLower(p[2]), p[3]}
}

// tenantOf is the tenant of the handle in ctx.
func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// reads returns the cluster with the read credential that the tenant of ctx has for it. A cluster that has
// no entry, or for which the tenant has no credential, is executors.ErrTarget.
func (x *executor) reads(ctx context.Context, cluster string) (*api, error) {
	c, ok := x.cfg.Clusters[cluster]
	none := fmt.Errorf("%w: the executor has no credential to read the cluster %q", executors.ErrTarget, cluster)
	if !ok {
		return nil, none
	}
	authority := []byte(c.Authority)
	var token []byte
	var err error
	if c.Account == "" {
		if token, err = x.secrets.Get(ctx, c.Credential); errors.Is(err, secrets.ErrNotFound) {
			return nil, none
		}
	} else {
		if tenantOf(ctx) != siteTenant {
			return nil, none
		}
		token, err = os.ReadFile(filepath.Join(c.Account, "token")) // which the kubelet renews
		if err == nil && len(authority) == 0 {
			authority, err = os.ReadFile(filepath.Join(c.Account, "ca.crt"))
		}
	}
	if err != nil {
		return nil, err
	}
	bearer := strings.TrimSpace(string(token))
	return open(&rest.Config{Host: c.at(), BearerToken: bearer, TLSClientConfig: rest.TLSClientConfig{CAData: authority, NextProtos: []string{"http/1.1"}}, Dial: x.dialer.DialContext,
		// No proxy of the environment, which would dial past the dialer.
		Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}, bearer)
}

// writes returns the cluster through the client of the lease.
func (x *executor) writes(cluster string, l credentials.Lease) (*api, error) {
	return open(&rest.Config{Host: x.cfg.Clusters[cluster].at(), Transport: l.Client()}, "")
}

func open(cfg *rest.Config, token string) (*api, error) {
	s := runtime.NewScheme() // it decodes the errors of an API server and no object
	metav1.AddToGroupVersion(s, schema.GroupVersion{Version: "v1"})
	cfg.UserAgent, cfg.QPS = "aiops", -1
	cfg.GroupVersion, cfg.NegotiatedSerializer = &schema.GroupVersion{Version: "v1"}, serializer.NewCodecFactory(s).WithoutConversion()
	cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper { return capped{rt} }
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, errors.New("the credential for the cluster does not make a client")
	}
	// A redirect would carry the credential to where nobody pointed.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	rc, err := rest.RESTClientForConfigAndClient(cfg, client)
	return &api{rc: rc, http: client, token: token}, err
}

func (a *api) close() { utilnet.CloseIdleConnectionsFor(a.http.Transport) }

// capped reads each answer whole, and no more of it than longest.
type capped struct{ http.RoundTripper }

func (c capped) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := c.RoundTripper.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, longest+1))
	_ = res.Body.Close()
	if err == nil && len(body) > longest {
		err = errors.New("the answer of the cluster is longer than 16 MiB")
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	return res, err
}

// CloseIdleConnections has close reach the transport below.
func (c capped) CloseIdleConnections() {
	if t, ok := c.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		t.CloseIdleConnections()
	}
}

// failure is an answer of the cluster that is an error, with its status.
type failure struct {
	code int
	text string
}

func (f *failure) Error() string {
	return fmt.Sprintf("the cluster answers with %d: %s", f.code, f.text)
}

func codeOf(err error) int {
	var f *failure
	if errors.As(err, &f) {
		return f.code
	}
	return 0
}

// do makes one request, which is not tried again, and reads the answer into out.
func (a *api) do(ctx context.Context, method, path string, query url.Values, media string, body, out any) error {
	req := a.rc.Verb(method).AbsPath(path).MaxRetries(0)
	for k, v := range query {
		req = req.Param(k, v[0])
	}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		req = req.SetHeader("Content-Type", media).Body(raw)
	}
	res := req.Do(ctx)
	if err := res.Error(); err != nil {
		text := err.Error()
		var status apierrors.APIStatus
		var u *url.Error // whose text has the whole address
		if errors.As(err, &status) {
			text = status.Status().Message
		} else if errors.As(err, &u) {
			text = u.Err.Error()
		}
		if a.token != "" {
			text = strings.ReplaceAll(text, a.token, "[credential]")
		}
		if status != nil {
			return &failure{int(status.Status().Code), text}
		}
		return errors.New("the cluster does not answer: " + text)
	}
	raw, err := res.Raw()
	if err == nil && out != nil {
		err = json.Unmarshal(raw, out)
	}
	return err
}

func (a *api) get(ctx context.Context, path string) (o object, err error) {
	return o, a.do(ctx, http.MethodGet, path, nil, "", nil, &o)
}

// list returns the objects of a collection that query picks, every page of it.
func (a *api) list(ctx context.Context, path string, query url.Values) (all []object, err error) {
	at := url.Values{"limit": {"500"}}
	for k, v := range query {
		at[k] = v
	}
	for {
		var page struct {
			Metadata struct{ Continue string }
			Items    []object
		}
		if err := a.do(ctx, http.MethodGet, path, at, "", nil, &page); err != nil {
			return nil, err
		}
		if all = append(all, page.Items...); page.Metadata.Continue == "" {
			return all, nil
		}
		at.Set("continue", page.Metadata.Continue)
	}
}

// object is what the executor reads of an object of any kind that it knows.
type object struct {
	Metadata struct {
		Name, Namespace, UID, ResourceVersion, DeletionTimestamp string
		Generation                                               int64
		Labels, Annotations                                      map[string]string
		OwnerReferences                                          []owner
	}
	Spec struct {
		Replicas       *int64
		Paused         bool
		Unschedulable  bool
		Selector       *metav1.LabelSelector
		Template       json.RawMessage
		Strategy       struct{ Type string }
		UpdateStrategy struct {
			Type          string
			RollingUpdate struct{ Partition int64 }
		}
		ScaleTargetRef struct{ Kind, Name string }
	}
	Status struct {
		ObservedGeneration, Replicas, UpdatedReplicas, ReadyReplicas, AvailableReplicas int64
		DesiredNumberScheduled, UpdatedNumberScheduled, NumberAvailable                 int64
	}
}

type owner struct {
	Kind, Name, UID string
	Controller      bool
}

// controller is the owner that would bring the object back, or nil.
func (o object) controller() *owner {
	for _, w := range o.Metadata.OwnerReferences {
		if w.Controller {
			return &w
		}
	}
	return nil
}

// replicas is how many the object asks for: one where it does not say.
func (o object) replicas() int64 {
	if o.Spec.Replicas == nil {
		return 1
	}
	return *o.Spec.Replicas
}

// segment is the form of the name of an object, so no name leads a path of the API elsewhere.
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var segment = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// resource is the collection of a kind of workload that has a rollout, or "".
func resource(kind string) string {
	switch kind {
	case "deployment", "statefulset", "daemonset":
		return kind + "s"
	}
	return ""
}

func (p place) path() string {
	if p.kind == "" {
		return "/api/v1/nodes/" + p.name
	}
	return p.apps(resource(p.kind), p.name)
}

func (p place) apps(resource, name string) string {
	return "/apis/apps/v1/namespaces/" + p.space + "/" + resource + "/" + name
}

func (p place) pod(name string) string { return "/api/v1/namespaces/" + p.space + "/pods/" + name }
