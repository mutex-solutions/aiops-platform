// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// siteTenant is the tenant of a site with one. Tenant create refuses its id, so a profile with many
// has none of that name (00-decisions.md section 5.1).
const siteTenant = "default"

// statuses decodes the errors of an API server, and no object: the operations read those.
func statuses() runtime.NegotiatedSerializer {
	s := runtime.NewScheme()
	metav1.AddToGroupVersion(s, schema.GroupVersion{Version: "v1"})
	return serializer.NewCodecFactory(s).WithoutConversion()
}

// held returns the kubeconfig of the tenant of ctx, and nothing where the row reads the cluster of its
// pod. The error matches tools.ErrPrerequisite for a tenant that has no cluster here.
func (t *tool) held(ctx context.Context) ([]byte, error) {
	if t.Kubeconfig != "" {
		raw, err := t.secrets.Get(ctx, t.Kubeconfig)
		if errors.Is(err, secrets.ErrNotFound) {
			return nil, fmt.Errorf("%w: it has no secret of the name that kubeconfig gives", tools.ErrPrerequisite)
		}
		return raw, err
	}
	// The cluster of the pod is that of the site, and a call for it says no tenant (ADR-053 decision 14).
	if h, _ := tenants.FromContext(ctx); h.Tenant() != siteTenant {
		return nil, fmt.Errorf("%w: with no kubeconfig the row serves the tenant %s alone", tools.ErrPrerequisite, siteTenant)
	}
	if _, err := t.inCluster(); errors.Is(err, rest.ErrNotInCluster) {
		return nil, fmt.Errorf("%w: the kernel runs in no cluster, and the row names no kubeconfig", tools.ErrPrerequisite)
	}
	return nil, nil
}

// parse reads a kubeconfig, which a customer wrote. It may name an address and hold a credential, and
// nothing in it has the kernel start a program, read a file of its host, reach the cluster past the
// dialer or give the credential to a server that it cannot tell. No error repeats a part of it.
func parse(raw []byte) (*rest.Config, error) {
	bad := func(what string) (*rest.Config, error) {
		return nil, errors.New("the kubeconfig of the tenant " + what)
	}
	k, err := clientcmd.Load(raw)
	if err != nil {
		return bad("does not parse as one")
	}
	at := k.Contexts[k.CurrentContext]
	if at == nil || k.Clusters[at.Cluster] == nil || k.AuthInfos[at.AuthInfo] == nil {
		return bad("has no current context with a cluster and a user")
	}
	to, who := k.Clusters[at.Cluster], k.AuthInfos[at.AuthInfo]
	u, err := url.Parse(to.Server)
	switch {
	case err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return bad("names no server as an https URL with no user, query or fragment")
	case who.Exec != nil || who.AuthProvider != nil:
		return bad("asks for a program that gets the credential, and the kernel starts none: give the user a token or a client certificate")
	case who.TokenFile != "" || who.ClientCertificate != "" || who.ClientKey != "" || to.CertificateAuthority != "":
		return bad("names a file, which is not on this host: put the data into it, as kubectl config view --flatten does")
	case to.InsecureSkipTLSVerify:
		return bad("skips the check of the certificate of the server: put the certificate of its authority into it")
	case to.ProxyURL != "":
		return bad("names a proxy, and the tool asks none")
	}
	cfg, err := clientcmd.NewNonInteractiveClientConfig(*k, k.CurrentContext, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return bad("does not hold together")
	}
	return cfg, nil
}

// cluster is the far end of one call.
type cluster struct {
	cfg      *rest.Config
	http     *http.Client
	most     int64
	warnings []string // of the API server, in its words
}

// connect reads the credential of the tenant of ctx and makes the client of one call with it.
func (t *tool) connect(ctx context.Context) (*cluster, error) {
	raw, err := t.held(ctx)
	if err != nil {
		return nil, err
	}
	c := &cluster{most: t.MaxBytes}
	if t.Kubeconfig == "" {
		c.cfg, err = t.inCluster()
	} else {
		c.cfg, err = parse(raw)
	}
	if err != nil {
		return nil, err
	}
	c.cfg.Dial = t.dialer.DialContext
	// No proxy of the environment, which would dial past the dialer. With a function here client-go keeps
	// no transport either: its cache has no end, and each call has a dial of its own.
	c.cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	c.cfg.NextProtos = []string{"http/1.1"} // a connection serves one call and ends with it
	c.cfg.UserAgent = "aiops"
	c.cfg.NegotiatedSerializer = statuses()
	c.cfg.WarningHandlerWithContext = c
	c.cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper { return capped{rt, c.most} }
	if c.http, err = rest.HTTPClientFor(c.cfg); err != nil {
		return nil, errors.New("the credential for the cluster holds a certificate or a key that does not parse")
	}
	// A redirect would carry the credential to where no kubeconfig points.
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c, nil
}

func (c *cluster) close() { utilnet.CloseIdleConnectionsFor(c.http.Transport) }

// HandleWarningHeaderWithContext keeps what the API server says beside an answer.
func (c *cluster) HandleWarningHeaderWithContext(_ context.Context, _ int, _, text string) {
	c.warnings = append(c.warnings, "The cluster warns: "+secrets.Hide(text, c.hidden()...))
}

// hidden are the credential values that no text of the cluster may repeat.
func (c *cluster) hidden() []string {
	return []string{strings.TrimSpace(c.cfg.BearerToken), strings.TrimSpace(c.cfg.Password)}
}

// errLong is the error of an answer above maxBytes.
var errLong = errors.New("the answer is longer than the tool reads")

// capped reads each answer whole before anybody sees it, and no more of it than most bytes.
type capped struct {
	http.RoundTripper
	most int64
}

func (c capped) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := c.RoundTripper.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, c.most+1))
	_ = res.Body.Close()
	switch {
	case err != nil:
		return nil, err
	case int64(len(body)) > c.most:
		return nil, errLong
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	return res, nil
}

// CloseIdleConnections has close reach the transport below.
func (c capped) CloseIdleConnections() {
	if t, ok := c.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		t.CloseIdleConnections()
	}
}

// get makes one GET: of the object name, or of the collection with no name. params are those of the
// API, and accept a form of the answer other than JSON.
func (c *cluster) get(ctx context.Context, k kind, namespace, name, sub, accept string, params map[string]string) ([]byte, error) {
	cfg := *c.cfg
	cfg.GroupVersion, cfg.APIPath = &schema.GroupVersion{Group: k.group, Version: k.version}, "/apis"
	if k.group == "" {
		cfg.APIPath = "/api"
	}
	rc, err := rest.RESTClientForConfigAndClient(&cfg, c.http)
	if err != nil {
		return nil, err
	}
	// Each of these refuses a name that is no segment of a path.
	r := rc.Get().Resource(k.resource)
	if namespace != "" {
		r = r.Namespace(namespace)
	}
	if name != "" {
		r = r.Name(name)
	}
	if sub != "" {
		r = r.SubResource(sub)
	}
	if accept != "" {
		r = r.SetHeader("Accept", accept)
	}
	for p, v := range params {
		if v != "" {
			r = r.Param(p, v)
		}
	}
	res := r.Do(ctx)
	if err := res.Error(); err != nil {
		return nil, c.fault(err)
	}
	return res.Raw()
}

// fault sorts an error of a request: what the call can change is a refusal, an object that is not
// there is errGone, and all else is of the cluster or of its credential.
func (c *cluster) fault(err error) error {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		var u *url.Error // its text has the whole address
		if errors.As(err, &u) {
			err = u.Err
		}
		if errors.Is(err, errLong) {
			return refuse("The answer of the cluster is longer than %d bytes. Ask for less: name a namespace, a selector or a lower limit.", c.most)
		}
		return fmt.Errorf("%w: %w", tools.ErrUnavailable, err)
	}
	text := secrets.Hide(status.Status().Message, c.hidden()...)
	switch code := status.Status().Code; {
	case code == http.StatusUnauthorized: // its text is about the credential
		return errors.New("the cluster does not take the credential of the tool")
	case code == http.StatusForbidden:
		return &denied{refusal("The credential of the tool does not reach that. The cluster says: " + text)}
	case code == http.StatusNotFound && !apierrors.IsUnexpectedServerError(err):
		return errGone
	case code == http.StatusNotFound:
		return refuse("The cluster does not serve that kind.")
	case code == http.StatusBadRequest || code == http.StatusUnprocessableEntity:
		return refuse("The cluster refuses the call: %s", text)
	case code == http.StatusTooManyRequests || code >= 500:
		return fmt.Errorf("%w: the cluster answers with the status %d: %s", tools.ErrUnavailable, code, text)
	default:
		return fmt.Errorf("the cluster answers with the status %d", code)
	}
}

// errGone says that the object is not there.
var errGone = errors.New("the object is not there")

// denied is the refusal of a read that the role of the credential does not have.
type denied struct{ refusal }

func (d *denied) Unwrap() error { return d.refusal }
