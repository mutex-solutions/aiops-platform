// SPDX-License-Identifier: Apache-2.0

package commandeval_test

import (
	"bytes"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-eval"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// The programs of the checkout. The runner writes two records with the name of the reading, after what
// its first argument asks for. The grader makes a row of each record.
const (
	runner = `package main

import ("fmt"; "os"; "time")

func main() {
	switch os.Args[1] {
	case "break":
		fmt.Println("one record")
		os.Exit(3)
	case "sleep":
		time.Sleep(time.Hour)
	}
	at, _ := os.Getwd()
	fmt.Fprintln(os.Stderr, "the runner runs in", at)
	fmt.Printf("%s 1\n%s 2\n", os.Args[2], os.Args[2])
}
`
	grader = `package main

import ("bufio"; "fmt"; "os"; "strings")

func main() {
	what, cases := os.Args[1], os.Args[2]
	if cases == "none" {
		fmt.Fprintln(os.Stderr, "there is no case")
		os.Exit(1)
	}
	var lines []string
	if what != "lint" {
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			lines = append(lines, in.Text())
		}
	}
	switch what {
	case "lint":
		fmt.Println("linted", cases)
	case "run":
		for _, l := range lines { fmt.Println(l, "right") }
	case "table":
		name, _, _ := strings.Cut(lines[0], " ")
		fmt.Printf("%s: %d rows of %s\n", name, len(lines), cases)
	case "accept":
		fmt.Println("two of three")
		if cases == "refused" {
			os.Exit(1)
		}
	}
}
`
)

func settings(up, cases, arg string) string {
	return "version: 1\ncases: " + cases + "\nrunner: {package: " + up + "runner, args: [" + arg + "]}\ngrader: {package: " + up + "grader}\n"
}

// checkout is a module with the two programs and four evaluations: one that works, with a reading that
// was kept and one whose rows are of another grader, and three that do not.
func checkout(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"go.mod": "module example.com/evaluation\n\ngo 1.26\n", "runner/main.go": runner, "grader/main.go": grader,
		"eval.yaml": settings("./", "cases", "go"), "broken/eval.yaml": settings("../", "cases", "break"),
		"slow/eval.yaml": settings("../", "cases", "sleep"), "unlinted/eval.yaml": settings("../", "none", "go"),
		"gate/eval.yaml": settings("../", "cases", "go") + "accept: true\n", "refused/eval.yaml": settings("../", "refused", "go") + "accept: true\n",
		"kept/records.jsonl": "kept 1\nkept 2\n", "kept/results.jsonl": "kept 1 right\nkept 2 right\n",
		"other/records.jsonl": "other 1\n", "other/results.jsonl": "other 1 wrong\n",
	} {
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of
// plugin check does. Its fixtures name a checkout, which only a test can make.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	at, fixtures := checkout(t), t.TempDir()
	for _, name := range []string{"cancel", "paths", "run"} {
		b, err := os.ReadFile(filepath.Join("fixtures", "commands", name+".json"))
		if err == nil {
			err = os.MkdirAll(filepath.Join(fixtures, "commands"), 0o755)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(fixtures, "commands", name+".json"), bytes.ReplaceAll(b, []byte("{evaluation}"), []byte(at)), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(row.Plugin, nil), fixtures), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5): one
// that is interrupted while a case runs stops the runner, and returns.
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of the command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// What the runner and the grader wrote is kept under the name of the reading, and is what a reading is
// made of again. A runner that fails leaves the records of the runs that ended.
func TestWhatIsKeptOfAReading(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	rec.Dir = checkout(t)
	kerneltest.Mount(root, p, row.Plugin)
	do := func(argv ...string) (code int, out, errOut string) {
		var o, e bytes.Buffer
		code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{Out: &o, Err: &e})
		return code, o.String(), e.String()
	}
	kept := func(reading string) map[string]string {
		files, err := os.ReadDir(filepath.Join(rec.Dir, reading))
		if err != nil {
			t.Fatal(err)
		}
		all := map[string]string{}
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(rec.Dir, reading, f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			all[f.Name()] = string(b)
		}
		return all
	}
	want := map[string]string{"records.jsonl": "r-1 1\nr-1 2\n", "results.jsonl": "r-1 1 right\nr-1 2 right\n", "reading.md": "r-1: 2 rows of cases\n"}
	code, out, said := do("eval", ".", "r-1")
	if code != 0 || out != want["reading.md"] || !strings.Contains(said, "linted cases\n") || !strings.Contains(said, "the runner runs in "+rec.Dir) {
		t.Fatalf("eval: exit %d, stdout %q, stderr %q", code, out, said)
	}
	if got := kept("r-1"); !maps.Equal(got, want) {
		t.Errorf("the reading holds %q, want %q", got, want)
	}
	if code, out, said := do("eval", ".", "r-1", "--again"); code != 0 || out != want["reading.md"] || strings.Contains(said, "build the runner") {
		t.Errorf("eval --again: exit %d, stdout %q, stderr %q", code, out, said)
	}
	if code, _, said := do("eval", "broken", "r-2"); code != 1 || !maps.Equal(kept("r-2"), map[string]string{"records.jsonl": "one record\n"}) {
		t.Errorf("a runner that fails: exit %d, stderr %q, and the reading holds %q", code, said, kept("r-2"))
	}
	// An evaluation with a gate has it judge the reading, and a refusal keeps its reasons.
	want = map[string]string{"records.jsonl": "r-4 1\nr-4 2\n", "results.jsonl": "r-4 1 right\nr-4 2 right\n", "reading.md": "r-4: 2 rows of cases\n", "accepted.md": "two of three\n"}
	if code, out, said := do("eval", "gate", "r-4"); code != 0 || out != want["reading.md"]+want["accepted.md"] || !maps.Equal(kept("r-4"), want) {
		t.Errorf("a gate: exit %d, stdout %q, stderr %q, and the reading holds %q", code, out, said, kept("r-4"))
	}
	if code, out, _ := do("eval", "gate", "r-4", "--again"); code != 0 || out != want["reading.md"]+want["accepted.md"] {
		t.Errorf("a gate again: exit %d, stdout %q", code, out)
	}
	if code, out, _ := do("eval", "refused", "r-5"); code != 1 || !strings.HasSuffix(out, "two of three\n") || kept("r-5")["accepted.md"] != "two of three\n" {
		t.Errorf("a gate that refuses: exit %d, stdout %q, and the reading holds %q", code, out, kept("r-5"))
	}
	if code, _, _ := do("eval", "unlinted", "r-3"); code != 1 {
		t.Errorf("cases that the lint refuses: exit %d", code)
	} else if _, err := os.Stat(filepath.Join(rec.Dir, "r-3")); err == nil {
		t.Error("cases that the lint refuses were run")
	}
}

// The file says where the cases are and which two packages of the checkout are the programs, and
// nothing that go would fetch or read as a flag.
func TestTheFileOfAnEvaluation(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	rec.Dir = t.TempDir()
	kerneltest.Mount(root, p, row.Plugin)
	good := settings("./", "cases", "go")
	for name, c := range map[string]struct{ text, want string }{
		"another version":       {strings.Replace(good, "version: 1", "version: 2", 1), "version 2"},
		"no cases":              {strings.Replace(good, "cases: cases\n", "", 1), "cases names no directory"},
		"another key":           {good + "judge: x\n", "judge"},
		"two documents":         {good + "---\n" + good, "more than one YAML document"},
		"a module":              {strings.Replace(good, "./runner", "example.com/runner@latest", 1), "directories of the checkout"},
		"a flag":                {strings.Replace(good, "./grader", "-toolexec=x", 1), "directories of the checkout"},
		"a pattern":             {strings.Replace(good, "./grader", "./...", 1), "directories of the checkout"},
		"a package that is not": {good, "the build of the grader"},
	} {
		if err := os.WriteFile(filepath.Join(rec.Dir, "eval.yaml"), []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		var said bytes.Buffer
		if code, err := rec.Dispatch(t.Context(), []string{"eval", ".", "r"}, commands.Streams{Out: &said, Err: &said}); code != 1 || !strings.Contains(said.String(), c.want) {
			t.Errorf("%s: exit %d, %v, and it says %q; want %q", name, code, err, said.String(), c.want)
		}
	}
}
