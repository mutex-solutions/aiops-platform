// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// kernelEngine is storeEngine that runs a kernel container too.
type kernelEngine struct {
	storeEngine
	kernel, refuse bool // it runs, and it does not start
}

func (e *kernelEngine) exec(ctx context.Context, c container.Cmd) ([]byte, error) {
	if line := strings.Join(c.Args, " "); strings.Contains(line, "aiops-kernel-") {
		e.calls = append(e.calls, c.Name+" "+line)
		switch {
		case c.Args[0] == "run" && e.refuse:
			return nil, errors.New("no memory left")
		case c.Args[0] == "run":
			e.kernel = true
		case !e.kernel:
			return nil, errors.New("No such container")
		case c.Args[0] == "rm":
			e.kernel = false
		}
		return nil, nil
	}
	return e.storeEngine.exec(ctx, c)
}

// call is the one call with every part of parts, "" for none or more than one.
func (e *kernelEngine) call(parts ...string) string {
	var found []string
	for _, c := range e.calls {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(c, p) }) {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

// The kernel container of plugin smoke of remote code boots a released image, whose signed
// manifest requires the keys of aiops-base (ADR-064 decision 35). So Boot starts both test
// stores on the network that the container joins, runs the shipped bootstrap on the database
// and gives the container the files that the rows name, and stop leaves none of it. The
// stores that the environment names are not used: a kernel leaves schemas and roles in them,
// and their role prefix is another's.
func TestBootOfRemoteSmokeHasTheStoresOfAiopsBase(t *testing.T) {
	noStores(t)
	t.Setenv("AIOPS_TEST_DSN", "postgres://given.example.test/x")
	t.Setenv("AIOPS_TEST_NETWORK", "aiops-run-given")
	t.Setenv("TMPDIR", t.TempDir())
	const image = "registry.test/aiops/release@sha256:" + "abababababababababababababababababababababababababababababababab"
	home := filepath.Join(t.TempDir(), "home")
	e := &kernelEngine{}
	boot := func(action string) error {
		_, err := Tools{Runtime: container.Runtime{Exec: e.exec}}.Boot(t.Context(), launch.BootRequest{Action: action, Image: image, Home: home, Profile: "smoke"})
		return err
	}
	left := func() []string {
		entries, err := os.ReadDir(os.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "aiops-refs-") {
				names = append(names, entry.Name())
			}
		}
		return names
	}
	if err := boot("start"); err != nil {
		t.Fatal(err)
	}
	db, objects := e.call("docker run ", container.PostgresImage), e.call("docker run ", container.ObjectStoreImage)
	bootstrap, kernel := e.call("docker exec ", "PGOPTIONS=-c aiops.bootstrap_role_prefix=aiops_ ", driver.BootstrapSQL), e.call("docker run ", "aiops-kernel-")
	network := regexp.MustCompile(` --network (\S+) `).FindString(db)
	refs := regexp.MustCompile(` --refs-dir (\S+)$`).FindStringSubmatch(kernel)
	if network == "" || !strings.Contains(objects, network) || !strings.Contains(kernel, network) || strings.Contains(db+objects, " -p ") || refs == nil ||
		!strings.Contains(kernel, "type=bind,readonly,src="+refs[1]+",dst="+refs[1]+" ") || strings.Contains(kernel, "AIOPS_TEST_") {
		t.Fatalf("the stores, the bootstrap and the kernel of the smoke: %q", e.calls)
	}
	if b, k := slices.Index(e.calls, bootstrap), slices.Index(e.calls, kernel); b < 0 || b > k {
		t.Errorf("the bootstrap ran at %d and the kernel at %d", b, k)
	}
	name := regexp.MustCompile(` --name (\S+) `).FindStringSubmatch(db)[1]
	b, err := os.ReadFile(filepath.Join(refs[1], "sql-runtime-dsn"))
	if u, uerr := url.Parse(string(b)); err != nil || uerr != nil || u.User.Username() != "aiops_s_runtime_login" || u.Host != name+":5432" {
		t.Errorf("sql-runtime-dsn = %q, %v; want the runtime login on %s", b, err, name)
	}
	if b, err := os.ReadFile(filepath.Join(refs[1], "s3-bucket")); err != nil || string(b) != container.ObjectStoreBucket {
		t.Errorf("s3-bucket = %q, %v", b, err)
	}
	// As smoke does after the attach: the kernel starts again on what it has.
	if err := boot("start"); err != nil || e.ran("docker run ") != 3 {
		t.Errorf("a second start: %v, %d containers run; want the three of the first", err, e.ran("docker run "))
	}
	if err := boot("stop"); err != nil || e.kernel || e.ran("docker rm -f -v ") != 1 || e.ran("docker network rm ") == 0 {
		t.Errorf("stop: %v, the kernel is left %t, the calls %q", err, e.kernel, e.calls)
	}
	if names := left(); len(names) > 0 {
		t.Errorf("stop left %q in the temporary directory", names)
	}
	// A store that does not start fails the boot, and nothing of the run is left.
	e.calls, e.fail = nil, "object-store"
	if err := boot("start"); err == nil || !strings.Contains(err.Error(), "no space left") || e.call("docker run ", "aiops-kernel-") != "" || len(left()) > 0 || e.ran("docker rm -f -v ") == 0 {
		t.Errorf("a store that does not start: %v, left %q, the calls %q", err, left(), e.calls)
	} // So does a kernel that does not start.
	e.calls, e.fail, e.refuse = nil, "", true
	if err := boot("start"); err == nil || !strings.Contains(err.Error(), "no memory left") || len(left()) > 0 || e.ran("docker rm -f -v ") == 0 {
		t.Errorf("a kernel that does not start: %v, left %q, the calls %q", err, left(), e.calls)
	}
}
