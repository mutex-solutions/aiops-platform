// SPDX-License-Identifier: Apache-2.0

// Package repos is the client of the operations library for a registry: which credential goes where, over whose
// dial, and how long it waits (ADR-047 decision 4; ADR-073 decision 6).
package repos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: %s", def.ErrUsage, fmt.Sprintf(format, a...))
}

func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", def.ErrRefused, fmt.Sprintf(format, a...))
}

// readFile reads a file of at most MaxFile bytes.
func readFile(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err == nil && len(b) > MaxFile {
		err = errors.New("the file is too large")
	}
	return b, err
}

// wait bounds the dial of a registry and the wait for the headers of each of
// its answers.
const wait = 30 * time.Second

// MaxFile bounds each document that the library reads of a registry, the 1 MiB that boot reads of a file, and
// MaxReferrers the referrers of one type that it reads of a manifest: both before a trust decision.
const (
	MaxFile      = 1 << 20
	MaxReferrers = 16
)

// Parse reads an OCI reference with oci:// optional, without opening a credential file.
func Parse(ref string) (*remote.Repository, error) {
	r, err := remote.NewRepository(strings.TrimPrefix(ref, "oci://"))
	if err != nil {
		return nil, usage("%q is not an OCI reference <registry>/<repository>[:<tag>|@<digest>]: %v", ref, err)
	}
	return r, nil
}

// Open returns the repository of ref, with the site's credential for that authority, or the
// CLI's config.json under DOCKER_CONFIG or .docker/ of HOME (ADR-061 decision 17).
// A registry on the loopback interface is reached over plain HTTP, as Docker reaches one.
func Open(c def.Caller, ref string) (*Repo, error) {
	r, err := Parse(ref)
	if err != nil {
		return nil, err
	}
	r.ReferrerListMaxPages, r.MaxMetadataBytes = MaxReferrers, MaxFile // what referrers lists before a trust decision
	// ghcr.io and other registries refuse DELETE of the old index with 405.
	r.SkipReferrersGC = true
	host, _, err := net.SplitHostPort(r.Reference.Registry)
	if err != nil {
		host = r.Reference.Registry
		if c.Registries != nil {
			host = strings.Trim(host, "[]")
		}
	}
	ip := net.ParseIP(host)
	r.PlainHTTP = host == "localhost" || ip != nil && ip.IsLoopback()
	if c.Registries != nil {
		cred, err := registryCredential(c.Registries, r.Reference.Registry)
		if err != nil {
			return nil, err
		}
		endpoint := registryEndpoint(r.Reference.Registry)
		r.Client = registryAuth{host: endpoint, client: &auth.Client{
			Client: registryServerClient(c, endpoint, r.PlainHTTP), Cache: auth.NewCache(), Credential: auth.StaticCredential(endpoint, cred),
		}}
	} else {
		var store credentials.Store = credentials.NewMemoryStore()
		if p := configJSON(c); p != "" {
			if store, err = credentials.NewStore(p, credentials.StoreOptions{}); err != nil {
				return nil, refused("the registry credentials: %v", err)
			}
		}
		r.Client = &auth.Client{Client: Of(c), Cache: auth.NewCache(), Credential: credentials.Credential(store)}
	}
	return &Repo{Repository: r, Server: c.Registries != nil}, nil
}

// Client returns the HTTP client of a registry: oras-go's retries of a reset or
// of an answer that asks for one, but none of a timeout, and wait on a dial, on the
// headers of each answer and on each read of a connection that brings no byte, so that a
// registry that cannot be reached, does not answer, or stalls an answer, fails the
// command in that time.
func Client(within time.Duration) *http.Client {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{Timeout: within}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return idle{c, within}, nil
	}
	base.ResponseHeaderTimeout = within
	p := *retry.DefaultPolicy.(*retry.GenericPolicy)
	p.Retryable = func(resp *http.Response, err error) (bool, error) {
		if e, ok := err.(net.Error); ok && e.Timeout() {
			return false, err
		}
		return retry.DefaultPredicate(resp, err)
	}
	return &http.Client{Transport: &retry.Transport{Base: base, Policy: func() retry.Policy { return &p }}}
}

// Of is the client with which the library reaches a registry or an index for c: over the dial
// that c hands over, with no proxy, which would dial an address that c's dialer refuses.
func Of(c def.Caller) *http.Client {
	hc := Client(wait)
	if c.Dial != nil || c.Registries != nil {
		base := hc.Transport.(*retry.Transport).Base.(*http.Transport)
		base.Proxy = nil
		base.DialTLSContext = nil // TLS must use the same checked TCP dial.
		base.DialTLS = nil
		base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if c.Dial == nil {
				return nil, def.ErrUnreachable
			}
			ctx, cancel := context.WithTimeout(ctx, wait)
			defer cancel()
			conn, err := c.Dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return idle{conn, wait}, nil
		}
	}
	return hc
}

// idle is a connection whose each read fails when no byte arrives within wait.
type idle struct {
	net.Conn
	wait time.Duration
}

func (c idle) Read(p []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(c.wait))
	return c.Conn.Read(p)
}

// configJSON returns the path of the caller's config.json, "" with neither variable.
func configJSON(c def.Caller) string {
	for _, v := range []struct{ name, sub string }{{"DOCKER_CONFIG", ""}, {"HOME", ".docker"}} {
		if c.Env != nil {
			if dir, ok := c.Env(v.name); ok && dir != "" {
				return filepath.Join(dir, v.sub, "config.json")
			}
		}
	}
	return ""
}

// Resolve returns the descriptor of the manifest that the reference of r names.
func Resolve(ctx context.Context, r *Repo) (ocispec.Descriptor, error) {
	ref := r.Reference.String()
	if r.Reference.Reference == "" {
		return ocispec.Descriptor{}, usage("%s names no tag or digest", ref)
	}
	d, err := r.Resolve(ctx, r.Reference.Reference)
	if r.Server && err != nil {
		return ocispec.Descriptor{}, def.ErrUnreachable
	}
	if errors.Is(err, errdef.ErrNotFound) {
		return d, registryMissing{text: fmt.Sprintf("%v: the registry holds no %s", def.ErrRefused, ref), err: err}
	}
	return d, err
}

type registryMissing struct {
	text string
	err  error
}

func (e registryMissing) Error() string   { return e.text }
func (e registryMissing) Unwrap() []error { return []error{def.ErrUnreachable, e.err} }
