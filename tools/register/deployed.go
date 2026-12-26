// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// What the release composes and deploys, against the register: the clauses of U7 on the base provider
// allow-list, on default and bundle, and on each image and chart that a file of deploy/ or agent/ names
// (ADR-054 decisions 3, 10 and 12), and the names of a deployment that U1 reads (decision 14).

// composition is what dist/ holds: the bundles that each shipped profile lists, and the plugins of the rows of
// each bundle, those of a group among them, by their ids without the owner.
type composition struct {
	profiles map[string][]string
	bundles  map[string][]string
}

// row is one row of a bundle.
type row struct{ id, plugin string }

// rowsOf returns the rows of a bundle.yaml, those that a group holds included.
func rowsOf(v any) (out []row) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			out = append(out, rowsOf(x)...)
		}
	case map[string]any:
		id, _ := v["id"].(string)
		plugin, _ := v["plugin"].(string)
		if id != "" && plugin != "" {
			out = append(out, row{id, plugin})
		}
		for _, k := range sortedKeys(v) {
			out = append(out, rowsOf(v[k])...)
		}
	}
	return out
}

// readYAML reads the file at the path rel under root into v.
func readYAML(root, rel string, v any) error {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err == nil {
		err = yaml.Unmarshal(b, v)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	return nil
}

func readComposition(root string) (composition, error) {
	c := composition{map[string][]string{}, map[string][]string{}}
	files, _ := filepath.Glob(filepath.Join(root, "dist", "profiles", "*", "profile.yaml"))
	for _, f := range files {
		var p struct{ Bundles []string }
		if err := readYAML(root, repoPath(root, f), &p); err != nil {
			return c, err
		}
		c.profiles[filepath.Base(filepath.Dir(f))] = p.Bundles
	}
	files, _ = filepath.Glob(filepath.Join(root, "dist", "bundles", "*", "bundle.yaml"))
	for _, f := range files {
		var v any
		if err := readYAML(root, repoPath(root, f), &v); err != nil {
			return c, err
		}
		name := filepath.Base(filepath.Dir(f))
		c.bundles[name] = []string{}
		for _, r := range rowsOf(v) {
			c.bundles[name] = append(c.bundles[name], path.Base(r.plugin))
		}
	}
	return c, nil
}

// composedBy returns the shipped profiles that compose a row of the plugin.
func (c composition) composedBy(plugin string) (out []string) {
	for _, p := range sortedKeys(c.profiles) {
		if slices.ContainsFunc(c.profiles[p], func(b string) bool { return slices.Contains(c.bundles[b], plugin) }) {
			out = append(out, p)
		}
	}
	return out
}

// links returns the plugins that wrap or import the entry outside their tests.
func (e entry) links() []string {
	var out []string
	for _, p := range e.Plugins {
		out = append(out, path.Base(p))
	}
	for _, i := range e.Importers {
		if p, ok := strings.CutPrefix(i.Dir, "plugins/"); ok && !i.Tests {
			p, _, _ = strings.Cut(p, "/")
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// checkComposition holds the register to what dist/ composes. A row on the base provider allow-list is in the
// plugins of an entry that may be used (decision 10). An entry that a shipped profile composes says default
// (decision 3), so that its verdict is held to that, and one that is optional is in no profile (L22). The
// bundle of an entry is that of its plugins: one of dist/bundles that holds each row that they have, but for
// the commands, which a companion bundle of the name with -cli holds, or the one of its own that a plugin is
// published with, aiops-<plugin>.
func checkComposition(r register, c composition) (bad []string) {
	fail := func(id, format string, a ...any) { bad = append(bad, id+": "+fmt.Sprintf(format, a...)) }
	for _, row := range r.BaseProviders {
		if !slices.ContainsFunc(r.Entries, func(e entry) bool {
			return (e.Verdict == "ok" || e.Verdict == "ok-with-conditions") && slices.ContainsFunc(e.Plugins, func(p string) bool { return path.Base(p) == row })
		}) {
			fail(row, "a row on the base provider allow-list is in the plugins of no entry whose verdict is ok or ok-with-conditions (ADR-054 decisions 10 and 12)")
		}
	}
	for _, e := range r.Entries {
		if e.Default != nil && !*e.Default {
			for _, p := range e.links() {
				if by := c.composedBy(p); len(by) > 0 {
					fail(e.ID, "default is false, and %s composes %s (ADR-054 decision 3; L22)", strings.Join(by, ", "), p)
					break
				}
			}
		}
		_, shipped := c.bundles[e.Bundle]
		if own, ok := strings.CutPrefix(e.Bundle, "aiops-"); e.Bundle == "" || e.Bundle == "none" ||
			!shipped && ok && slices.ContainsFunc(e.Plugins, func(p string) bool { return path.Base(p) == own }) {
			continue
		}
		if !shipped {
			if len(c.bundles) == 0 {
				continue // a tree with no dist/
			}
			fail(e.ID, "the bundle %s is neither one of dist/bundles nor that of a plugin of the entry (ADR-054 decision 3)", e.Bundle)
			continue
		}
		for _, p := range e.Plugins {
			for _, b := range sortedKeys(c.bundles) {
				if b != e.Bundle && b != e.Bundle+"-cli" && slices.Contains(c.bundles[b], path.Base(p)) {
					fail(e.ID, "%s has a row in %s, and its bundle is %s (ADR-054 decision 3)", path.Base(p), b, e.Bundle)
				}
			}
		}
	}
	return bad
}

// deployed is an image or a chart that a file has a site run, with the digest or the version that it names.
type deployed struct{ file, name, version string }

var (
	deployRoots = []string{"deploy", "agent"}
	// An image is a name, with or without its tag, at its digest. The values of a chart write the name apart,
	// and there the tag stands alone.
	imageAt = regexp.MustCompile(`([A-Za-z0-9][\w./:-]*)@(sha256:[0-9a-f]{64})`)
)

// deployFiles calls do for each file of a deployment but the licence texts beside it.
func deployFiles(root string, do func(rel string, data []byte) error) error {
	for _, d := range deployRoots {
		err := filepath.WalkDir(filepath.Join(root, d), func(p string, de fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist) && p == filepath.Join(root, d):
				return fs.SkipDir
			case err != nil:
				return err
			case de.IsDir() && de.Name() == "THIRD_PARTY_LICENSES":
				return fs.SkipDir
			case de.IsDir():
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return do(repoPath(root, p), b)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// chart is what the register reads of a Chart.yaml.
type chart struct {
	Dependencies []struct{ Name, Alias, Version string }
}

func readDeployed(root string) (images, charts []deployed, err error) {
	err = deployFiles(root, func(rel string, data []byte) error {
		for _, m := range imageAt.FindAllStringSubmatch(string(data), -1) {
			images = append(images, deployed{rel, m[1], m[2]})
		}
		if path.Base(rel) != "Chart.yaml" {
			return nil
		}
		var c chart
		if err := yaml.Unmarshal(data, &c); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		for _, d := range c.Dependencies {
			charts = append(charts, deployed{rel, d.Name, d.Version})
		}
		return nil
	})
	return images, charts, err
}

// checkDeployed fails on an image that no entry holds at that digest and on a packaged chart that none holds at
// that version (decision 12). An image goes by its digest alone, since a file may name its registry or not.
func checkDeployed(r register, images, charts []deployed) (bad []string) {
	for _, im := range images {
		if !slices.ContainsFunc(r.Entries, func(e entry) bool {
			return slices.ContainsFunc(e.Images, func(i image) bool { return strings.HasSuffix(i.Ref, "@"+im.version) })
		}) {
			bad = append(bad, fmt.Sprintf("%s: no entry holds the image %s@%s (ADR-054 decision 12)", im.file, im.name, im.version))
		}
	}
	for _, ch := range charts {
		if !slices.ContainsFunc(r.Entries, func(e entry) bool {
			return slices.Contains(e.Modes, "ship") && (e.Pin == ch.version && slices.Contains(e.Names, ch.name) ||
				slices.ContainsFunc(e.Contains, func(c contained) bool { return c.Chart == ch.name && c.Version == ch.version }))
		}) {
			bad = append(bad, fmt.Sprintf("%s: no entry of the mode ship holds the chart %s %s (ADR-054 decision 12)", ch.file, ch.name, ch.version))
		}
	}
	return bad
}

var (
	database = regexp.MustCompile(`(?i)\bCREATE DATABASE\s+"?([\w-]+)`)
	metric   = regexp.MustCompile(`"(aiops_[a-z0-9_]+)"`)
)

// deploymentPlaces returns the names that a deployment gives (decision 14): the container ids of 00 section 3.2,
// which doc holds; the services, networks, volumes, configs and secrets of a compose file; the keys of the values
// of a chart and the name under which it holds each packaged chart; the databases; the metrics of the plugins;
// and test/acceptance/, whole.
func deploymentPlaces(root, doc string) (out []place, err error) {
	name := func(where, key, text string) { out = append(out, place{where + ": " + text, key, text}) }
	for _, id := range sec32(doc) {
		name(decisionsFile+" §3.2", "containers", id)
	}
	err = deployFiles(root, func(rel string, data []byte) error {
		for _, m := range database.FindAllStringSubmatch(string(data), -1) {
			name(rel, rel, m[1])
		}
		base := path.Base(rel)
		if ext := path.Ext(base); ext != ".yaml" && ext != ".yml" || strings.Contains(rel, "/templates/") {
			return nil
		}
		var v any
		if err := yaml.Unmarshal(data, &v); err != nil {
			return nil // more than one document, as a manifest of a cluster is
		}
		doc, _ := v.(map[string]any)
		if _, ok := doc["services"].(map[string]any); ok && strings.HasPrefix(rel, "deploy/compose/") {
			for _, part := range []string{"services", "networks", "volumes", "configs", "secrets"} {
				m, _ := doc[part].(map[string]any)
				for _, k := range sortedKeys(m) {
					name(rel+" "+part, rel, k)
				}
			}
		}
		if strings.HasPrefix(base, "values") {
			for _, k := range sortedKeys(doc) {
				name(rel, rel, k)
			}
		}
		if base == "Chart.yaml" {
			var c chart
			if err := yaml.Unmarshal(data, &c); err != nil {
				return err
			}
			for _, d := range c.Dependencies {
				if d.Alias != "" { // without one the key is that of the values
					name(rel, rel, d.Alias)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	plugins := filepath.Join(root, "plugins")
	err = filepath.WalkDir(plugins, func(p string, de fs.DirEntry, err error) error {
		if p == plugins && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || de.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range metric.FindAllStringSubmatch(string(b), -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				name(repoPath(root, p), "metrics", m[1])
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	scripts, err := lines(root, "test/acceptance")
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // the acceptance of a release comes with its first script
		return nil, err
	}
	return append(out, scripts...), nil
}

// review is the register check at a release (decision 11): a use that the release makes and that a blocker
// stands against fails it, and what an entry leaves to the owner is printed for them: each licence that they
// recorded by name, and each upstream of the release whose mark needs an approval.
func review(r register) (says, bad []string) {
	for _, e := range r.Entries {
		in := slices.DeleteFunc(slices.Clone(e.Modes), func(m string) bool { return !slices.Contains([]string{"link", "ship", "copy", "pull"}, m) })
		if len(in) == 0 && (len(e.Plugins) > 0 || e.Default != nil && *e.Default || slices.ContainsFunc(e.Importers, func(i importer) bool { return !i.Tests && strings.HasPrefix(i.Dir, "examples/") })) {
			in = e.Modes // it holds nothing of the upstream, and has a plugin or a pack that is named for it or speaks to it
		}
		if why := e.Blockers[1]; why != "" && len(in) > 0 {
			bad = append(bad, fmt.Sprintf("%s: use 1, the community release, is blocked: %s (ADR-054 decision 3)", e.ID, why))
		}
		if e.Mark == "needs-approval" && len(in) > 0 {
			says = append(says, fmt.Sprintf("mark to approve: %s (%s)", e.ID, strings.Join(in, ", ")))
		}
	}
	for _, l := range pythonByName {
		of := l.entry
		if l.item != "" {
			of += ", " + l.item
		}
		says = append(says, fmt.Sprintf("licence recorded by name: %s, for %s", l.licence, of))
	}
	return says, bad
}
