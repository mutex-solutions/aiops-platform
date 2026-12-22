// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// verify is the build of plugin verify of in-process code (ADR-060 decision 46; ADR-044
// decision 1): a throwaway site build of the release that q.Against names and the
// module at the version and sum that the artifact records, resolved through the module
// source against that sum, whose tests the builder runs on the release's build list, and
// step 5 of plugin check, as smoke runs it; the manifest records the statement of the
// suites that ran. What it wrote and the test stores that it started are removed. It takes the local path: the builder image's
// aiopsctl runs dist build, which runs no suite of a registry, so the image path answers
// that the step is not carried.
func (t Tools) verify(ctx context.Context, q launch.BuildRequest) (launch.Built, error) {
	switch q.Builder {
	case "image":
		if in := containerTestInputs(stores{q.DSN, q.S3, q.Network}); in.dsn == "" || in.s3 == "" {
			return launch.Built{}, fmt.Errorf("%w: plugin verify of in-process code on the image path needs --dsn (or AIOPS_TEST_DSN) and --s3 (or %s), the URLs of its test stores, and runs step 5 of plugin check on the local path: --builder local runs them (ADR-060 decision 46; ADR-064 decision 37)",
				launch.ErrNotCarried, builder.S3Var)
		}
		return launch.Built{}, fmt.Errorf("%w: plugin verify of in-process code runs step 5 of plugin check on the local path, and the builder image runs no suite: --builder local runs them (ADR-060 decision 46)",
			launch.ErrNotCarried)
	case "local":
	default:
		return launch.Built{}, fmt.Errorf("the builder is image or local, not %q", q.Builder)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return launch.Built{}, err
	}
	tmp, err := os.MkdirTemp("", "aiopsctl-verify-")
	if err != nil {
		return launch.Built{}, err
	}
	defer os.RemoveAll(tmp)
	type plugin struct {
		Module  string `json:"module"`
		Version string `json:"version"`
		Sum     string `json:"sum"`
	}
	site, _ := json.Marshal(struct { // JSON is YAML, and quotes what the artifact supplies
		Release string   `json:"release"`
		Plugins []plugin `json:"plugins"`
	}{q.Against, []plugin{{q.Module, q.Version, q.Sum}}})
	yaml := filepath.Join(tmp, "dist.yaml")
	if err := os.WriteFile(yaml, site, 0o600); err != nil {
		return launch.Built{}, err
	}
	in, stop, err := t.testStores(ctx, builder.SiteNeeds(yaml, q.ModCache), stores{q.DSN, q.S3, ""}, false)
	if err != nil {
		return launch.Built{}, err
	}
	defer stop()
	r, err := builder.Build(ctx, builder.Request{DistYAML: yaml, Verify: true, Release: t.Signed, ModCache: q.ModCache, Mirrors: q.Mirrors, DSN: in.dsn, S3: in.s3,
		Proxy: os.Getenv("GOPROXY"), Out: filepath.Join(tmp, "build"), Cache: filepath.Join(cache, "aiopsctl"), Progress: t.Progress})
	return launch.Built{Manifest: r.Manifest}, err
}

// smoke is the build of plugin smoke (ADR-044 decision 1; ADR-060 decision 58, reading
// 1): the throwaway distribution of the release that q.Against names and the module of
// the plugin directory, then the boot of its test-only profile. On the image path the
// image's aiopsctl runs both, the boot inside its container, and prints the rows. The
// profile holds aiops-base, so each path has both test stores (testStores).
func (t Tools) smoke(ctx context.Context, q launch.BuildRequest) (launch.Built, error) {
	if q.Builder != "image" && q.Builder != "local" {
		return launch.Built{}, fmt.Errorf("the builder is image or local, not %q", q.Builder)
	}
	in, stop, err := t.testStores(ctx, builder.SmokeNeeds, stores{q.DSN, q.S3, q.Network}, q.Builder == "image")
	if err != nil {
		return launch.Built{}, err
	}
	defer stop()
	if q.Builder == "image" {
		var out bytes.Buffer
		_, err := builder.RunImage(ctx, builder.ImageRequest{Smoke: q.Plugin, Against: q.Against, ModCache: q.ModCache, Mirrors: q.Mirrors,
			DSN: in.dsn, S3: in.s3, Network: in.network, Progress: t.Progress, Stdout: &out})
		return launch.Built{Rows: ParseRows(out.String())}, err
	}
	tmp, err := os.MkdirTemp("", "aiopsctl-smoke-")
	if err != nil {
		return launch.Built{}, err
	}
	defer os.RemoveAll(tmp)
	cache, err := os.UserCacheDir()
	if err != nil {
		return launch.Built{}, err
	}
	r, err := builder.Build(ctx, builder.Request{Smoke: q.Plugin, Against: q.Against, Release: t.Signed, ModCache: q.ModCache, Mirrors: q.Mirrors, DSN: in.dsn, S3: in.s3,
		Proxy: os.Getenv("GOPROXY"), Out: filepath.Join(tmp, "build"), Cache: filepath.Join(cache, "aiopsctl"), Progress: t.Progress})
	if err != nil {
		return launch.Built{}, err
	}
	rows, err := BootWithDSN(ctx, r.Aiops, r.Manifest, q.Plugin, filepath.Join(tmp, "home"), in.dsn, t.Progress)
	return launch.Built{Manifest: r.Manifest, Rows: rows}, err
}

// rowLine is a row as plugin smoke prints it on stdout.
var rowLine = regexp.MustCompile(`^row (\S+): (\S+)(?: and waits for (.+))?$`)

// ParseRows reads the rows that plugin smoke printed, each a line
// "row <id>: <state>[ and waits for <key>, <key>]", "-" for a row with no fiber.
func ParseRows(out string) []launch.RowWait {
	var rows []launch.RowWait
	for _, l := range strings.Split(out, "\n") {
		if m := rowLine.FindStringSubmatch(l); m != nil {
			r := launch.RowWait{ID: m[1], State: kernel.State(strings.TrimPrefix(m[2], "-"))}
			if m[3] != "" {
				r.WaitsFor = strings.Split(m[3], ", ")
			}
			rows = append(rows, r)
		}
	}
	return rows
}

// Boot boots the test-only profile of plugin smoke with the DSN of AIOPS_TEST_DSN; see
// BootWithDSN.
func Boot(ctx context.Context, aiops string, manifest []byte, dir, home string, progress io.Writer) ([]launch.RowWait, error) {
	return smokeboot.Boot(ctx, aiops, manifest, dir, home, progress)
}

// BootWithDSN boots the test-only profile of plugin smoke with the throwaway PostgreSQL
// database of smokeboot; see smokeboot.BootWithDSN.
func BootWithDSN(ctx context.Context, aiops string, manifest []byte, dir, home, dsn string, progress io.Writer) ([]launch.RowWait, error) {
	return smokeboot.BootWithDSN(ctx, aiops, manifest, dir, home, dsn, progress)
}

// ApplyBootstrap applies the bootstrap of the site database roles to the throwaway
// database; see smokeboot.ApplyBootstrap.
func ApplyBootstrap(ctx context.Context, dsn, prefix string) error {
	return smokeboot.ApplyBootstrap(ctx, dsn, prefix)
}

// BootstrapDSN returns the DSN of one bootstrap principal; see smokeboot.BootstrapDSN.
func BootstrapDSN(dsn, prefix, principal string) (string, error) {
	return smokeboot.BootstrapDSN(dsn, prefix, principal)
}
