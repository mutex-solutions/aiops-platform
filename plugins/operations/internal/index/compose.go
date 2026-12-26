// SPDX-License-Identifier: Apache-2.0

package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"
)

// maxEntry bounds one file of the repository, which a pull request of anyone writes.
const maxEntry = 1 << 20

// ComposeRequest is what a composition takes beside the repository and the document before
// it: the instant from which the lifetime counts, the data of the lint, whose Project is
// index.yaml's to say, and by <id>@<version> what was found in the artifacts.
type ComposeRequest struct {
	Now   time.Time
	Rules Rules
	Found map[string]Found
}

// Found is what whoever fetched the artifact of a version, and ran the gate or the suites
// on it, found: the content paths that it carries, the files of it that record tool text, and
// the outcome per release.
type Found struct {
	Content, ToolText []string
	Compat            []Compat
}

// settings is index.yaml, at the root of the repository: the name of the index, for how
// long a document is used, and whether it is the project index.
type settings struct {
	Name     string `json:"name"`
	Lifetime string `json:"lifetime"`
	Project  bool   `json:"project"`
}

// Compose reads the repository of an index, index.yaml and plugins/<owner>/<name>.yaml, and
// returns the document that follows prev, nil for the first, or no document where a finding
// is no warning. The serial is one above that of prev. A version keeps the compat that prev
// holds of it, with that of r.Found over it, and no entry states its own. An error is what
// is wrong with the repository as a whole.
func Compose(entries fs.FS, prev *Document, r ComposeRequest) (*Document, []Finding, error) {
	var set settings
	root, err := fs.ReadDir(entries, ".")
	if err != nil {
		return nil, nil, err
	}
	named := func(name string) int {
		return slices.IndexFunc(root, func(e fs.DirEntry) bool { return e.Name() == name })
	}
	i, j := named("index.yaml"), named("plugins")
	if i < 0 || j < 0 || !root[j].IsDir() { // a link is no directory here
		return nil, nil, errors.New("the repository of an index holds index.yaml and the directory plugins")
	}
	if err := read(entries, "index.yaml", root[i], &set); err != nil {
		return nil, nil, fmt.Errorf("index.yaml: %w", err)
	}
	life, err := time.ParseDuration(set.Lifetime)
	if err != nil || life < time.Hour || !kebab(set.Name) {
		return nil, nil, errors.New("index.yaml: it states name, in kebab-case, and lifetime, a duration of 1h or more")
	}
	doc := &Document{IndexVersion: Version, Name: set.Name, Serial: 1, Expires: r.Now.UTC().Truncate(time.Second).Add(life), Plugins: []Plugin{}}
	if prev != nil {
		if prev.Name != set.Name {
			return nil, nil, fmt.Errorf("index.yaml: the index is named %s, and the document before it %s", set.Name, prev.Name)
		}
		doc.Serial = prev.Serial + 1
	}
	r.Rules.Project = set.Project

	var found []Finding
	groups := map[string]string{} // the file of the entry that has the group
	err = fs.WalkDir(entries, "plugins", func(file string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		add := func(fs ...Finding) {
			for _, f := range fs {
				f.File = file
				found = append(found, f)
			}
		}
		var p Plugin
		if err := read(entries, file, e, &p); err != nil {
			add(Finding{Rule: RuleSchema, Text: err.Error()})
			return nil
		}
		if file != "plugins/"+p.ID+".yaml" {
			add(Finding{Rule: RulePath, Text: fmt.Sprintf("the entry of %s is the file plugins/%s.yaml", p.ID, p.ID)})
		}
		slices.SortStableFunc(p.Versions, func(a, b Release) int { return semver.Compare("v"+b.Version, "v"+a.Version) })
		for i, v := range p.Versions {
			f := r.Found[p.ID+"@"+v.Version]
			p.Versions[i].Content, p.Versions[i].ToolText = f.Content, f.ToolText
		}
		add(r.Rules.Lint(p)...)
		if _, name, _ := strings.Cut(p.ID, "/"); p.RenamedTo == "" {
			if other, taken := groups[name]; taken {
				add(Finding{Rule: RuleGroup, Text: fmt.Sprintf("the rows of %s and of the entry in %s both mount under the group %q, so no profile holds the two", p.ID, other, name)})
			}
			groups[name] = file
		}
		add(r.carry(&p, prev)...)
		doc.Plugins = append(doc.Plugins, p)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(doc.Plugins, func(a, b Plugin) int { return strings.Compare(a.ID, b.ID) })
	refused := func() bool { return slices.ContainsFunc(found, func(f Finding) bool { return !f.Warning }) }
	if refused() { // an entry that does not read is not listed, which says nothing of a rename to it
		return nil, found, nil
	}
	for _, p := range doc.Plugins {
		if q, ok := doc.plugin(p.RenamedTo); p.RenamedTo != "" && (!ok || q.RenamedTo != "") {
			found = append(found, Finding{File: "plugins/" + p.ID + ".yaml", Rule: RuleRename,
				Text: fmt.Sprintf("renamedTo names %s, which the index does not list, or lists as renamed in turn", p.RenamedTo)})
		}
	}
	found = append(found, doc.removed(prev)...)
	if refused() {
		return nil, found, nil
	}
	if why := doc.fault(); why != "" { // the compat of r.Found is of no entry, so the lint did not see it
		return nil, nil, fmt.Errorf("%w: %s", ErrFormat, why)
	}
	return doc, found, nil
}

// removed finds the ids and versions that prev lists and doc does not. What was published stays
// in the repository: a takedown is yanked and a rename is renamedTo, and once an entry were
// gone, no later composition would know the digests that it had.
func (d *Document) removed(prev *Document) []Finding {
	var out []Finding
	if prev == nil {
		return nil
	}
	for _, was := range prev.Plugins {
		f := func(what string) {
			out = append(out, Finding{File: "plugins/" + was.ID + ".yaml", Rule: RuleImmutable,
				Text: what + " was published and is gone: a published version stays, with yanked where it is taken down, and its entry with renamedTo where it has another id"})
		}
		p, ok := d.plugin(was.ID)
		if !ok {
			f(was.ID)
			continue
		}
		for _, v := range was.Versions {
			if p.release(v.Version) == nil {
				f(v.Version)
			}
		}
	}
	return out
}

// carry gives each version of p its compat. A version that prev lists keeps its digests, wherever the artifact moves: a publisher takes a new
// version for new bytes.
func (r ComposeRequest) carry(p *Plugin, prev *Document) []Finding {
	var out []Finding
	var before Plugin
	if prev != nil {
		before, _ = prev.plugin(p.ID)
	}
	for i := range p.Versions {
		v := &p.Versions[i]
		if len(v.Compat) > 0 {
			out = append(out, Finding{Rule: RuleCompat, Text: v.Version + " states compat, which the composition writes and no entry does"})
		}
		compat := slices.Clone(r.Found[p.ID+"@"+v.Version].Compat)
		if old := before.release(v.Version); old != nil && v.Version != "" {
			_, was, _ := strings.Cut(old.Artifact, "@")
			if !strings.HasSuffix(v.Artifact, "@"+was) || old.ManifestDigest != v.ManifestDigest {
				out = append(out, Finding{Rule: RuleImmutable, Text: fmt.Sprintf("%s was published at %s, and a published version does not change: publish a new one", v.Version, was)})
			}
			for _, c := range old.Compat {
				if !slices.ContainsFunc(compat, func(n Compat) bool { return n.Release == c.Release }) {
					compat = append(compat, c)
				}
			}
		}
		slices.SortFunc(compat, func(a, b Compat) int { return semver.Compare("v"+b.Release, "v"+a.Release) })
		v.Compat, v.Runtimes, v.Attestations = nonNil(compat), nonNil(v.Runtimes), nonNil(v.Attestations)
	}
	p.Versions = nonNil(p.Versions)
	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// read reads one YAML file of the repository into v by the names of its JSON form, and
// refuses a field that v has not. A file that is no regular file is refused, since a link
// of a pull request would read a file of the machine that composes.
func read(entries fs.FS, file string, e fs.DirEntry, v any) error {
	info, err := e.Info()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxEntry {
		return fmt.Errorf("not a regular file of at most %d bytes", maxEntry)
	}
	b, err := fs.ReadFile(entries, file)
	if err != nil {
		return err
	}
	var y any
	dec := yaml.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&y); err != nil {
		return fmt.Errorf("not a YAML document: %w", err)
	}
	if dec.Decode(new(any)) == nil {
		return errors.New("more than one YAML document")
	}
	j, err := json.Marshal(y)
	if err != nil {
		return err
	}
	strict := json.NewDecoder(bytes.NewReader(j))
	strict.DisallowUnknownFields()
	return strict.Decode(v)
}
