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

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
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
// signed manifest that the run is judged against, the address of the unit, which the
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
	signed := t.Signed
	var err error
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
	kept, kerr := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	addr, aerr := endpoint(q.Home, q.ID)
	if err = errors.Join(err, kerr, aerr); err != nil {
		return launch.SuiteReport{}, err
	}
	files[runManifest], files[runAddress] = kept, []byte(addr+"\n")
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
	b, err := os.ReadFile(filepath.Join(home, "sidecars.json"))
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
