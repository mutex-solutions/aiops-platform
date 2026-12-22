// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/module"
)

// S3Var is the variable that gives a suite the object test store, as the URL
// http://<key id>:<secret>@<host>:<port>/<bucket> (ADR-064 decisions 37 and 55).
const S3Var = "AIOPS_TEST_S3"

// Needs says, for each test store, what of a run needs it, "" for nothing (ADR-064
// decision 37): the database for a plugin whose manifest declares state or whose test
// files import sqlfake or name AIOPS_TEST_DSN, and the object store for one whose test
// files name S3Var. A provider of blob on another store, a directory of its row, needs none.
type Needs struct{ DSN, S3 string }

// SmokeNeeds are those of plugin smoke, whose test-only profile boots aiops-base.
var SmokeNeeds = Needs{DSN: "plugin smoke", S3: "plugin smoke"}

// SiteNeeds are the needs of the build of the dist.yaml at path from modcache. What it
// cannot read is left to the build itself, which says why.
func SiteNeeds(path, modcache string) Needs {
	site, _ := readSite(path)
	return siteNeeds(site, modcache)
}

func siteNeeds(site Site, modcache string) Needs {
	var n Needs
	for _, p := range site.Plugins {
		esc, err := module.EscapePath(p.Path)
		if err != nil {
			continue
		}
		z, err := zip.OpenReader(filepath.Join(modcache, esc, "@v", p.Version+".zip"))
		if err != nil {
			continue
		}
		for _, f := range z.File {
			if !strings.Contains(f.Name, "/testdata/") {
				n.read(f.Name, "the module "+p.Path, func() ([]byte, error) { return readZip(f) })
			}
		}
		z.Close()
	}
	return n
}

// DirNeeds are the needs of the suites of the plugin directory dir, the ones that plugin
// check runs.
func DirNeeds(dir string) Needs {
	var n Needs
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p != dir && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")):
			return filepath.SkipDir
		case d.Type().IsRegular() && (d.Name() != "plugin.yaml" || filepath.Dir(p) == filepath.Clean(dir)):
			n.read(filepath.ToSlash(p), "the plugin in "+dir, func() ([]byte, error) { return os.ReadFile(p) })
		}
		return nil
	})
	return n
}

// read adds what the file name of who needs. It takes the fields of a manifest one by
// one, so that another fault of the manifest does not hide the state it declares.
func (n *Needs) read(name, who string, data func() ([]byte, error)) {
	switch {
	case n.DSN == "" && path.Base(name) == "plugin.yaml":
		var m struct {
			ID       string
			Durable  []any
			Uses     []struct{ Key string }
			Requires struct{ Definitions map[string]any }
		}
		b, _ := data()
		_ = yaml.Unmarshal(b, &m) // decodes the fields that it can
		stateful := len(m.Durable) > 0
		for _, k := range []string{"durable", "sql", "sqlDriver", "platformSql", "migrationSql"} {
			_, requires := m.Requires.Definitions[k]
			stateful = stateful || requires || slices.ContainsFunc(m.Uses, func(u struct{ Key string }) bool { return u.Key == k })
		}
		if stateful {
			n.DSN = "the suites of the stateful plugin " + m.ID
		}
	case (n.DSN == "" || n.S3 == "") && strings.HasSuffix(name, "_test.go"):
		b, _ := data()
		if n.DSN == "" && (bytes.Contains(b, []byte("/sdk/testkit/sqlfake\"")) || bytes.Contains(b, []byte("AIOPS_TEST_DSN"))) {
			n.DSN = "the suites of " + who + ", which run on PostgreSQL"
		}
		if n.S3 == "" && bytes.Contains(b, []byte(S3Var)) {
			n.S3 = "the suites of " + who + ", which name " + S3Var
		}
	}
}

// missing is the refusal of the image path where a store that n names is not given: it
// names each input and the reason (ADR-064 decision 37).
func (n Needs) missing(dsn, s3 string) error {
	var errs []error
	if n.DSN != "" && dsn == "" {
		errs = append(errs, fmt.Errorf("%s: the image path needs --dsn (or AIOPS_TEST_DSN), the DSN of the PostgreSQL test store: the builder image has no base layer and its embedded engine cannot fetch its binaries (ADR-064 decision 37)", n.DSN))
	}
	if n.S3 != "" && s3 == "" {
		errs = append(errs, fmt.Errorf("%s: the image path needs --s3 (or %s), the URL http://<key id>:<secret>@<host>:<port>/<bucket> of the object test store: the builder image starts no store (ADR-064 decision 37)", n.S3, S3Var))
	}
	return errors.Join(errs...)
}

// IsKernelStoreNetwork reports whether network is the kernel's store network, or a
// network of the test-store harness, which the builder image never joins (ADR-064
// decision 37). The harness names its networks aiops-store-*, and the Podman kernel
// network is aiops-kernel-*.
func IsKernelStoreNetwork(network string) bool {
	return network == "aiops-store" || network == "aiops-kernel" ||
		strings.HasPrefix(network, "aiops-store-") || strings.HasPrefix(network, "aiops-kernel-")
}

// runNetwork is the network of the builder container: none with no test store, and
// otherwise the network of the run that q names, on which the stores are, never the
// kernel's store network. A store with no network is refused: the container would run on
// one that holds no store. The authoring path makes a network together with the stores it
// starts (ADR-064 decision 37).
func runNetwork(q ImageRequest) (string, error) {
	switch given := q.DSN != "" || q.S3 != ""; {
	case !given && q.Network != "":
		return "", fmt.Errorf("--network %q needs a test store: the image path joins a network of a run only with --dsn or --s3 (ADR-064 decision 37)", q.Network)
	case !given:
		return "none", nil
	case q.Network == "":
		return "", errors.New("the image path with --dsn or --s3 needs --network (or AIOPS_TEST_NETWORK), the network of the run on which a container reaches the test stores: the builder container reaches no store of the host (ADR-064 decision 37)")
	case strings.EqualFold(q.Network, "none"):
		return "", errors.New("the image path with a test store joins a network of the run, not --network none (ADR-064 decision 37)")
	case IsKernelStoreNetwork(q.Network):
		return "", fmt.Errorf("the image path never joins the kernel's store network %q: name the network of the run (ADR-064 decision 37)", q.Network)
	}
	return q.Network, nil
}
