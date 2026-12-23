// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// stores are the test stores that a run takes: the DSN of the database, the URL of the
// object store and, for a container, the network that it reaches them on.
type stores struct{ dsn, s3, network string }

// env is the environment of the suites on s.
func (s stores) env() []string {
	var out []string
	if s.dsn != "" {
		out = append(out, "AIOPS_TEST_DSN="+s.dsn)
	}
	if s.s3 != "" {
		out = append(out, builder.S3Var+"="+s.s3)
	}
	return out
}

// containerTestInputs chooses the test stores of a container on the run network: a store
// that q names is unchanged; otherwise, when the request uses the environment's run
// network, AIOPS_TEST_NETWORK_DSN and AIOPS_TEST_NETWORK_S3 give the URLs by which a
// container on it reaches the stores, not the host's loopback AIOPS_TEST_DSN and
// AIOPS_TEST_S3. The local path keeps those two.
func containerTestInputs(q stores) stores {
	envNet := os.Getenv("AIOPS_TEST_NETWORK")
	given := q.network
	q.network = cmp.Or(given, envNet)
	pick := func(set, onNetwork, onHost string) string {
		if set == "" && envNet != "" && q.network == envNet {
			set = os.Getenv(onNetwork)
		}
		return cmp.Or(set, os.Getenv(onHost))
	}
	q.dsn = pick(q.dsn, "AIOPS_TEST_NETWORK_DSN", "AIOPS_TEST_DSN")
	q.s3 = pick(q.s3, "AIOPS_TEST_NETWORK_S3", builder.S3Var)
	return q
}

// testStores returns the test stores of a run that needs need: those that q names, those
// that the environment names, for a container only as far as it needs them, and for each that neither names the register's container, started for
// the run, which stop removes (ADR-064 decision 37). For a run on the host a store is
// published on the loopback interface. For a container, onNetwork, both are on an internal
// network of the run; there a run that is given one store starts none, since the operator's
// network is no place for a throwaway store, and the image path names what is missing.
// Without a container runtime a run on the host gets no DSN, and its suites and its boot take
// the embedded engine of sqlfake; the error names the variable of each other store that is
// missing.
func (t Tools) testStores(ctx context.Context, need builder.Needs, q stores, onNetwork bool) (_ stores, stop func(), err error) {
	stop = func() {}
	if onNetwork {
		given := q
		q = containerTestInputs(q)
		// What the shell exports for other runs is no request of this one: a store that
		// nothing needs would be refused for want of a network.
		if need.DSN == "" {
			q.dsn = given.dsn
		}
		if need.S3 == "" {
			q.s3 = given.s3
		}
		if q.dsn == "" && q.s3 == "" && need == (builder.Needs{}) {
			q.network = given.network
		}
	} else {
		q.dsn, q.s3 = cmp.Or(q.dsn, os.Getenv("AIOPS_TEST_DSN")), cmp.Or(q.s3, os.Getenv(builder.S3Var))
	}
	var missing, noObjects error
	var engines []string
	if need.DSN != "" && q.dsn == "" {
		engines = append(engines, launch.StoreDatabase)
		missing = fmt.Errorf("%s: no PostgreSQL test store: set AIOPS_TEST_DSN, or --dsn where the command takes it", need.DSN)
	}
	if need.S3 != "" && q.s3 == "" {
		engines = append(engines, launch.StoreObject)
		noObjects = fmt.Errorf("%s: no object test store: set %s, or --s3 where the command takes it", need.S3, builder.S3Var)
		missing = errors.Join(missing, noObjects)
	}
	if len(engines) == 0 || onNetwork && q != (stores{}) {
		return q, stop, nil
	}
	owner := container.NewStoreOwner()
	stop = func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := t.Runtime.CleanStores(cctx, owner); err != nil {
			t.say("the test stores of this run stay, labelled %s.owner=%s: %v", container.StoreLabel, owner, err)
		}
	}
	var started []container.Store
	for _, engine := range engines {
		t.say("test stores: starting the %s of this run, labelled %s.owner=%s", engine, container.StoreLabel, owner)
		network := ""
		if len(started) > 0 {
			network = started[0].Network
		}
		st, err := t.Runtime.StartStore(ctx, container.StoreRequest{Engine: engine, Owner: owner, Network: network, NetworkOnly: onNetwork, RelayBinary: relayBinary})
		if engine == launch.StoreDatabase && !onNetwork && errors.Is(err, launch.ErrNoRuntime) {
			t.say("test stores: no container runtime, so PostgreSQL is the embedded engine of sqlfake")
			missing, stop = noObjects, func() {} // there is nothing to clean
			continue
		}
		if err != nil {
			if len(started) > 0 {
				stop()
			}
			// The cause is text: a run that its stores stop is no run without a runtime.
			return stores{}, nil, fmt.Errorf("%w; or a container runtime that starts it: %v", missing, err)
		}
		started = append(started, st)
		if engine == launch.StoreObject {
			q.s3 = st.DSN
		} else {
			q.dsn = st.DSN
		}
	}
	if onNetwork {
		run, err := t.Runtime.ExposeStore(ctx, started...)
		if err != nil {
			stop()
			return stores{}, nil, err
		}
		q = stores{dsn: run.DSN, s3: run.S3, network: run.Name}
	}
	return q, stop, nil
}

// say prints a line of progress.
func (t Tools) say(format string, args ...any) {
	if t.Progress != nil {
		fmt.Fprintf(t.Progress, format+"\n", args...)
	}
}

// relayBinary is this executable, which internal/aiopsctl makes the relay of a store where
// a container runs it as one. A container runs a Linux executable alone.
func relayBinary() (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("the container runtime publishes no port of an internal network, and the relay needs an aiopsctl for linux, not %s", runtime.GOOS)
	}
	return os.Executable()
}
