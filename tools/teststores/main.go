// SPDX-License-Identifier: Apache-2.0

// Command teststores starts the throwaway stores of the test jobs and reports them as
// shell assignments (ADR-064 decisions 36 and 55). It writes the loopback DSN and the
// store network's name and DSN for a container on it, and the same for the URL of the
// object store; -clean removes what an interrupted run left. Each store whose variable is
// unset is started through internal/container. Where no container runtime is present it
// starts no PostgreSQL and reports no DSN, since the steps then run on the embedded engine
// of sqlfake; the object store has no such engine, and the program fails.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

func main() {
	if served, err := container.Relay(os.Args); served {
		fmt.Fprintln(os.Stderr, "store relay:", err)
		os.Exit(1)
	}
	clean := flag.Bool("clean", false, "remove the store containers and networks started by this program")
	state := flag.String("state", ".runtime/stores.owner", "per-run ownership file for interrupted starts")
	flag.Parse()
	if err := run(context.Background(), container.Runtime{}, os.Getenv, *state, *clean, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "teststores:", err)
		os.Exit(1)
	}
}

// CI reads stores.env as literal assignments; make sources it in a shell. Never
// write shell syntax from an external DSN. External values already reach child
// processes through the environment, including keyword DSNs with spaces.
var literal = regexp.MustCompile(`^[a-zA-Z0-9_./:@%+=,?~-]+$`)

// store is a test store, with the variable that gives it to a process on the host.
type store struct{ engine, name, host string }

var stores = []store{
	{launch.StoreDatabase, "PostgreSQL", "AIOPS_TEST_DSN"},
	{launch.StoreObject, "the object store", "AIOPS_TEST_S3"},
}

// databaseVar says where the database that this program starts keeps its data: "memory", or on
// the disk of the container runtime where it is not set.
const databaseVar = "AIOPS_TEST_DATABASE"

const postgresVar = "AIOPS_TEST_POSTGRES"

func run(ctx context.Context, r container.Runtime, getenv func(string) string, state string, clean bool, out, errOut io.Writer) error {
	external := !slices.ContainsFunc(stores, func(s store) bool { return getenv(s.host) == "" })
	inherited := getenv("AIOPS_TEST_STORE_OWNER")
	if clean {
		data, err := os.ReadFile(state)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		owner := strings.TrimSpace(string(data))
		if (external || inherited != "") && inherited != owner {
			return errors.New("store state belongs to another run")
		}
		if err := r.CleanStores(ctx, owner); err != nil {
			return err
		}
		return os.Remove(state)
	}
	major := getenv(postgresVar)
	switch major {
	case "", "16", "18":
	default:
		return fmt.Errorf("%s must be 16 or 18, or left unset", postgresVar)
	}
	where := getenv(databaseVar)
	if where != "" && where != "memory" {
		return fmt.Errorf("%s is memory or not set, got %q", databaseVar, where)
	}
	// env is what this program reports: a given value is reported as it was given.
	env := map[string]string{}
	for _, key := range []string{"AIOPS_TEST_STORE_OWNER", "AIOPS_TEST_DSN", "AIOPS_TEST_S3", "AIOPS_TEST_NETWORK", "AIOPS_TEST_NETWORK_DSN", "AIOPS_TEST_NETWORK_S3"} {
		if value := getenv(key); literal.MatchString(value) {
			env[key] = value
		}
	}
	if external {
		if data, err := os.ReadFile(state); err == nil {
			if inherited == "" || strings.TrimSpace(string(data)) != inherited {
				return errors.New("store state belongs to another run")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return report(out, env)
	}
	// Record ownership before the first create. Never overwrite another run's
	// recovery handle, including after an interrupted start or failed cleanup.
	owner := container.NewStoreOwner()
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(state, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("reserve store state (use test-stores-clean after interruption): %w", err)
	}
	_, writeErr := fmt.Fprintln(f, owner)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return errors.Join(err, os.Remove(state))
	}
	env["AIOPS_TEST_STORE_OWNER"] = owner
	var started []container.Store
	for _, s := range stores {
		if getenv(s.host) != "" {
			continue
		}
		q := container.StoreRequest{Engine: s.engine, Owner: owner, RelayBinary: os.Executable, Memory: where != ""}
		if s.engine == launch.StoreDatabase {
			q.PostgresMajor = major
		}
		if len(started) > 0 { // both on one network
			q.Network = started[0].Network
		}
		st, err := r.StartStore(ctx, q)
		if errors.Is(err, launch.ErrNoRuntime) {
			if s.engine == launch.StoreDatabase && st.Owner == "" {
				fmt.Fprintln(errOut, "teststores: no container runtime and no AIOPS_TEST_DSN: PostgreSQL is the embedded engine of sqlfake")
				continue
			}
			fmt.Fprintf(errOut, "teststores: no container runtime; set %s for %s\n", s.host, s.name)
		}
		if err != nil {
			if st.Owner == "" && len(started) == 0 { // nothing is left
				return errors.Join(err, os.Remove(state))
			}
			return discard(r, owner, state, err)
		}
		started, env[s.host] = append(started, st), st.DSN
	}
	if len(started) == 0 { // nothing to clean
		delete(env, "AIOPS_TEST_STORE_OWNER")
		return errors.Join(os.Remove(state), report(out, env))
	}
	// A given store is not on a network of ours, so a run with one has the network that
	// its operator gives, or none, and the image path then names what it lacks.
	if len(started) == len(stores) {
		run, err := r.ExposeStore(ctx, started...)
		if err != nil {
			return discard(r, owner, state, err)
		}
		env["AIOPS_TEST_NETWORK"], env["AIOPS_TEST_NETWORK_DSN"], env["AIOPS_TEST_NETWORK_S3"] = run.Name, run.DSN, run.S3
	}
	if err := report(out, env); err != nil {
		return discard(r, owner, state, err)
	}
	return nil
}

func report(out io.Writer, env map[string]string) error {
	for _, key := range slices.Sorted(maps.Keys(env)) {
		if _, err := fmt.Fprintf(out, "%s=%s\n", key, env[key]); err != nil {
			return err
		}
	}
	return nil
}

// discard removes the stores of owner after the failure cause, and their recovery handle
// once they are gone.
func discard(r container.Runtime, owner, state string, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.CleanStores(ctx, owner); err != nil {
		return errors.Join(cause, err)
	}
	return errors.Join(cause, os.Remove(state))
}
