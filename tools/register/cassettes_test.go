// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// U3 holds a cassette that copies an upstream to the plugin that wraps it, and takes one that was
// written by hand anywhere (ADR-054 decision 15).
func TestCassettesStayWithTheirPlugin(t *testing.T) {
	r, err := parse([]byte(namesRegister))
	if err != nil {
		t.Fatal(err)
	}
	const byHand, copied = `{"cassette":1,"kind":"http","upstream":""}` + "\n", `{"cassette":1,"kind":"http","upstream":"queue","attribution":"a line"}` + "\n{}\n"
	for name, want := range map[[2]string]string{
		{"plugins/jobs-river/testdata/a.cassette.jsonl", copied}:                                  "",
		{"contrib/jobs-river/a.cassette.jsonl", copied}:                                           "",
		{"fixtures/jobs-river/a.cassette.jsonl", copied}:                                          "",
		{"sdk/def/a/v0/conformance/testdata/a.cassette.jsonl", byHand}:                            "",
		{"sdk/def/a/v0/testdata/a.jsonl", "{}\n"}:                                                 "",
		{".git/a.cassette.jsonl", copied}:                                                         "",
		{"sdk/def/a/v0/conformance/testdata/a.cassette.jsonl", copied}:                            "outside the directory",
		{"plugins/jobs-river-more/a.cassette.jsonl", copied}:                                      "outside the directory",
		{"fixtures/a.cassette.jsonl", copied}:                                                     "outside the directory",
		{"plugins/jobs-river/a.cassette.jsonl", strings.Replace(copied, "a line", "", 1)}:         "no attribution",
		{"plugins/jobs-river/a.cassette.jsonl", strings.Replace(copied, "queue", "river", 1)}:     "no entry",
		{"plugins/jobs-river/a.cassette.jsonl", strings.Replace(byHand, `,"upstream":""`, "", 1)}: "its header names no",
		{"plugins/jobs-river/a.cassette.jsonl", ""}:                                               "its first line is no header",
		{"plugins/jobs-river/a.jsonl", copied}:                                                    "whose name ends in",
	} {
		root := t.TempDir()
		file := filepath.Join(root, filepath.FromSlash(name[0]))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name[1]), 0o644); err != nil {
			t.Fatal(err)
		}
		cs, err := cassettes(root)
		if err != nil {
			t.Fatal(err)
		}
		got := lintCassettes(r, cs)
		if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || !strings.Contains(got[0], want) || !strings.HasPrefix(got[0], name[0]+": U3: ")) {
			t.Errorf("%s with %q: %q, want %q", name[0], name[1], got, want)
		}
	}
}

// The cassettes of the repository are found and pass.
func TestTheCassettesOfTheRepository(t *testing.T) {
	root := filepath.Join("..", "..")
	b, err := os.ReadFile(filepath.Join(root, registerFile))
	if err != nil {
		t.Fatal(err)
	}
	r, err := parse(b)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := cassettes(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(cs, func(c cassette) bool {
		return strings.HasPrefix(c.file, "plugins/llm-provider-openai-compatible/testdata/")
	}) {
		t.Errorf("the cassette of llm-provider-openai-compatible is not among %+v", cs)
	}
	if bad := lintCassettes(r, cs); len(bad) > 0 {
		t.Error(strings.Join(bad, "\n"))
	}
}
