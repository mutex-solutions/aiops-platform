// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The index of the fake: it composes the entries of a repository, which it reads in JSON alone,
// into a document that it keeps in memory by path, with the id of the key that signed it, and
// serves one where Serve says. It lints one rule, that an entry is in the file of its id.

type document struct {
	operations.IndexInfo
	entries []indexEntry
	signer  string // the id of the key that signed it, "" for none
}

type indexEntry struct {
	ID, Title, Description, RenamedTo string
	Versions                          []indexVersion // newest first
}

type indexVersion struct {
	Version, Artifact, ManifestDigest, License, Yanked string
	Runtimes                                           []string
	Integrates                                         []struct{ System string }
	release, status                                    string
}

// Attestation is the digest of the attestation of the artifact at spec, of which the fake keeps none.
func (f *Fake) Attestation(spec string) string { return digestOf("attestation " + spec) }

// Serve serves the document at the path file, with its signature, as the index called name, and
// returns its URL. It serves what is there at each request, as the suite's Subject.Serve.
func (f *Fake) Serve(name, file string) string {
	url := "https://index.fake/" + name + ".json"
	f.mu.Lock()
	defer f.mu.Unlock()
	f.served[url] = file
	return url
}

// List has trust.yaml of the home dir name the index x and serves the document that lists has: each
// version of an entry, the newest first, and a renamed entry as one with no Version. It is what a
// reader of indexes is tested on, so no artifact is behind a version.
func (f *Fake) List(dir string, x operations.Index, has ...operations.Found) {
	d := &document{IndexInfo: operations.IndexInfo{Name: x.Name, Serial: 1, Expires: time.Now().Add(time.Hour)}, signer: x.KeyID}
	for _, h := range has {
		if n := len(d.entries); n == 0 || d.entries[n-1].ID != h.ID {
			d.entries = append(d.entries, indexEntry{ID: h.ID, Title: h.Title, Description: h.Description, RenamedTo: h.RenamedTo})
		}
		if v := (indexVersion{Version: h.Version, Artifact: h.Spec, ManifestDigest: h.ManifestDigest, License: h.License, Runtimes: h.Runtimes, release: h.Release, status: h.Status}); v.Version != "" {
			for _, s := range h.Systems {
				v.Integrates = append(v.Integrates, struct{ System string }{s})
			}
			e := &d.entries[len(d.entries)-1]
			e.Versions = append(e.Versions, v)
		}
	}
	d.Plugins = len(d.entries)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs[x.URL] = d
	st := &f.home(dir).state
	st.indexes = append(st.indexes, x)
}

// document returns a copy of the document at where, a path or a URL, that the key with id signed.
func (f *Fake) document(where, id string) (*document, error) {
	if !filepath.IsAbs(where) && !operations.IndexURL(where) {
		return nil, usage("%q is neither an absolute path nor a URL of an index", where)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.docs[cmp.Or(f.served[where], where)]
	if !ok {
		return nil, refused("%s holds no document this fake composed", where)
	}
	if d.signer == "" || d.signer != id {
		return nil, refused("the signature of %s does not verify with the key of the index", where)
	}
	out := *d
	return &out, nil
}

// indexKey is the id of the key of an index: a public key file, or the word release, whose key
// the fake does not carry.
func (f *Fake) indexKey(file string) (string, error) {
	if file == operations.Release {
		return "", refused("this fake carries no release key, which signs the index")
	}
	if err := absolute("the public key file", file); err != nil {
		return "", err
	}
	return f.publicKey(file)
}

func (s served) AddIndex(ctx context.Context, r operations.IndexRequest) (operations.Change, error) {
	return do(s, "AddIndex", func() (operations.Change, error) {
		err := homeOf(r.Home)
		if err == nil && r.KeyFile != operations.Release {
			err = absolute("the key file", r.KeyFile)
		}
		if err == nil {
			err = operations.IndexForm(r)
		}
		id := operations.Release
		if err == nil && r.KeyFile != operations.Release {
			id, err = s.f.publicKey(r.KeyFile)
		}
		if err != nil {
			return operations.Change{}, err
		}
		set := func(v []string) []string { return slices.Compact(slices.Sorted(slices.Values(v))) }
		notes, err := s.f.write(ctx, r.Home, func(st *state) error {
			if slices.ContainsFunc(st.indexes, func(x operations.Index) bool { return x.Name == r.Name }) {
				return refused("trust.yaml names the index %s already", r.Name)
			}
			st.indexes = append(st.indexes, operations.Index{Name: r.Name, URL: r.URL, KeyID: id, IDs: set(r.IDs), RequireAttestations: set(r.RequireAttestations)})
			return nil
		})
		ch := operations.Change{Notes: notes}
		if err != nil {
			return ch, err
		}
		ch.Written, ch.Outcome = []string{filepath.Join(r.Home, "trust.yaml")}, operations.NotRunning
		if s.f.cfg.Running {
			ch.Outcome, ch.Reason = operations.RestartRequired, operations.ReasonNotSubmitted
		}
		return ch, nil
	})
}

func (s served) ComposeIndex(ctx context.Context, r operations.ComposeIndexRequest) (operations.ComposedIndex, error) {
	return do(s, "ComposeIndex", func() (operations.ComposedIndex, error) {
		var out operations.ComposedIndex
		err := absolute("the repository of the index", r.Dir)
		if err == nil && (!r.Check || r.Out != "") {
			err = absolute("the document", r.Out)
		}
		if err == nil && (r.Previous == "") != (r.Key == "") {
			err = usage("the document before this one and the key that verifies it are given together")
		}
		if err != nil {
			return out, err
		}
		var prev document
		if r.Previous != "" {
			id, err := s.f.indexKey(r.Key)
			if err != nil {
				return out, err
			}
			d, err := s.f.document(r.Previous, id)
			if err != nil {
				return out, err
			}
			prev = *d
		}
		s.f.mu.Lock()
		_, exists := s.f.docs[r.Out]
		s.f.mu.Unlock()
		if exists && r.Previous == "" && !r.Check {
			return out, refused("%s exists, and no document before this one is named", r.Out)
		}
		d := &document{}
		var set struct{ Name, Lifetime string }
		if err := readJSON(filepath.Join(r.Dir, "index.yaml"), &set); err != nil {
			return out, err
		}
		life, err := time.ParseDuration(set.Lifetime)
		if err != nil {
			return out, refused("index.yaml: %v", err)
		}
		files, _ := filepath.Glob(filepath.Join(r.Dir, "plugins", "*", "*.yaml"))
		for _, p := range files {
			rel, _ := filepath.Rel(r.Dir, p)
			finding := func(check, format string, a ...any) {
				out.Findings = append(out.Findings, launch.Diagnostic{Check: check, File: filepath.ToSlash(rel), Text: fmt.Sprintf(format, a...)})
			}
			var e indexEntry
			if err := readJSON(p, &e); err != nil {
				finding("schema", "%v", err)
				continue
			}
			if filepath.ToSlash(rel) != "plugins/"+e.ID+".yaml" {
				finding("path", "the entry of %s is the file plugins/%s.yaml", e.ID, e.ID)
			}
			for i := range e.Versions {
				v := &e.Versions[i]
				if len(r.Against) > 0 && e.newest() == v {
					v.release, v.status = r.Against[0].Version, "gate-passed"
				}
				if a, err := s.f.artifactAt(v.Artifact); v.Yanked == "" {
					if err := cmp.Or(err, asListed(e.found(set.Name, v), a)); err != nil {
						finding("artifact", "%v", err)
					}
				}
			}
			d.entries = append(d.entries, e)
		}
		if len(out.Findings) > 0 {
			return out, refused("%d findings refuse the index in %s, and nothing is written", len(out.Findings), r.Dir)
		}
		d.IndexInfo = operations.IndexInfo{Name: set.Name, Serial: prev.Serial + 1, Expires: time.Now().UTC().Truncate(time.Second).Add(life), Plugins: len(d.entries)}
		if out.Index = d.IndexInfo; !r.Check {
			s.f.mu.Lock()
			s.f.docs[r.Out], out.Paths = d, []string{r.Out}
			s.f.mu.Unlock()
		}
		return out, ctx.Err()
	})
}

func readJSON(p string, v any) error {
	b, err := os.ReadFile(p)
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		return refused("%v", err)
	}
	return nil
}

func (s served) SignIndex(_ context.Context, r operations.SignIndexRequest) (operations.Written, error) {
	return do(s, "SignIndex", func() (operations.Written, error) {
		if err := cmp.Or(absolute("the document", r.Document), absolute("the key file", r.Key)); err != nil {
			return operations.Written{}, err
		}
		pw, err := password(r.Caller)
		if err != nil {
			return operations.Written{}, err
		}
		s.f.mu.Lock()
		defer s.f.mu.Unlock()
		k, ok := s.f.keys[r.Key]
		if !ok || !k.private || k.password != pw {
			return operations.Written{}, refused("%s is no private key this fake made, or the password is not its own", r.Key)
		}
		d, ok := s.f.docs[r.Document]
		if !ok {
			return operations.Written{}, refused("%s holds no document this fake composed", r.Document)
		}
		d.signer = k.id
		return operations.Written{Paths: []string{r.Document + ".signature"}}, nil
	})
}

func (s served) VerifyIndex(_ context.Context, r operations.VerifyIndexRequest) (operations.IndexInfo, error) {
	return do(s, "VerifyIndex", func() (operations.IndexInfo, error) {
		id, err := s.f.indexKey(r.Key)
		if err != nil {
			return operations.IndexInfo{}, err
		}
		d, err := s.f.document(r.Document, id)
		if err == nil {
			err = d.read(cmp.Or(r.Name, d.Name), 0)
		}
		if err != nil {
			return operations.IndexInfo{}, err
		}
		return d.IndexInfo, nil
	})
}

// read refuses a document of another name than name, of a serial below seen, and one that expired.
func (d *document) read(name string, seen uint64) error {
	switch {
	case d.Name != name:
		return refused("the document is that of another index: %s, not %s", d.Name, name)
	case d.Serial < seen:
		return refused("the serial %d is lower than one seen before, %d", d.Serial, seen)
	case !time.Now().Before(d.Expires):
		return refused("the document has expired")
	}
	return nil
}

// accept reads the document of x for the home at dir, and remembers its serial.
func (f *Fake) accept(ctx context.Context, dir string, x operations.Index) (*document, error) {
	d, err := f.document(x.URL, x.KeyID)
	if err != nil {
		return nil, err
	}
	_, err = f.write(ctx, dir, func(st *state) error {
		if err := d.read(x.Name, st.seen[x.Name]); err != nil {
			return err
		}
		if st.seen == nil {
			st.seen = map[string]uint64{}
		}
		st.seen[x.Name] = d.Serial
		return nil
	})
	return d, err
}

func (f *Fake) indexes(dir string) ([]operations.Index, error) {
	if err := homeOf(dir); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.home(dir).state.indexes), nil
}

func (s served) Search(ctx context.Context, r operations.SearchRequest) ([]operations.Found, error) {
	return do(s, "Search", func() ([]operations.Found, error) {
		xs, err := s.f.indexes(r.Home)
		if err != nil {
			return nil, err
		}
		if r.Index != "" || len(xs) == 0 {
			x, err := operations.IndexOf(xs, "", r.Index)
			if err != nil {
				return nil, err
			}
			xs = []operations.Index{x}
		}
		var out []operations.Found
		var errs []error
		for _, x := range xs {
			d, err := s.f.accept(ctx, r.Home, x)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			for _, e := range d.entries {
				v := e.newest()
				if f := e.found(x.Name, v); (v != nil || e.RenamedTo != "") && x.MayList(e.ID) && f.Matches(r.Query) {
					out = append(out, f)
				}
			}
		}
		return out, errors.Join(errs...)
	})
}

func (s served) Resolve(ctx context.Context, r operations.SpecRequest) (operations.Found, error) {
	return do(s, "Resolve", func() (operations.Found, error) { return s.f.resolve(ctx, r) })
}

func (f *Fake) resolve(ctx context.Context, r operations.SpecRequest) (operations.Found, error) {
	id, version, ok := operations.IndexSpec(r.Spec)
	if !ok {
		return operations.Found{}, usage("%q is no spec that an index resolves", r.Spec)
	}
	xs, err := f.indexes(r.Home)
	if err != nil {
		return operations.Found{}, err
	}
	x, err := operations.IndexOf(xs, id, r.Index)
	if err != nil {
		return operations.Found{}, err
	}
	d, err := f.accept(ctx, r.Home, x)
	if err != nil {
		return operations.Found{}, err
	}
	of := func(id string) indexEntry {
		i := slices.IndexFunc(d.entries, func(e indexEntry) bool { return e.ID == id })
		if i < 0 {
			return indexEntry{}
		}
		return d.entries[i]
	}
	e, from := of(id), ""
	if e.RenamedTo != "" && e.version(version) == nil {
		if !x.MayList(e.RenamedTo) {
			return operations.Found{}, refused("%s was renamed to %s, which the index %s may not list", id, e.RenamedTo, x.Name)
		}
		e, from = of(e.RenamedTo), id
	}
	v := e.version(version)
	if v == nil {
		return operations.Found{}, refused("the index %s lists no %s", x.Name, r.Spec)
	}
	if v.Yanked != "" {
		return operations.Found{}, refused("%s was taken down: %s", r.Spec, v.Yanked)
	}
	out := e.found(x.Name, v)
	out.RenamedFrom = from
	return out, nil
}

// named is what an index lists where it resolves the spec of r, and else the spec alone.
func (f *Fake) named(ctx context.Context, r operations.SpecRequest) (operations.Found, error) {
	if strings.HasPrefix(r.Spec, "oci://") || filepath.IsAbs(r.Spec) {
		if r.Index != "" {
			return operations.Found{}, usage("the index %s resolves <id>@<version>, and %s names an artifact itself", r.Index, r.Spec)
		}
		return operations.Found{Spec: r.Spec}, nil
	}
	return f.resolve(ctx, r)
}

// asListed refuses an artifact that is not the version that the index of f lists.
func asListed(f operations.Found, a *artifact) error {
	if a == nil || f.Index == "" || a.in.ID == f.ID && a.in.Version == f.Version {
		return nil
	}
	return refused("the index %s lists %s@%s, and the artifact is %s@%s", f.Index, f.ID, f.Version, a.in.ID, a.in.Version)
}

// newest is the newest version that is not taken down, nil for none; version is the one called v,
// or for "" the newest.
func (e indexEntry) newest() *indexVersion { return e.version("") }

func (e indexEntry) version(v string) *indexVersion {
	for i, x := range e.Versions {
		if x.Version == v || v == "" && x.Yanked == "" {
			return &e.Versions[i]
		}
	}
	return nil
}

func (e indexEntry) found(name string, v *indexVersion) operations.Found {
	f := operations.Found{Index: name, ID: e.ID, RenamedTo: e.RenamedTo, Title: e.Title, Description: e.Description}
	if v == nil {
		return f
	}
	f.Version, f.Spec, f.ManifestDigest, f.License, f.Runtimes, f.Release, f.Status = v.Version, v.Artifact, v.ManifestDigest, v.License, slices.Clone(v.Runtimes), v.release, v.status
	for _, in := range v.Integrates {
		f.Systems = append(f.Systems, in.System)
	}
	return f
}
