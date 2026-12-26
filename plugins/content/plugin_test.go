// SPDX-License-Identifier: Apache-2.0

package content_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	contentrow "github.com/mutex-solutions/aiops-platform/plugins/content"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// content returns what the row provides, as one that injects it sees it.
func (s *stand) content() content.Content {
	s.t.Helper()
	var v content.Content
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(content.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = content.Key.Of(c); return nil }}), nil)
	if err := f.Await(s.t.Context()); err != nil || v == nil {
		s.t.Fatalf("nothing provides content: %v", err)
	}
	return v
}

func acme(t *testing.T) context.Context { return tenantsfake.As(t.Context(), "acme") }

func books(t *testing.T, v content.Content, alerts ...map[string]string) (names []string, missing string) {
	t.Helper()
	all, err := v.Runbooks(acme(t), alerts)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range all.List {
		names = append(names, b.Name)
	}
	return names, strings.Join(all.Missing, "\n")
}

// A copy of a repository is read again once it is older than the refresh time, keeps its last state
// while the forge is down, and says so with the time of it.
func TestARepositoryIsReadAgain(t *testing.T) {
	s := newStand(t, map[string]any{"refresh": "5m"}, httptest.NewServer)
	v := s.content()
	s.push("acme", "docs", map[string]string{"runbooks/a.md": "# A"}, nil)
	first := s.clock.Now().UTC().Format(time.RFC3339)
	for range 3 {
		if got, missing := books(t, v); !slices.Equal(got, []string{"source:docs/runbooks/a.md"}) || missing != "" {
			t.Fatalf("the runbooks are %v, %q", got, missing)
		}
	}
	if got := s.requests(); len(got) != 1 {
		t.Errorf("the forge was asked %d times in the refresh time", len(got))
	}
	f, err := v.Read(acme(t), "source:docs/runbooks/a.md")
	if err != nil || f.Revision != commit || f.Link != "https://git.example.com/acme/docs/src/branch/main/runbooks/a.md" {
		t.Errorf("the file is %+v, %v; want the commit of its archive and its page", f, err)
	}
	s.push("acme", "docs", map[string]string{"runbooks/b.md": "# B"}, nil)
	s.clock.Advance(5 * time.Minute)
	if got, _ := books(t, v); !slices.Equal(got, []string{"source:docs/runbooks/b.md"}) {
		t.Errorf("after the refresh time the runbooks are %v", got)
	}
	s.answers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	s.clock.Advance(5 * time.Minute)
	was := len(s.requests())
	for range 3 {
		got, missing := books(t, v)
		if !slices.Equal(got, []string{"source:docs/runbooks/b.md"}) || !strings.Contains(missing, "cannot be read now") || !strings.Contains(missing, "503") || strings.Contains(missing, first) {
			t.Errorf("with the forge down there is %v, %q; want the last copy with its time", got, missing)
		}
	}
	if n := len(s.requests()) - was; n != 1 {
		t.Errorf("a forge that is down was asked %d times at once", n)
	}
	s.answers(nil)
	s.clock.Advance(30 * time.Second)
	if _, missing := books(t, v); missing != "" {
		t.Errorf("once the forge is back: %q", missing)
	}
}

// The credential is the secret of the tenant, read for each read of the repository, over TLS by the
// authority of the source, and no error holds it or an address that a forge sent the reader on to.
func TestTheCredentialOfARepository(t *testing.T) {
	s := newStand(t, nil, httptest.NewTLSServer)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.forge.Certificate().Raw}))
	v := s.content()
	files := map[string]string{"runbooks/a.md": "# A"}
	s.push("acme", "docs", files, map[string]any{"ca": ca, "auth": map[string]any{"secret": "forge"}})
	if _, missing := books(t, v); !strings.Contains(missing, "the credential forge") {
		t.Errorf("with no such secret: %q", missing)
	}
	s.secrets.Seed("acme", contentrow.ID, "", "forge", []byte("t0ken\n"))
	s.clock.Advance(time.Hour)
	if got, missing := books(t, v); len(got) != 1 || missing != "" {
		t.Errorf("with the secret: %v, %q", got, missing)
	}
	s.secrets.Seed("acme", contentrow.ID, "", "forge", []byte("bot:pass\n"))
	s.push("acme", "docs", files, map[string]any{"ca": ca, "auth": map[string]any{"secret": "forge", "scheme": "basic"}})
	if got, missing := books(t, v); len(got) != 1 || missing != "" {
		t.Errorf("with basic: %v, %q", got, missing)
	}
	if want := []string{"/acme/docs.tar.gz Bearer t0ken", "/acme/docs.tar.gz Basic Ym90OnBhc3M="}; !slices.Equal(s.requests(), want) {
		t.Errorf("the forge was asked %q, want %q", s.requests(), want)
	}
	s.secrets.Seed("acme", contentrow.ID, "", "forge", []byte("botpass\n"))
	s.clock.Advance(time.Hour)
	if _, missing := books(t, v); !strings.Contains(missing, "no user:password") || strings.Contains(missing, "botpass") {
		t.Errorf("with no colon in the basic credential: %q", missing)
	}
	s.secrets.Seed("acme", contentrow.ID, "", "forge", []byte("bot:pass\n"))
	s.answers(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://archives.example.com/x?sig=s1gned", http.StatusFound)
	})
	s.clock.Advance(time.Hour)
	if _, missing := books(t, v); missing == "" || strings.Contains(missing, "s1gned") || strings.Contains(missing, "pass") {
		t.Errorf("a redirect to a plain address gives %q; want a refusal that holds no credential", missing)
	}
}

// Only what is under the directory of the source is a runbook, whatever a forge puts around it, and
// what is no runbook, too big or too much stays out and is said.
func TestWhatAnArchiveHolds(t *testing.T) {
	s := newStand(t, map[string]any{"maxBytes": int64(100000)}, httptest.NewServer)
	v := s.content()
	in := func(prefix, directory string, files map[string]string) (got []string, missing string) {
		s.push("acme", "ops", files, map[string]any{"directory": directory})
		s.mu.Lock()
		s.archives["/acme/ops.tar.gz"] = archive(t, prefix, files)
		s.mu.Unlock()
		s.clock.Advance(time.Hour)
		return books(t, v)
	}
	files := map[string]string{"README.md": "# R", "ops/a.md": "# A", "ops/deep/b.md": "# B", "ops/c.txt": "c", "opsx/d.md": "# D"}
	for _, prefix := range []string{"", "ops/", "ops-main/"} {
		if got, missing := in(prefix, "ops", files); !slices.Equal(got, []string{"source:ops/ops/a.md", "source:ops/ops/deep/b.md"}) || missing != "" {
			t.Errorf("under the prefix %q: %v, %q", prefix, got, missing)
		}
	}
	if got, _ := in("ops-main/", "", files); !slices.Equal(got, []string{"source:ops/README.md", "source:ops/ops/a.md", "source:ops/ops/deep/b.md", "source:ops/opsx/d.md"}) {
		t.Errorf("of the whole repository: %v", got)
	}
	if got, missing := in("ops-main/", "ops", map[string]string{"x": "", "ops/a.md": "# A", "ops/big.md": strings.Repeat("a", 256<<10+1)}); !slices.Equal(got, []string{"source:ops/ops/a.md"}) || !strings.Contains(missing, "left out") {
		t.Errorf("with a file that is too big: %v, %q", got, missing)
	}
	noise := make([]byte, 200000) // which no compression makes smaller
	_, _ = rand.Read(noise)
	for what, c := range map[string]struct {
		data []byte
		want string
	}{
		"no archive":       {[]byte("<html>sign in</html>"), "no tar"},
		"half an archive":  {archive(t, "x/", files)[:200], "does not read"},
		"above the bounds": {archive(t, "x/", map[string]string{"ops/a.md": "# A", "photo.jpg": string(noise)}), "maxBytes"},
	} {
		s.push("acme", "ops", files, map[string]any{"directory": "ops"})
		s.mu.Lock()
		s.archives["/acme/ops.tar.gz"] = c.data
		s.mu.Unlock()
		s.clock.Advance(time.Hour)
		if _, missing := books(t, v); !strings.Contains(missing, c.want) {
			t.Errorf("%s: %q, want %q", what, missing, c.want)
		}
	}
}

// What a runbook says of itself, in the forms that people write, and what does not read leaves it with
// its name.
func TestTheFrontMatter(t *testing.T) {
	s := newStand(t, nil, httptest.NewServer)
	v := s.content()
	s.carry("base", map[string]string{
		"runbooks/one.md":     "---\ntitle: ignored\nmatch: {service: cart}\n---\n\nText.\n# The cart\n",
		"runbooks/list.md":    "---\r\nmatch:\r\n  service:\r\n    - cart\r\n    - shop\r\n---\r\n# In a list\r\n",
		"runbooks/number.md":  "---\nmatch: {service: 42}\n---\n",
		"runbooks/open.md":    "---\nmatch: {service: cart}\n# It never ends\n",
		"runbooks/broken.md":  "---\nmatch: [\n---\n# Broken\n",
		"runbooks/long.md":    "---\nmatch: {service: cart}\nx: " + strings.Repeat("a", 5000) + "\n---\n# Long\n",
		"runbooks/nothing.md": "---\nmatch: {service: []}\n---\n# Nothing\n",
		"runbooks/plain.md":   "## Second\n#No\n# Plain   text \n",
	}, nil)
	all, err := v.Runbooks(acme(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, b := range all.List {
		titles[strings.TrimPrefix(b.Name, "base/runbooks/")] = b.Title
	}
	for name, want := range map[string]string{"one.md": "The cart", "list.md": "In a list", "number.md": "number.md", "open.md": "It never ends", "broken.md": "Broken", "long.md": "Long", "nothing.md": "Nothing", "plain.md": "Plain text"} {
		if titles[name] != want {
			t.Errorf("the title of %s is %q, want %q", name, titles[name], want)
		}
	}
	if len(all.Missing) != 3 || !strings.Contains(all.Missing[0], "broken.md") || !strings.Contains(all.Missing[1], "long.md") || !strings.Contains(all.Missing[2], "nothing.md") {
		t.Errorf("what does not read is %q", all.Missing)
	}
	if got, _ := books(t, v, map[string]string{"service": "cart"}); !slices.Equal(got, []string{"base/runbooks/list.md", "base/runbooks/one.md"}) {
		t.Errorf("for the cart there are %v", got)
	}
	if got, _ := books(t, v, map[string]string{"service": "42"}); !slices.Equal(got, []string{"base/runbooks/number.md"}) {
		t.Errorf("for 42 there are %v", got)
	}
}

// A pack whose files are not those that install verified gives nothing, and that is said.
func TestAPackThatChanged(t *testing.T) {
	s := newStand(t, nil, httptest.NewServer)
	v := s.content()
	s.carry("acme/connector-x", nil, errors.New("content/acme/connector-x hashes to another digest"))
	if _, err := v.Read(acme(t), "acme/connector-x/runbooks/host.md"); !errors.Is(err, content.ErrUnavailable) {
		t.Errorf("its file is read with %v", err)
	}
	if got, missing := books(t, v); len(got) != 0 || !strings.Contains(missing, "acme/connector-x") {
		t.Errorf("its runbooks are %v, %q", got, missing)
	}
}

// The address in an alert is looked for among the pages of the sources, and nothing outside them is
// dialled.
func TestAnAddressIsNeverFollowed(t *testing.T) {
	s := newStand(t, nil, httptest.NewServer)
	v := s.content()
	s.push("acme", "docs", map[string]string{"runbooks/a b.md": "# A"}, nil)
	const pages = "https://git.example.com/acme/docs/src/branch/main/"
	for at, want := range map[string]error{
		pages + "runbooks/a%20b.md": nil,
		"https://GIT.example.com/acme/docs/src/branch/main/runbooks/a%20b.md?display=source#top": nil,
		pages + "runbooks/none.md": content.ErrNotFound,
		"http://git.example.com/acme/docs/src/branch/main/runbooks/a%20b.md":  content.ErrOutside,
		"https://git.example.com/acme/docs/src/branch/dev/runbooks/a%20b.md":  content.ErrOutside,
		"https://git.example.com.evil.example/acme/docs/src/branch/main/x.md": content.ErrOutside,
		s.forge.URL + "/acme/docs.tar.gz":                                     content.ErrOutside,
	} {
		f, err := v.Read(acme(t), at)
		if !errors.Is(err, want) || err == nil && f.Name != "source:docs/runbooks/a b.md" {
			t.Errorf("%s is %+v, %v; want %v", at, f, err, want)
		}
	}
	if got := s.requests(); len(got) != 1 {
		t.Errorf("the forge was asked %q; want for the archive once", got)
	}
}

// With no dialer the texts of the bundles are there, and the sources are said to be missing.
func TestWithNoDialer(t *testing.T) {
	s := newStand(t, nil, httptest.NewServer)
	v := s.content()
	s.carry("base", map[string]string{"runbooks/a.md": "# A"}, nil)
	s.push("acme", "docs", map[string]string{"runbooks/b.md": "# B"}, nil)
	if err := s.dialer.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, missing := books(t, v); !slices.Equal(got, []string{"base/runbooks/a.md"}) || !strings.Contains(missing, "docs") {
		t.Errorf("there is %v, %q", got, missing)
	}
	if st, _ := s.row.State(t.Context()); st != kernel.Active {
		t.Errorf("the row is %s", st)
	}
}

// A caller that leaves while the forge is slow says nothing of the source, and a row that unloads ends
// the read.
func TestASlowForge(t *testing.T) {
	s := newStand(t, nil, httptest.NewServer)
	v := s.content()
	s.push("acme", "docs", map[string]string{"runbooks/a.md": "# A"}, nil)
	came := make(chan struct{}, 2)
	s.answers(func(_ http.ResponseWriter, r *http.Request) { came <- struct{}{}; <-r.Context().Done() })
	ctx, cancel := context.WithCancel(acme(t))
	go func() { <-came; cancel() }()
	if _, err := v.Runbooks(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("a caller that left hears %v", err)
	}
	s.answers(nil)
	if got, missing := books(t, v); len(got) != 1 || missing != "" {
		t.Errorf("the next one gets %v, %q", got, missing)
	}
	s.answers(func(_ http.ResponseWriter, r *http.Request) { came <- struct{}{}; <-r.Context().Done() })
	s.clock.Advance(time.Hour)
	done := make(chan error, 1)
	go func() { _, err := v.Runbooks(acme(t), nil); done <- err }()
	<-came
	if err := s.row.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("a read of a row that unloads ends with %v", err)
	}
}

func TestTheConfigIsChecked(t *testing.T) {
	source := func(k string, v any) map[string]any {
		x := map[string]any{"name": "docs", "archive": "https://git.example.com/a.tar.gz", k: v}
		return map[string]any{"sources": []any{x}}
	}
	for what, cfg := range map[string]map[string]any{
		"a name":                  source("name", "Docs/1"),
		"no archive":              source("archive", ""),
		"a file":                  source("archive", "file:///etc/passwd"),
		"a credential in the URL": source("archive", "https://me:pw@git.example.com/a.tar.gz"),
		"a directory that leaves": source("directory", "../x"),
		"pages with no slash":     source("pages", "https://git.example.com/docs"),
		"a scheme":                source("auth", map[string]any{"scheme": "digest"}),
		"basic without a secret":  source("auth", map[string]any{"scheme": "basic"}),
		"a CA":                    source("ca", "none"),
		"two of a name":           {"sources": []any{source("name", "a")["sources"].([]any)[0], source("name", "a")["sources"].([]any)[0]}},
		"a secret over http":      {"sources": []any{map[string]any{"name": "docs", "archive": "http://git.example.com/a.tar.gz", "auth": map[string]any{"secret": "x"}}}},
		"a refresh":               {"refresh": "0s"},
	} {
		if _, err := contentrow.Plugin.Decode(cfg); err == nil {
			t.Errorf("%s is taken", what)
		}
	}
	if _, err := contentrow.Plugin.Decode(source("directory", "ops/runbooks")); err != nil {
		t.Errorf("a good one is refused: %v", err)
	}
}

// Two tenants may name the same archive under the same name, each with a credential of its own. The copy
// that the forge gave to one is never read for the other, whichever asks first.
func TestOneArchiveForTwoTenants(t *testing.T) {
	s := newStand(t, nil, httptest.NewTLSServer)
	data := archive(t, "docs-main/", map[string]string{"runbooks/disk.md": "# of acme alone\n"})
	s.answers(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key-of-acme" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write(data)
	})
	ca, _ := json.Marshal(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.forge.Certificate().Raw})))
	for _, tenant := range []string{"acme", "globex"} {
		s.secrets.Seed(tenant, contentrow.ID, "", "forge", []byte("key-of-"+tenant))
		s.tenants.Config("", tenant, `{"sources":[{"name":"docs","archive":"`+s.forge.URL+`/docs.tar.gz","ca":`+string(ca)+`,"auth":{"secret":"forge"}}]}`)
	}
	v := s.content()
	const name = "source:docs/runbooks/disk.md"
	for range 2 {
		if f, err := v.Read(tenantsfake.As(t.Context(), "acme"), name); err != nil || !strings.Contains(string(f.Data), "of acme alone") {
			t.Errorf("the tenant whose credential the forge takes reads %+v, %v", f, err)
		}
		if f, err := v.Read(tenantsfake.As(t.Context(), "globex"), name); !errors.Is(err, content.ErrUnavailable) || f != nil {
			t.Errorf("the tenant whose credential the forge refuses reads %+v, %v; want ErrUnavailable", f, err)
		}
	}
}

// A source that a tenant takes out of its config, or renames, is gone with its copy: the row keeps none,
// and one that comes back is read again.
func TestTheCopyOfASourceThatWasRemoved(t *testing.T) {
	s := newStand(t, nil, httptest.NewServer)
	ctx, v := tenantsfake.As(t.Context(), "acme"), s.content()
	s.push("acme", "docs", map[string]string{"disk.md": "# old\n"}, nil)
	with, _ := json.Marshal(map[string]any{"sources": s.sources["acme"]})
	if f, err := v.Read(ctx, "source:docs/disk.md"); err != nil || !strings.Contains(string(f.Data), "old") {
		t.Fatalf("the source = %+v, %v", f, err)
	}
	s.tenants.Config("", "acme", `{"sources":[{"name":"others","archive":"`+s.forge.URL+`/none.tar.gz"}]}`)
	if f, err := v.Read(ctx, "source:docs/disk.md"); !errors.Is(err, content.ErrNotFound) {
		t.Errorf("a source that was renamed = %+v, %v; want ErrNotFound", f, err)
	}
	_, _ = v.Read(ctx, "source:others/disk.md")
	s.push("acme", "docs", map[string]string{"disk.md": "# new\n"}, nil)
	s.tenants.Config("", "acme", string(with))
	if f, err := v.Read(ctx, "source:docs/disk.md"); err != nil || !strings.Contains(string(f.Data), "new") {
		t.Errorf("a source that came back = %+v, %v; want it read again", f, err)
	}
}
