// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// A cassette is a file of JSON lines whose name ends in cassetteSuffix and whose first line is a
// header, the form that the note of 2026-12-23 at ADR-054 decision 15 fixes.
const cassetteSuffix = ".cassette.jsonl"

// cassette is one such file with the fields of its header.
type cassette struct {
	file        string // the repository path
	Cassette    int    // the version of the form
	Kind        string
	Upstream    *string // the id of an entry, or "" for a file written by hand
	Attribution string
	bad         string // why the header does not read
}

// cassettes finds every cassette under root, one in testdata too, and every other file of JSON
// lines that begins as one, which no reader of the form would find.
func cassettes(root string) ([]cassette, error) {
	var out []cassette
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		rel := repoPath(root, p)
		switch {
		case err != nil:
			return err
		case d.IsDir() && slices.Contains([]string{".git", ".python", ".claude"}, rel):
			return filepath.SkipDir
		case !d.Type().IsRegular() || !strings.HasSuffix(rel, ".jsonl"):
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		line, _ := bufio.NewReaderSize(f, 64<<10).ReadSlice('\n')
		c := cassette{file: rel}
		named, begins := strings.HasSuffix(rel, cassetteSuffix), bytes.HasPrefix(line, []byte(`{"cassette":`))
		switch err := json.Unmarshal(line, &c); {
		case !named && !begins:
			return nil
		case !named:
			c.bad = "it begins as a cassette, whose name ends in " + cassetteSuffix
		case err != nil:
			c.bad = "its first line is no header: " + err.Error()
		case c.Cassette != 1 || c.Kind == "" || c.Upstream == nil:
			c.bad = "its header names no version 1, kind and upstream"
		}
		out = append(out, c)
		return nil
	})
	return out, err
}

// lintCassettes is the clause of U3 on cassettes (decision 15): one that copies the output of an
// upstream names its entry and carries its attribution, and it sits in the directory of a plugin
// or a pack in the plugins of that entry, or in fixtures/<plugin>/ for one of them.
func lintCassettes(r register, cs []cassette) []string {
	var bad []string
	for _, c := range cs {
		say := func(format string, a ...any) {
			bad = append(bad, fmt.Sprintf("%s: U3: %s (ADR-054 decision 15)", c.file, fmt.Sprintf(format, a...)))
		}
		if c.bad != "" {
			say("%s", c.bad)
			continue
		}
		if *c.Upstream == "" {
			continue
		}
		i := slices.IndexFunc(r.Entries, func(e entry) bool { return e.ID == *c.Upstream })
		if i < 0 {
			say("the cassette names the upstream %q, which is no entry of the register", *c.Upstream)
			continue
		}
		if c.Attribution == "" {
			say("the cassette copies the output of the register entry %s and has no attribution", *c.Upstream)
		}
		if !slices.ContainsFunc(r.Entries[i].Plugins, func(p string) bool {
			return slices.ContainsFunc([]string{"plugins/", "contrib/", "fixtures/"}, func(d string) bool { return strings.HasPrefix(c.file, d+path.Base(p)+"/") })
		}) {
			say("the cassette copies the output of the register entry %s outside the directory and the fixtures of its plugins", *c.Upstream)
		}
	}
	return bad
}
