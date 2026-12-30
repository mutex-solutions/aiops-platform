// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/mod/semver"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/repos"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/review"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The index commands (ADR-061 decision 88; ADR-067 decisions 14 to 19). A document is fetched,
// the signature beside it is verified over its raw bytes with the key of the index, and only then
// a parser sees it: fetched is the one way in. An index is trusted for discovery alone.

// The bounds of a document and of its signature, and the time to fetch both.
const (
	maxDocument  = 16 << 20
	maxSignature = 64 << 10
	documentWait = 2 * time.Minute
)

// signatureSuffix is what the path and the URL of the detached signature of a document add.
const signatureSuffix = ".sigstore.json"

// parser is index.Read.
type parser func(verified []byte, name string, now time.Time, seen uint64) (*index.Document, error)

func (l Library) read(verified []byte, name string, now time.Time, seen uint64) (*index.Document, error) {
	parse := l.parse
	if parse == nil {
		parse = index.Read
	}
	d, err := parse(verified, name, now, seen)
	if err != nil {
		err = refused("%v", err)
	}
	return d, err
}

// AddIndex is index add.
func (l Library) AddIndex(ctx context.Context, r def.IndexRequest) (def.Change, error) {
	if r.Trust != "" {
		return def.Change{}, refused("index add does not write with an explicit trust file %s", r.Trust)
	}
	h, err := l.home(r.Home, "")
	if err != nil {
		return def.Change{}, err
	}
	e := trust.Entry{List: "indexes", Name: r.Name, URL: r.URL, PEM: r.KeyFile, IDs: trust.Set(r.IDs), Requires: trust.Set(r.RequireAttestations)}
	if r.KeyFile != def.Release {
		err = absolute("the key file", r.KeyFile)
	}
	if err == nil {
		err = def.IndexForm(r)
	}
	if err == nil && r.KeyFile != def.Release {
		_, _, e.PEM, err = trust.PublicKey(r.KeyFile)
	}
	if err != nil {
		return def.Change{}, err
	}
	return addTrust(ctx, h, "index add "+r.Name, e)
}

// verifier returns the key that verifies the document of an index: k, or for the release key, which
// trust.yaml names by its word, that of this binary.
func (l Library) verifier(ctx context.Context, k trust.Key) (*ecdsa.PublicKey, error) {
	if k.ID != def.Release {
		return k.Pub, nil
	}
	if ks := l.releaseKey(ctx); len(ks) > 0 {
		return ks[0].Pub, nil
	}
	return nil, refused("this binary carries no release key, which signs the index")
}

// keyOf reads the key of a request: a public key file, or the word release.
func (l Library) keyOf(ctx context.Context, file string) (*ecdsa.PublicKey, error) {
	if file == def.Release {
		return l.verifier(ctx, trust.Key{ID: file})
	}
	if err := absolute("the public key file", file); err != nil {
		return nil, err
	}
	k, _, _, err := trust.PublicKey(file)
	return k, err
}

// fetched returns the bytes at where, a path or a URL, once the signature beside them verifies over
// them with k. They are compared with nothing and read by nothing before.
func fetched(ctx context.Context, c def.Caller, where string, k *ecdsa.PublicKey) ([]byte, error) {
	from := func(ctx context.Context, at string, limit int64) ([]byte, error) { return get(ctx, c, at, limit) }
	if filepath.IsAbs(where) {
		from = readUpTo
	} else if !def.IndexURL(where) {
		return nil, usage("%q is neither an absolute path nor a URL of an index: https, or http on the loopback, with no user, query or fragment", where)
	}
	ctx, cancel := context.WithTimeout(ctx, documentWait)
	defer cancel()
	b, err := from(ctx, where, maxDocument)
	if err != nil {
		return nil, err
	}
	sig, err := from(ctx, where+signatureSuffix, maxSignature)
	if err != nil {
		return nil, fmt.Errorf("the signature of an index: %w", err)
	}
	if err := signing.VerifyBlob(k, sig, b); err != nil {
		return nil, refused("the signature of %s does not verify with the key of the index, and nothing reads the document: %v", where, err)
	}
	return b, nil
}

func readUpTo(_ context.Context, p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, refused("%v", err)
	}
	defer func() { _ = f.Close() }()
	return upTo(f, p, limit)
}

func upTo(r io.Reader, what string, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = refused("%s is larger than the %d bytes that a client of an index reads", what, limit)
	}
	return b, err
}

// get fetches at with no credential, and follows a redirect over https or on the host asked alone.
func get(ctx context.Context, caller def.Caller, at string, limit int64) ([]byte, error) {
	c := repos.Of(caller)
	c.CheckRedirect = func(q *http.Request, via []*http.Request) error {
		if caller.Registries != nil {
			q.Header.Del("Referer")
			if q.URL.User != nil {
				return def.ErrUnreachable
			}
		}
		if len(via) >= 10 || q.URL.Scheme != "https" && (via[0].URL.Scheme == "https" || q.URL.Host != via[0].URL.Host) {
			return refused("%s leads to %s, where no index is fetched", at, q.URL)
		}
		return nil
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(q)
	if err != nil {
		if caller.Registries != nil {
			return nil, def.ErrUnreachable
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if caller.Registries != nil {
			return nil, def.ErrUnreachable
		}
		return nil, refused("%s answers %s", at, resp.Status)
	}
	if caller.Registries != nil {
		return upTo(repos.Body{ReadCloser: resp.Body}, at, limit)
	}
	return upTo(resp.Body, at, limit)
}

// document returns the document of the index x: fetched, verified, held to the last one that the
// home keeps, and unless read-only, kept in its place (ADR-067 decision 14). The lock is taken for
// a new document alone, and the serial is judged again under it. No snapshot is taken or dropped:
// an operation of the process may still be pending, whose files Settle restores from it.
func (l Library) document(ctx context.Context, c def.Caller, h Home, x trust.Index, modes ...nameMode) (*index.Document, error) {
	k, err := l.verifier(ctx, x.Key)
	if err != nil {
		return nil, err
	}
	b, err := fetched(ctx, c, x.URL, k)
	if err != nil {
		return nil, err
	}
	var d *index.Document
	rel := "index/" + x.Name + ".json"
	judge := func() (bool, error) {
		last, err := os.ReadFile(h.path(rel))
		var seen struct{ Serial uint64 }
		if err == nil {
			err = json.Unmarshal(last, &seen)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, refused("%s, the last document of the index %s that this home accepted, does not read, and it says which serial is too low: %v", h.path(rel), x.Name, err)
		}
		if d, err = l.read(b, x.Name, time.Now(), seen.Serial); err != nil {
			err = fmt.Errorf("%w; the last document accepted is %s", err, h.path(rel))
		}
		return err == nil && !bytes.Equal(last, b), err
	}
	if fresh, err := judge(); err != nil || !fresh {
		return d, err
	}
	keep := func() error {
		note, err := h.replace(ctx, "index refresh "+x.Name, rel, b, judge)
		if note != "" {
			say(c, "%s", note)
		}
		return err
	}
	if len(modes) != 0 && modes[0].readOnly {
		if modes[0].keep != nil {
			*modes[0].keep = keep
		}
		return d, nil
	}
	return d, keep()
}

// kept returns the last document of the index name that the home accepted.
func (l Library) kept(h Home, name string) (*index.Document, error) {
	return l.keptAt(h, name, time.Now())
}

func (l Library) keptAt(h Home, name string, now time.Time) (*index.Document, error) {
	p := h.path("index/" + name + ".json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, refused("the home keeps no document of the index %s, by which the artifact under incoming/ was found: %v", name, err)
	}
	return l.read(b, name, now, 0)
}

// Resolve finds what the index that def.IndexOf names lists for <id>@<version>, or for <id> its
// newest version that is not taken down.
func (l Library) Resolve(ctx context.Context, r def.SpecRequest) (def.Found, error) {
	return l.resolveIn(ctx, r, nameMode{})
}

type nameMode struct {
	kept, readOnly, stops bool
	keep                  *func() error
}

// resolveIn is Resolve in the document of the index as it is now, or, for what aiopsctl left for the
// kernel, in the one that the home keeps: aiopsctl accepted it for the same request, and the kernel
// may have no dialer (ADR-067 decisions 4 and 14).
func (l Library) resolveIn(ctx context.Context, r def.SpecRequest, mode nameMode) (def.Found, error) {
	id, version, ok := def.IndexSpec(r.Spec)
	if !ok {
		return def.Found{}, usage("%q is no spec that an index resolves: <id>@<version>, or <id> for the newest version", r.Spec)
	}
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return def.Found{}, err
	}
	t, err := h.readTrust()
	if err != nil {
		return def.Found{}, err
	}
	x, err := def.IndexOf(t.Listed(), id, r.Index)
	if err != nil {
		return def.Found{}, err
	}
	var d *index.Document
	if mode.kept {
		d, err = l.kept(h, x.Name)
	} else {
		d, err = l.document(ctx, r.Caller, h, t.Index(x.Name), mode)
		// An absent index may leave its place to the kept copy, never a document that failed verification.
		if mode.stops && errors.Is(err, def.ErrUnreachable) && ctx.Err() == nil {
			if old, kerr := l.kept(h, x.Name); kerr == nil {
				d, err = old, nil
			}
		}
	}
	if err != nil && mode.stops && ctx.Err() == nil {
		if old, kerr := l.keptAt(h, x.Name, time.Time{}); kerr == nil {
			if _, yerr := old.Resolve(id, version); errors.Is(yerr, index.ErrYanked) {
				d, err = old, nil
			}
		}
	}
	if err != nil {
		return def.Found{}, err
	}
	v, err := d.Resolve(id, version)
	var stop error
	if mode.stops && errors.Is(err, index.ErrYanked) {
		stop = review.Stop(def.StopTaken, "%v", err)
	} else if err != nil {
		err = refused("%v", err)
		if mode.stops {
			err = review.GateError(err)
		}
		return def.Found{}, err
	}
	// The id that a rename leads to is held to the patterns as the one asked for.
	if !x.MayList(v.ID) {
		err := refused("%s was renamed to %s, and trust.yaml lets the index %s list %v alone", id, v.ID, x.Name, x.IDs)
		if mode.stops {
			err = review.GateError(err)
		}
		return def.Found{}, err
	}
	i := slices.IndexFunc(d.Plugins, func(p index.Plugin) bool { return p.ID == v.ID })
	f := found(x.Name, d.Plugins[i], &v.Release)
	f.RenamedFrom = v.RenamedFrom
	return f, stop
}

// named returns what an index lists where the spec of r is resolved by one, and else its spec
// alone, a reference or a layout, which names the artifact itself.
func (l Library) named(ctx context.Context, r def.SpecRequest, modes ...nameMode) (def.Found, error) {
	if strings.HasPrefix(r.Spec, "oci://") || filepath.IsAbs(r.Spec) {
		if r.Index != "" {
			return def.Found{}, usage("the index %s resolves <id>@<version>, and %s names an artifact itself", r.Index, r.Spec)
		}
		return def.Found{Spec: r.Spec}, nil
	}
	if _, _, ok := def.IndexSpec(r.Spec); !ok {
		return def.Found{}, usage("%q is no spec: oci:// and a reference, the absolute path of a layout, or <id>@<version> of an index", r.Spec)
	}
	mode := nameMode{}
	if len(modes) > 0 {
		mode = modes[0]
	}
	return l.resolveIn(ctx, r, mode)
}

// viaText says what an index resolved, a rename first.
func viaText(f def.Found) string {
	out := fmt.Sprintf("the index %s lists %s@%s at %s", f.Index, f.ID, f.Version, f.Spec)
	if f.RenamedFrom != "" {
		out = fmt.Sprintf("%s was renamed to %s; %s", f.RenamedFrom, f.ID, out)
	}
	return out
}

// sayVia says it on the caller's terminal, which no control character that an index holds reaches.
func sayVia(c def.Caller, f def.Found) {
	text := viaText(f)
	if strings.ContainsFunc(text, unicode.IsControl) {
		text = strconv.Quote(text)
	}
	if f.Index != "" {
		say(c, "%s", text)
	}
}

// asListed refuses an artifact that is not the version that the index of f lists.
func asListed(f def.Found, pm pluginYAML) error {
	sum := fmt.Sprintf("sha256:%x", sha256.Sum256(pm.file))
	if f.Index == "" || pm.ID == f.ID && pm.Version == f.Version && sum == f.ManifestDigest {
		return nil
	}
	return fmt.Errorf("the index %s lists %s@%s with the plugin.yaml %s there, and the artifact is %s@%s with %s", f.Index, f.ID, f.Version, f.ManifestDigest, pm.ID, pm.Version, sum)
}

// through holds a to what the index of f lists, and to what trust.yaml asks of that index, as check
// 5 does of the record (ADR-067 decisions 18 and 19). An unsigned artifact has no verified
// attestation.
func (a *trusted) through(h Home, f def.Found) error {
	if f.Index == "" {
		return nil
	}
	if err := asListed(f, a.pluginYAML); err != nil {
		return refused("%v", err)
	}
	t, err := h.readTrust()
	if err != nil {
		return err
	}
	x := t.Index(f.Index)
	why := cmp.Or(t.Unlisted(f.Index, a.ID), x.Lacks(a.types))
	if why == "" && a.signer == "unsigned" && len(x.Types) > 0 {
		why = fmt.Sprintf("is signed by nobody, and %s requires attestations in trust.yaml (ADR-067 decision 18)", x.Who)
	}
	if why != "" {
		return refused("check 5: %s@%s %s", a.ID, a.Version, why)
	}
	a.index = f.Index
	return nil
}

// Search is plugin search. What an index lists outside its patterns is left out.
func (l Library) Search(ctx context.Context, r def.SearchRequest) ([]def.Found, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return nil, err
	}
	t, err := h.readTrust()
	if err != nil {
		return nil, err
	}
	xs := t.Listed()
	if r.Index != "" || len(xs) == 0 {
		x, err := def.IndexOf(xs, "", r.Index)
		if err != nil {
			return nil, err
		}
		xs = []def.Index{x}
	}
	var out []def.Found
	var errs []error
	for _, x := range xs {
		d, err := l.document(ctx, r.Caller, h, t.Index(x.Name))
		if err != nil {
			errs = append(errs, fmt.Errorf("the index %s: %w", x.Name, err))
			continue
		}
		for _, p := range d.Plugins {
			v := newest(p)
			f := found(x.Name, p, v)
			if (v != nil || p.RenamedTo != "") && x.MayList(p.ID) && f.Matches(r.Query) {
				out = append(out, f)
			}
		}
	}
	return out, errors.Join(errs...)
}

// newest returns the newest version of p that is not taken down, nil for none.
func newest(p index.Plugin) *index.Release {
	if i := slices.IndexFunc(p.Versions, func(v index.Release) bool { return v.Yanked == "" }); i >= 0 {
		return &p.Versions[i]
	}
	return nil
}

// found is the version v of p, nil for a renamed entry that has none, as the index name lists it.
func found(name string, p index.Plugin, v *index.Release) def.Found {
	f := def.Found{Index: name, ID: p.ID, RenamedTo: p.RenamedTo, Title: p.Title, Description: p.Description}
	if v == nil {
		return f
	}
	f.Version, f.Spec, f.ManifestDigest, f.License, f.Runtimes = v.Version, v.Artifact, v.ManifestDigest, v.License, v.Runtimes
	for _, in := range v.Integrates {
		f.Systems = append(f.Systems, in.System)
	}
	for _, a := range v.Attestations {
		f.Level = cmp.Or(f.Level, a.Level)
	}
	if len(v.Compat) > 0 {
		f.Release, f.Status = v.Compat[0].Release, v.Compat[0].Status
	}
	return f
}

// ComposeIndex is index compose (ADR-067 decision 15). It composes once to lint the entries and to
// learn which versions the document before does not list, reads the artifact of each, and composes
// again with what was found in them.
func (l Library) ComposeIndex(ctx context.Context, r def.ComposeIndexRequest) (def.ComposedIndex, error) {
	var out def.ComposedIndex
	err := absolute("the repository of the index", r.Dir)
	if err == nil && (!r.Check || r.Out != "") {
		err = absolute("the document", r.Out)
	}
	if err == nil && (r.Previous == "") != (r.Key == "") {
		err = usage("the document before this one and the key that verifies it are given together")
	}
	for _, a := range r.Against {
		if err == nil && (!semver.IsValid("v"+a.Version) || semver.Canonical("v"+a.Version)+semver.Build("v"+a.Version) != "v"+a.Version) {
			err = usage("%q is not the semantic version of a release", a.Version)
		}
		if err == nil {
			err = absolute("the signed manifest of the release", a.Manifest)
		}
	}
	if err != nil {
		return out, err
	}
	words, err := l.Box.DenyList(ctx)
	if err != nil {
		return out, err
	}
	var prev *index.Document
	if r.Previous != "" {
		k, err := l.keyOf(ctx, r.Key)
		if err != nil {
			return out, err
		}
		b, err := fetched(ctx, r.Caller, r.Previous, k)
		if err != nil {
			return out, err
		}
		if prev, err = l.read(b, nameOf(b), time.Time{}, 0); err != nil { // one that lapsed goes on
			return out, err
		}
	} else if _, err := os.Lstat(r.Out); err == nil && !r.Check {
		return out, refused("%s exists, and no document before this one is named: clients refuse a serial that starts again", r.Out)
	} else {
		say(r.Caller, "no document before this one is named, so its serial is 1")
	}
	q := index.ComposeRequest{Now: time.Now(), Rules: index.Rules{Marks: words.Marks, Tiers: words.Tiers}}
	d, lint, err := index.Compose(os.DirFS(r.Dir), prev, q)
	var read []launch.Diagnostic
	if err == nil && d != nil {
		if q.Found, read, err = l.examine(ctx, r, d, prev, q.Now); err != nil {
			return out, err
		}
		d, lint, err = index.Compose(os.DirFS(r.Dir), prev, q)
	}
	if err != nil {
		return out, refused("%s: %v", r.Dir, err)
	}
	for _, f := range lint {
		out.Findings = append(out.Findings, launch.Diagnostic{Check: f.Rule, File: f.File, Text: f.Text, Warning: f.Warning})
	}
	out.Findings = append(out.Findings, read...)
	if n := len(slices.DeleteFunc(slices.Clone(out.Findings), func(f launch.Diagnostic) bool { return f.Warning })); n > 0 {
		return out, refused("%d findings refuse the index in %s, and nothing is written", n, r.Dir)
	}
	out.Index = infoOf(d)
	if r.Check {
		return out, nil
	}
	b, err := d.Bytes()
	if err == nil {
		err = replace(r.Out, b)
	}
	if err == nil {
		out.Paths = []string{r.Out}
	}
	return out, err
}

// SignIndex is index sign.
func (l Library) SignIndex(ctx context.Context, r def.SignIndexRequest) (def.Written, error) {
	if err := cmp.Or(absolute("the document", r.Document), absolute("the key file", r.Key)); err != nil {
		return def.Written{}, err
	}
	k, err := privateKey(r.Caller, r.Key)
	if err != nil {
		return def.Written{}, err
	}
	b, err := readUpTo(ctx, r.Document, maxDocument)
	if err == nil { // the bytes of the one who signs
		_, err = l.read(b, nameOf(b), time.Now(), 0)
	}
	var sig []byte
	if err == nil {
		sig, err = signing.SignBlob(k, b)
	}
	if err == nil {
		err = replace(r.Document+signatureSuffix, sig)
	}
	if err != nil {
		return def.Written{}, err
	}
	return def.Written{Paths: []string{r.Document + signatureSuffix}}, nil
}

// VerifyIndex is index verify.
func (l Library) VerifyIndex(ctx context.Context, r def.VerifyIndexRequest) (def.IndexInfo, error) {
	k, err := l.keyOf(ctx, r.Key)
	if err != nil {
		return def.IndexInfo{}, err
	}
	b, err := fetched(ctx, r.Caller, r.Document, k)
	if err != nil {
		return def.IndexInfo{}, err
	}
	d, err := l.read(b, cmp.Or(r.Name, nameOf(b)), time.Now(), 0)
	if err != nil {
		return def.IndexInfo{}, err
	}
	return infoOf(d), nil
}

func infoOf(d *index.Document) def.IndexInfo {
	return def.IndexInfo{Name: d.Name, Serial: d.Serial, Expires: d.Expires, Plugins: len(d.Plugins)}
}

// nameOf is the name that a document states, for a request that expects none.
func nameOf(b []byte) string {
	var d struct{ Name string }
	_ = json.Unmarshal(b, &d)
	return d.Name
}

// replace puts data at p in one step, with the mode of a file that is published.
func replace(p string, data []byte) error {
	tmp := p + ".new"
	_ = os.Remove(tmp)
	err := signing.WriteNew(tmp, data, 0o644)
	if err == nil {
		err = os.Rename(tmp, p)
	}
	return err
}
