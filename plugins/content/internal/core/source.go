// SPDX-License-Identifier: Apache-2.0

package core

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
)

const (
	maxFiles = 1000
	maxFile  = 256 << 10
	// maxTar bounds what an archive unpacks to: the whole repository goes by, and a few bytes can stand
	// for very many.
	maxTar = 512 << 20
	// again is how long a source that failed is left alone.
	again = 30 * time.Second
)

// repos are the copies of the repositories, in memory: a run reads the titles once and a few texts, and
// a forge is asked once in the refresh time.
//
// ponytail: each process reads each repository for itself, whole. A conditional request (ETag) joins
// when a forge complains.
type repos struct {
	clk clock.Clock

	mu      sync.Mutex
	dial    dialer.Dialer // nil while nothing provides dialer and secrets
	secrets secrets.Secrets
	kept    map[place]*repo
}

// place is a source as one tenant has it. A source that is written anew is another one, so no copy
// outlives the credential or the address that it was read with.
type place struct {
	tenant string
	source Source
}

type repo struct {
	turn  chan struct{} // of the one that reads it
	tried time.Time
	last  *tree
	err   error // of the last try
}

// tree is a copy of the runbooks of a repository, by path.
type tree struct {
	at     time.Time
	commit string // "" where the archive does not say
	files  map[string][]byte
	cut    bool // the repository has more
}

func newRepos(clk clock.Clock) *repos { return &repos{clk: clk, kept: map[place]*repo{}} }

func (r *repos) opens(d dialer.Dialer, s secrets.Secrets) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dial, r.secrets = d, s
	clear(r.kept)
}

func (r *repos) closes() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dial, r.secrets = nil, nil
}

// at returns the copy of s, and drops those that the tenant had by an older config.
func (r *repos) at(tenant string, s Source, cfg *Config) (*repo, dialer.Dialer, secrets.Secrets) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for p := range r.kept {
		if p.tenant == tenant && !has(cfg.Sources.Get(), p.source) {
			delete(r.kept, p)
		}
	}
	p := place{tenant, s}
	if r.kept[p] == nil {
		r.kept[p] = &repo{turn: make(chan struct{}, 1)}
	}
	return r.kept[p], r.dial, r.secrets
}

func has(all []Source, s Source) bool {
	for _, o := range all {
		if o == s {
			return true
		}
	}
	return false
}

// tree returns the copy of s, not older than the refresh time. With an error beside it the source could
// not be read again, and it is the last one. One caller reads at a time, and the others wait for it.
func (r *repos) tree(ctx context.Context, tenant string, s Source, cfg *Config) (*tree, error) {
	c, dial, vault := r.at(tenant, s, cfg)
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	now := r.clk.Now()
	if age := now.Sub(c.tried); !c.tried.IsZero() && (c.err == nil && age < cfg.Refresh || c.err != nil && age < min(again, cfg.Refresh)) {
		return c.last, c.err
	}
	if dial == nil {
		return c.last, errors.New("no provider of dialer and secrets is active")
	}
	t, err := fetch(ctx, dial, vault, s, cfg)
	if ctx.Err() != nil { // the caller left, which says nothing of the source
		return c.last, ctx.Err()
	}
	if c.tried, c.err = now, err; err == nil {
		t.at = now
		c.last = t
	}
	return c.last, c.err
}

func roots(pem string) (*x509.CertPool, error) {
	if pem == "" {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(pem)) {
		return nil, errors.New("ca holds no certificate in PEM")
	}
	return pool, nil
}

// fetch reads the archive of s. A forge may send the reader on to where its archives are, and every
// connection is one of the dialer.
func fetch(ctx context.Context, dial dialer.Dialer, vault secrets.Secrets, s Source, cfg *Config) (*tree, error) {
	hc := dialer.Client(dial, cfg.Timeout)
	defer hc.CloseIdleConnections()
	if pool, err := roots(s.CA); err != nil {
		return nil, err
	} else if pool != nil {
		dialer.Trust(hc, pool)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Archive, nil)
	if err != nil {
		return nil, errors.New("the archive has no valid URL")
	}
	if s.Auth.Secret != "" {
		key, err := vault.Get(ctx, s.Auth.Secret)
		if err != nil {
			return nil, fmt.Errorf("the credential %s: %w", s.Auth.Secret, err)
		}
		if s.Auth.Scheme == "basic" {
			pair := strings.TrimRight(string(key), "\r\n")
			if !strings.Contains(pair, ":") {
				return nil, fmt.Errorf("the credential %s is no user:password", s.Auth.Secret)
			}
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(pair)))
		} else {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
		}
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, plain(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the forge answers %d", res.StatusCode)
	}
	body := &bounded{r: res.Body, left: cfg.MaxBytes, what: "the archive is above maxBytes"}
	t, err := unpack(body, s.Directory, maxTar)
	if body.left < 0 {
		return nil, errors.New(body.what)
	}
	return t, plain(err)
}

// plain is err with no URL in it: the one that a forge sent the reader on to may hold a credential.
func plain(err error) error {
	if u := (*url.Error)(nil); errors.As(err, &u) {
		return u.Err
	}
	return err
}

// bounded fails once more than left bytes are read.
type bounded struct {
	r    io.Reader
	left int64
	what string
}

func (b *bounded) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if b.left -= int64(n); b.left < 0 {
		return 0, errors.New(b.what)
	}
	return n, err
}

//kernelcheck:allow-var a compiled pattern, which nothing writes
var commit = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// unpack reads the runbooks under directory out of the archive of a repository. Forges put all of it
// into one directory of their own, which is no part of a path here, and git writes the commit into the
// global header. All that it holds is most bytes or fewer.
func unpack(r io.Reader, directory string, most int64) (*tree, error) {
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, errors.New("the archive is no tar compressed with gzip")
	}
	files, tops := map[string][]byte{}, map[string]bool{}
	t := &tree{}
	in := tar.NewReader(&bounded{r: z, left: most, what: "the archive unpacks to too much"})
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the archive does not read: %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			if id := h.PAXRecords["comment"]; commit.MatchString(id) {
				t.commit = id
			}
			continue
		}
		name := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		if name == "" {
			continue
		}
		if top, _, deep := strings.Cut(name, "/"); deep || h.Typeflag != tar.TypeDir {
			tops[top] = tops[top] || deep
		}
		if h.Typeflag != tar.TypeReg || !strings.HasSuffix(name, ".md") || !maybe(name, directory) {
			continue
		}
		if len(files) == maxFiles || h.Size > maxFile {
			t.cut = true
			continue
		}
		if files[name], err = io.ReadAll(in); err != nil {
			return nil, fmt.Errorf("the archive does not read: %w", err)
		}
	}
	// Nothing beside one directory is the directory of a forge, unless it is the one of the source and
	// does not hold another one of its path.
	own, _, _ := strings.Cut(directory, "/")
	wrapped := len(tops) == 1 && (!tops[own] || under(files, own+"/"+directory+"/"))
	t.files = map[string][]byte{}
	for name, data := range files {
		if wrapped {
			_, name, _ = strings.Cut(name, "/")
		}
		if directory == "" || strings.HasPrefix(name, directory+"/") {
			t.files[name] = data
		}
	}
	return t, nil
}

func under(files map[string][]byte, dir string) bool {
	for name := range files {
		if strings.HasPrefix(name, dir) {
			return true
		}
	}
	return false
}

// maybe reports whether name may be under directory once the directory of a forge is off it.
func maybe(name, directory string) bool {
	_, rest, _ := strings.Cut(name, "/")
	return directory == "" || strings.HasPrefix(name, directory+"/") || strings.HasPrefix(rest, directory+"/")
}
