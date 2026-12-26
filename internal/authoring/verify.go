// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// The files of the run directory of plugin verify beside those of plugin check, whose
// names the binary fixes (internal/remotesuite): the address of the unit and the copies
// of the kernel pair and of the pin.
const (
	runAddress    = "address"
	runKernelKey  = "kernel/key.pem"
	runKernelCert = "kernel/cert.pem"
	runPin        = "pin/cert.pem"
)

// VerifyBound is the bound of the step suites of plugin verify of remote code, fixed in
// the code with no flag: once it passes, the runner container is stopped and removed and
// the step fails (ADR-061 decision 54, its note of 2026-12-07; ADR-041 decision 35, its
// addition of 2026-12-07; G3-D28).
var VerifyBound = 10 * time.Minute

// verifyRemote is Suite in the runtime remote for plugin verify (ADR-044 decision 33, its
// notes of 2026-11-28 to 2026-12-07; ADR-061 decisions 76 and 78 to 85): the binary that
// drives a remote process, the one that this aiopsctl embeds, run once in a runner
// container of q.RunnerImage on the network of the unit of q.ID that Unit started in the
// throwaway home q.Home. Its run directory holds the copy of plugin.yaml of q.Dir, the
// signed manifest that the run is judged against, q.Seed, q.Fixtures, the address of the unit, which the
// endpoint table of the home names, and copies of the kernel pair and of the pin of the
// home; the throwaway home itself stays outside it. With no embedded binary the answer
// is launch.ErrNotCarried. The run is bounded by VerifyBound. With q.Preflight it runs
// nothing and makes the checks that come before the runner container starts, so that
// plugin verify starts the unit only for a run that can happen (ADR-061 decision 81).
func (t Tools) verifyRemote(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	name := "suites/" + builder.RemoteBinary + ".test"
	var bin []byte
	if t.Suites != nil {
		bin, _ = fs.ReadFile(t.Suites, name)
	}
	if bin == nil {
		return launch.SuiteReport{}, fmt.Errorf("%w: this aiopsctl embeds no binary %s, which plugin verify of remote code runs; the release build compiles it into aiopsctl (ADR-044 decision 34)",
			launch.ErrNotCarried, name)
	}
	if q.Preflight {
		return launch.SuiteReport{}, t.Runtime.Preflight(ctx, q.RunnerImage, bin)
	}
	signed, err := t.Signed, error(nil)
	if q.Against != "" {
		signed, err = os.ReadFile(q.Against)
	}
	read := func(rel string) []byte {
		b, rerr := os.ReadFile(filepath.Join(q.Home, filepath.FromSlash(rel)))
		err = errors.Join(err, rerr)
		return b
	}
	files := map[string][]byte{
		runSigned:     signed,
		runKernelKey:  read("remote/kernel/key.pem"),
		runKernelCert: read("remote/kernel/cert.pem"),
		runPin:        read("remote/pins/" + q.ID + "/cert.pem"),
	}
	more, ferr := fixtures(q.Fixtures)
	maps.Copy(files, more)
	kept, kerr := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	addr, aerr := endpoint(q.Home, q.ID)
	if err = errors.Join(err, ferr, kerr, aerr); err != nil {
		return launch.SuiteReport{}, err
	}
	seed, _ := json.Marshal(q.Seed) // of strings alone
	files[runManifest], files[runAddress], files[runSeed] = kept, []byte(addr+"\n"), seed
	unit, _, _ := net.SplitHostPort(addr)
	test := "^TestActivation$"
	if len(q.Definitions) > 0 {
		test = "^TestSuites$/^(" + strings.Join(slices.Sorted(maps.Keys(q.Definitions)), "|") + ")$"
	}
	ctx, cancel := context.WithTimeout(ctx, VerifyBound)
	defer cancel()
	rep, err := t.Runtime.Run(ctx, container.Runner{Image: q.RunnerImage, Network: unit, Binary: bin, Files: files, Test: test})
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("the run passed its bound of %s, and its runner container was stopped and removed: %w", VerifyBound, err)
	}
	return rep, err
}

// endpoint is the address that the endpoint table of home gives the plugin id, the unit
// name with its port (ADR-047 decision 29).
func endpoint(home, id string) (string, error) {
	var table struct {
		Endpoints []struct{ Name, Address string }
	}
	b, err := os.ReadFile(filepath.Join(home, sidecars.TableFile))
	if errors.Is(err, fs.ErrNotExist) {
		b, err = os.ReadFile(filepath.Join(home, sidecars.TableBefore))
	}
	if err == nil {
		err = json.Unmarshal(b, &table)
	}
	if err != nil {
		return "", fmt.Errorf("the endpoint table of %s: %w", home, err)
	}
	for _, e := range table.Endpoints {
		if e.Name == id {
			return e.Address, nil
		}
	}
	return "", fmt.Errorf("the endpoint table of %s names no %s", home, id)
}

// lintMigrations is the lint of step 3 on the migrations of the plugin in dir: a finding
// for each statement that names an object outside the plugin's schema or that alters
// row-level security or a policy (ADR-064 decision 27). It reads the files that the durable
// leader would apply, from the plugin's value, and names the line of the source file that
// holds the text. A manifest that does not read is step 1's to report.
func lintMigrations(dir string) ([]launch.Diagnostic, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		return nil, nil
	}
	m, err := boot.ReadManifest("plugin.yaml", raw, boot.ManifestLenient)
	if err != nil || !slices.ContainsFunc(m.Durable, func(e any) bool {
		s, _ := e.(map[string]any)
		return s["kind"] == "schema" && s["migrator"] != true
	}) {
		return nil, nil
	}
	schema, err := driver.DerivedName(m.ID)
	if err != nil {
		return nil, err
	}
	files, err := plugingen.Migrations(dir)
	if err != nil {
		return nil, err
	}
	var out []launch.Diagnostic
	for _, name := range slices.Sorted(maps.Keys(files)) {
		ds := driver.LintMigration(schema, files[name])
		if len(ds) == 0 {
			continue
		}
		file, before := sourceOf(dir, files[name])
		for _, d := range ds {
			f := launch.Diagnostic{Check: "3", File: file, Line: before + d.Line, Text: name + ": " + d.Text}
			if file == "" { // the plugin puts the text together
				f.Line, f.Text = 0, fmt.Sprintf("%s:%d: %s", name, d.Line, d.Text)
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// sourceOf returns the Go or SQL file under dir that holds text as it is, by its slash path
// from dir, and the number of lines before it there; "" for none.
func sourceOf(dir, text string) (file string, before int) {
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		switch {
		case err != nil || file != "":
			return filepath.SkipAll
		case e.IsDir() && p != dir && (e.Name() == "testdata" || strings.HasPrefix(e.Name(), ".")):
			return filepath.SkipDir
		case e.IsDir() || !strings.HasSuffix(p, ".sql") && (!strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go")):
			return nil
		}
		b, _ := os.ReadFile(p)
		if head, _, ok := strings.Cut(string(b), text); ok {
			rel, _ := filepath.Rel(dir, p)
			file, before = filepath.ToSlash(rel), strings.Count(head, "\n")
		}
		return nil
	})
	return file, before
}
