// SPDX-License-Identifier: Apache-2.0

package repos

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// registryCredential reads only the entry for this authority. In particular, a server
// never calls a credential helper named in a Docker config.json.
func registryCredential(list []def.Registry, host string) (auth.Credential, error) {
	for _, r := range list {
		if r.Host != host || r.Credentials == "" {
			continue
		}
		bad := func() (auth.Credential, error) {
			return auth.Credential{}, refused("the credential file of registry %s does not read as Docker config.json", host)
		}
		if !filepath.IsAbs(r.Credentials) {
			return bad()
		}
		var file *struct{ Auths map[string]json.RawMessage }
		b, err := readFile(r.Credentials)
		if err != nil || json.Unmarshal(b, &file) != nil || file == nil {
			return bad()
		}
		raw, ok := file.Auths[host]
		if !ok {
			return auth.Credential{}, nil
		}
		var a *struct{ Auth, Username, Password, IdentityToken, RegistryToken string }
		if json.Unmarshal(raw, &a) != nil || a == nil {
			return bad()
		}
		if a.Auth != "" {
			decoded, err := base64.StdEncoding.DecodeString(a.Auth)
			a.Username, a.Password, ok = strings.Cut(string(decoded), ":")
			if err != nil || !ok || a.Username == "" {
				return bad()
			}
		}
		return auth.Credential{Username: a.Username, Password: a.Password, RefreshToken: a.IdentityToken, AccessToken: a.RegistryToken}, nil
	}
	return auth.Credential{}, nil
}

// Repo keeps untrusted protocol diagnostics, including challenge, realm and
// Location text, out of server errors. The guarded dial reports its own cause.
type Repo struct {
	*remote.Repository
	Server bool
}

func (r *Repo) Fetch(ctx context.Context, d ocispec.Descriptor) (io.ReadCloser, error) {
	b, err := r.Repository.Fetch(ctx, d)
	if r.Server && err != nil {
		err = def.ErrUnreachable
	}
	return b, err
}

func (r *Repo) Referrers(ctx context.Context, d ocispec.Descriptor, kind string, next func([]ocispec.Descriptor) error) error {
	var refused error
	err := r.Repository.Referrers(ctx, d, kind, func(page []ocispec.Descriptor) error {
		refused = next(page)
		return refused
	})
	if r.Server && err != nil && refused == nil {
		return def.ErrUnreachable
	}
	return err
}

// registryEndpoint is the authority ORAS uses to reach Docker Hub. The auths key stays literal.
func registryEndpoint(host string) string {
	if host == "docker.io" {
		return "registry-1.docker.io"
	}
	return host
}

// A referrers page may name its next URL. It is not a registry's credential realm.
type registryAuth struct {
	host   string
	client *auth.Client
}

func (a registryAuth) Do(q *http.Request) (*http.Response, error) {
	if q.URL.Host == a.host {
		return a.client.Do(q)
	}
	q = q.Clone(q.Context())
	q.Header.Del("Authorization")
	q.Header.Del("Proxy-Authorization")
	q.Header.Del("Referer")
	return a.client.Client.Do(q)
}

// registryServerClient lets the registry choose a token realm, but never lets a
// redirect carry credentials to, or name a credential realm for, another authority.
func registryServerClient(c def.Caller, host string, plainHTTP bool) *http.Client {
	h := Of(c)
	h.Transport = registryTransport{h.Transport, host, plainHTTP}
	h.CheckRedirect = func(q *http.Request, via []*http.Request) error {
		if len(via) >= 10 || via[len(via)-1].URL.Scheme == "https" && q.URL.Scheme != "https" {
			return def.ErrUnreachable
		}
		q.Header.Del("Referer")
		if slices.ContainsFunc(via, func(p *http.Request) bool { return p.URL.Host != q.URL.Host || p.URL.Scheme != q.URL.Scheme }) {
			q.Header.Del("Authorization")
			q.Header.Del("Proxy-Authorization")
			*q = *q.WithContext(context.WithValue(q.Context(), registryRedirect{}, true))
			if q.Body != nil && q.Body != http.NoBody { // a token exchange can keep its credentials in the body
				return def.ErrUnreachable
			}
		}
		return nil
	}
	return h
}

type registryRedirect struct{}

type registryTransport struct {
	http.RoundTripper
	host      string
	plainHTTP bool
}

func (t registryTransport) RoundTrip(q *http.Request) (*http.Response, error) {
	host := q.URL.Hostname()
	ip := net.ParseIP(host)
	loopback := strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
	away := q.Context().Value(registryRedirect{}) != nil
	if q.URL.User != nil || q.URL.Scheme != "https" && !(t.plainHTTP && q.URL.Scheme == "http" && (loopback || away)) {
		return nil, def.ErrUnreachable
	}
	res, err := t.RoundTripper.RoundTrip(q)
	if err == nil && res != nil {
		if q.URL.Host != t.host || away {
			res.Header.Del("WWW-Authenticate")
		}
		if res.Body != nil {
			res.Body = Body{res.Body}
		}
	}
	return res, err
}

type Body struct{ io.ReadCloser }

func (b Body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		err = def.ErrUnreachable
	}
	return n, err
}
