// SPDX-License-Identifier: Apache-2.0

// Package core is what the row content does. This file has its config and its view, runbook.go the form
// of a runbook, and source.go the repositories of a tenant.
package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Config is the row config.
type Config struct {
	// Sources are the repositories that hold runbooks of the tenant.
	Sources plugin.Volatile[[]Source] `json:"sources" title:"Runbook sources" description:"Repositories that provide runbooks for the tenant." aiops:"tenant"`
	// Refresh is how old the copy of a repository is at most.
	Refresh time.Duration `json:"refresh" default:"5m" title:"Refresh interval" description:"Maximum age of a cached repository before it is refreshed."`
	// Timeout bounds one read of a repository, and MaxBytes the size of its archive.
	Timeout  time.Duration `json:"timeout" default:"30s" title:"Download timeout" description:"Maximum time to read one repository archive."`
	MaxBytes int64         `json:"maxBytes" default:"8388608" title:"Archive size limit" description:"Maximum repository archive size in bytes."`
}

// Source is one repository, read as the archive that its forge serves of a branch.
type Source struct {
	// Name is the source in the names of its files, "source:<name>/<path in the repository>".
	Name string `json:"name" title:"Source name" description:"Name used to refer to files from this repository in runbooks."`
	// Archive is the URL of the archive of the branch, a tar compressed with gzip. Every forge has one,
	// such as https://git.example.com/api/v1/repos/ops/docs/archive/main.tar.gz.
	Archive string `json:"archive" title:"Archive URL" description:"URL the forge serves for a branch as a gzip-compressed tar archive."`
	// Directory is the one in the repository that holds the runbooks, "" for the whole of it.
	Directory string `json:"directory" title:"Runbook directory" description:"Directory containing runbooks. Leave blank to use the repository root."`
	// Pages is the URL that stands before the path of a file on its page for a person, and ends in a
	// slash. By it a runbook has a link, and the address in an alert finds its runbook.
	Pages string `json:"pages" title:"File page base URL" description:"URL prefix for links to files in the repository. End it with a slash."`
	Auth  Auth   `json:"auth" title:"Repository authentication" description:"Choose the secret name and authentication scheme for downloads."`
	// CA is the PEM text of the authorities to trust in place of those of the system.
	CA string `json:"ca" title:"Trusted certificates" description:"PEM certificates to trust instead of the system certificate authorities."`
}

// Auth is the credential for a repository.
type Auth struct {
	// Secret is the name of the secret of the tenant that holds it, read for each read of the
	// repository, "" for a public one.
	Secret string `json:"secret" title:"Credential secret name" description:"Name of the tenant secret to read for each download, not its value or a reference expression. Leave blank for a public repository."`
	// Scheme is bearer, which is also what "" says, or basic for a secret that is user:password.
	Scheme string `json:"scheme" title:"Authentication scheme" description:"Bearer token authentication by default, or basic authentication with a username and password in the named secret."`
}

const maxSources = 20

//kernelcheck:allow-var a compiled pattern, which nothing writes
var sourceName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)

// Validate checks a config, the part that a tenant wrote included.
func Validate(cfg *Config) error {
	if cfg.Refresh <= 0 || cfg.Timeout <= 0 || cfg.MaxBytes <= 0 {
		return errors.New("refresh, timeout and maxBytes must be more than 0")
	}
	all := cfg.Sources.Get()
	if len(all) > maxSources {
		return fmt.Errorf("sources has more than %d", maxSources)
	}
	for i, s := range all {
		if err := s.check(); err != nil {
			return fmt.Errorf("sources[%d]: %w", i, err)
		}
		if slices.ContainsFunc(all[:i], func(o Source) bool { return o.Name == s.Name }) {
			return fmt.Errorf("sources[%d]: there is another one of its name", i)
		}
	}
	return nil
}

func (s Source) check() error {
	archive, err := address(s.Archive)
	switch {
	case !sourceName.MatchString(s.Name):
		return errors.New("name is lower-case letters, digits and hyphens between them, 40 at most")
	case err != nil:
		return fmt.Errorf("archive %w", err)
	case s.Auth.Secret != "" && archive.Scheme != "https":
		return errors.New("archive must be an https URL, since a credential goes with it")
	case s.Directory != "" && (path.Clean("/"+s.Directory) != "/"+s.Directory):
		return errors.New("directory is a path in the repository, with no slash at its ends")
	case !slices.Contains([]string{"", "bearer", "basic"}, s.Auth.Scheme):
		return errors.New("auth.scheme is bearer or basic")
	case s.Auth.Scheme == "basic" && s.Auth.Secret == "":
		return errors.New("auth.secret is required with auth.scheme basic")
	}
	if s.Auth.Secret != "" {
		if err := secrets.CheckName(s.Auth.Secret); err != nil {
			return fmt.Errorf("auth.secret: %w", err)
		}
	}
	if s.Pages != "" {
		p, err := address(s.Pages)
		if err == nil && (!strings.HasSuffix(p.Path, "/") || p.RawQuery != "") {
			err = errors.New("must end in a slash and have no query")
		}
		if err != nil {
			return fmt.Errorf("pages %w", err)
		}
	}
	_, err = roots(s.CA)
	return err
}

func address(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("must be an http or https URL with a host, and with no credential and no fragment")
	}
	return u, nil
}

// Apply provides content.
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, carried: launch.CatalogKey.Of(c), cfg: tenants.ConfigFor[Config](c), repos: newRepos(clock.Key.Of(c)), calls: map[*context.CancelFunc]bool{}}
	c.Go("content calls", r.cancelCalls)
	c.When([]kernel.Dep{kernel.Need(dialer.Key), kernel.Need(secrets.Key)}, func(w *kernel.Context) error {
		r.repos.opens(dialer.Key.Of(w), secrets.Key.Of(w))
		w.Defer("the way to the repositories", func(context.Context) error { r.repos.closes(); return nil })
		return nil
	})
	return content.Key.Provide(c, content.Content(view{r}))
}

type row struct {
	act     *kernel.Context
	carried launch.Catalog
	cfg     func(context.Context) (*Config, error)
	repos   *repos

	mu    sync.Mutex
	calls map[*context.CancelFunc]bool // of the calls under way
}

// cancelCalls ends the calls under way when the row is released: a forge may be slow.
func (r *row) cancelCalls(ctx context.Context) error {
	<-ctx.Done()
	r.mu.Lock()
	defer r.mu.Unlock()
	for cancel := range r.calls {
		(*cancel)()
	}
	return nil
}

// tracks has cancelCalls end the call of cancel, until the function that it returns.
func (r *row) tracks(cancel context.CancelFunc) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[&cancel] = true
	if r.act.Std().Err() != nil { // cancelCalls has been here
		cancel()
	}
	return func() { r.mu.Lock(); defer r.mu.Unlock(); delete(r.calls, &cancel) }
}

// view is what the row provides: the methods of content.Content and no other.
type view struct{ r *row }

// call runs fn for the tenant of ctx while the row is there, under a context that ends with either.
func (r *row) call(ctx context.Context, fn func(ctx context.Context, tenant string) error) error {
	leave, ok := r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	within, cancel := context.WithCancel(ctx)
	defer cancel()
	defer r.tracks(cancel)()
	err := fn(within, h.Tenant())
	if within.Err() != nil {
		return cmp.Or(ctx.Err(), error(kernel.ErrInactive))
	}
	return err
}

func (v view) Read(ctx context.Context, name string) (out *content.File, err error) {
	err = v.r.call(ctx, func(ctx context.Context, tenant string) (err error) {
		of, sourced := strings.CutPrefix(name, content.SourcePrefix)
		switch _, bad := address(strings.SplitN(name, "#", 2)[0]); {
		case bad == nil:
			out, err = v.r.page(ctx, tenant, name)
		case sourced:
			out, err = v.r.inSource(ctx, tenant, of)
		default:
			out, err = v.r.ofBundle(name)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ofBundle reads the file name of a bundle or a pack.
func (r *row) ofBundle(name string) (*content.File, error) {
	var found []*content.File
	for _, x := range r.carried.Content() {
		own, whole := strings.CutPrefix(name, x.Owner+"/")
		if whole && x.Err != nil {
			return nil, fmt.Errorf("%w: %s: %w", content.ErrUnavailable, x.Owner, x.Err)
		}
		if whole && x.Files[own] != nil {
			found = append(found, carriedFile(x.Owner, own, x.Files[own]))
		}
		// The path alone names no file of a pack: those are under the plugin id (00-decisions.md section
		// 4.1), so no pack stands in for a text of a bundle.
		if data := x.Files[name]; data != nil && !strings.Contains(x.Owner, "/") {
			found = append(found, carriedFile(x.Owner, name, data))
		}
	}
	if len(found) > 1 {
		return nil, fmt.Errorf("%w: %s and %s both have the name, so say which", content.ErrNotFound, found[0].Name, found[1].Name)
	}
	if len(found) == 0 {
		return nil, content.ErrNotFound
	}
	return found[0], nil
}

func carriedFile(owner, name string, data []byte) *content.File {
	sum := sha256.Sum256(data)
	return &content.File{Name: owner + "/" + name, Data: slices.Clone(data), Revision: "sha256:" + hex.EncodeToString(sum[:])}
}

func (v view) Runbooks(ctx context.Context, alerts []map[string]string) (out *content.Runbooks, err error) {
	err = v.r.call(ctx, func(ctx context.Context, tenant string) (err error) {
		out, err = v.r.runbooks(ctx, tenant, alerts)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *row) runbooks(ctx context.Context, tenant string, alerts []map[string]string) (*content.Runbooks, error) {
	var all []content.Runbook
	out := &content.Runbooks{}
	missing := func(format string, a ...any) {
		out.Missing = append(out.Missing, oneLine(fmt.Sprintf(format, a...), 300))
	}
	add := func(name, link string, data []byte) {
		b, err := parse(data, path.Base(name))
		if err != nil {
			missing("the front matter of %s does not read, so the runbook is found by its name alone: %v", name, err)
		}
		b.Name, b.Link = name, link
		all = append(all, b)
	}
	for _, x := range r.carried.Content() {
		if x.Err != nil {
			missing("the content of %s cannot be read: %v", x.Owner, x.Err)
		}
		for name, data := range x.Files {
			if strings.HasPrefix(name, "runbooks/") && strings.HasSuffix(name, ".md") {
				add(x.Owner+"/"+name, "", data)
			}
		}
	}
	cfg, err := r.cfg(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range cfg.Sources.Get() {
		t, err := r.repos.tree(ctx, tenant, s, cfg)
		switch {
		case t == nil:
			missing("the runbooks of the source %s cannot be read: %v", s.Name, err)
			continue
		case err != nil:
			missing("the runbooks of the source %s are those of %s, and it cannot be read now: %v", s.Name, t.at.UTC().Format(time.RFC3339), err)
		}
		if t.cut {
			missing("the source %s has more than %d runbooks, or one above %d bytes, and those are left out", s.Name, maxFiles, maxFile)
		}
		for name, data := range t.files {
			add(content.SourcePrefix+s.Name+"/"+name, s.link(name), data)
		}
	}
	slices.Sort(out.Missing)
	out.List = content.Choose(all, alerts)
	return out, nil
}

// inSource reads the file name, "<source>/<path>", of a source of the tenant.
func (r *row) inSource(ctx context.Context, tenant, name string) (*content.File, error) {
	cfg, err := r.cfg(ctx)
	if err != nil {
		return nil, err
	}
	of, file, _ := strings.Cut(name, "/")
	for _, s := range cfg.Sources.Get() {
		if s.Name == of {
			return r.file(ctx, tenant, s, file, cfg)
		}
	}
	return nil, fmt.Errorf("%w: the tenant has no source of the name", content.ErrNotFound)
}

// page reads the file whose page has the address. Only an address under the pages of a source is
// looked for, and what is dialled is the archive of that source and never the address.
func (r *row) page(ctx context.Context, tenant, at string) (*content.File, error) {
	cfg, err := r.cfg(ctx)
	if err != nil {
		return nil, err
	}
	u, err := address(strings.SplitN(at, "#", 2)[0])
	if err != nil {
		return nil, content.ErrOutside
	}
	for _, s := range cfg.Sources.Get() {
		p, err := address(s.Pages)
		if err != nil || p.Scheme != u.Scheme || !strings.EqualFold(p.Host, u.Host) {
			continue
		}
		if name, ok := strings.CutPrefix(u.Path, p.Path); ok {
			return r.file(ctx, tenant, s, name, cfg)
		}
	}
	return nil, content.ErrOutside
}

func (r *row) file(ctx context.Context, tenant string, s Source, name string, cfg *Config) (*content.File, error) {
	t, err := r.repos.tree(ctx, tenant, s, cfg)
	if t == nil {
		return nil, fmt.Errorf("%w: the source %s: %w", content.ErrUnavailable, s.Name, err)
	}
	data := t.files[name]
	if data == nil {
		return nil, fmt.Errorf("%w in the source %s", content.ErrNotFound, s.Name)
	}
	f := carriedFile(content.SourcePrefix+s.Name, name, data)
	f.Link = s.link(name)
	if t.commit != "" {
		f.Revision = t.commit
	}
	return f, nil
}

// link is the page of the file name, "" where the source names none.
func (s Source) link(name string) string {
	if s.Pages == "" {
		return ""
	}
	return s.Pages + (&url.URL{Path: name}).EscapedPath()
}
