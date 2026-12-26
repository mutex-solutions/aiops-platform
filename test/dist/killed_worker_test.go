// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// killedWorker holds the live layer and the environment of the process that
// TestKilledWorkerOnDSN starts and kills.
const killedWorker = "AIOPS_TEST_KILLED_WORKER"

// TestKilledWorkerProcess is that process.
func TestKilledWorkerProcess(t *testing.T) {
	var with struct {
		Live string
		Env  map[string]string
	}
	raw := os.Getenv(killedWorker)
	if raw == "" {
		t.Skip("TestKilledWorkerOnDSN starts this process")
	}
	if err := json.Unmarshal([]byte(raw), &with); err != nil {
		t.Fatal(err)
	}
	d, home := durableDist(t), t.TempDir()
	trusted.Write(t, home, d.Signed)
	code := serve.Run(context.Background(), "aiops-test", serve.Env{Args: []string{"--profile", "smoke", "--home", home, "--patch", with.Live},
		Getenv: func(n string) string { return with.Env[n] }, Stdout: os.Stdout, Stderr: os.Stderr, Signals: make(chan os.Signal)}, d)
	t.Fatalf("exited with %d before it was killed", code)
}

// TestKilledWorkerOnDSN kills a process with SIGKILL while a subscriber is at work on an
// event. With the defaults of every row another process delivers that event and the one behind
// it, in order, within three minutes: the attempt of a job may last for over an hour. The other
// one runs already, or it starts once the first is gone, as on a site of one process. That one
// counts the minute without a sign of life from its own start, so the time is taken from the
// moment when its client is there: the start alone took over a minute on four busy CPUs.
func TestKilledWorkerOnDSN(t *testing.T) {
	t.Parallel() // most of it is one wait, and its kernels are in processes that it starts
	t.Run("beside a process that runs", func(t *testing.T) { t.Parallel(); killWorker(t, true) })
	t.Run("before another process starts", func(t *testing.T) { t.Parallel(); killWorker(t, false) })
}

func killWorker(t *testing.T, beside bool) {
	s := newLedgerSite(t)
	s.write(`    - {id: kv, plugin: aiops/kv-postgres, roles: [api]}
    - {id: jobs, plugin: aiops/jobs-queue, roles: [api]}
    - {id: outbox, plugin: aiops/events-outbox, roles: [api]}
    - {id: subscriber, plugin: aiops-test/events-subscriber, roles: [api], config: {topic: news}}
`)
	with, err := json.Marshal(map[string]any{"Live": s.live, "Env": s.env})
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir() // a killed process removes nothing
	output, err := os.Create(filepath.Join(temp, "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { // after the last process has been killed
		_ = output.Close()
		if out, err := os.ReadFile(output.Name()); t.Failed() {
			t.Logf("the processes wrote (%v):\n%s", err, out)
		}
	}()
	start := func() (kill func()) {
		c := exec.Command(os.Args[0], "-test.run=^TestKilledWorkerProcess$")
		c.Env = append(os.Environ(), killedWorker+"="+string(with), "TMPDIR="+temp)
		c.Stdout, c.Stderr = output, output
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return func() { _ = c.Process.Kill(); _ = c.Wait() } // a second call does nothing
	}
	ask := func(query string) string {
		got, err := smokeboot.Column(t.Context(), s.db, query)
		if err != nil {
			return err.Error() // no schema yet
		}
		return strings.Join(got, " ")
	}
	emit := func(payload string) {
		t.Helper()
		if got := ask(fmt.Sprintf(`WITH t AS MATERIALIZED (SELECT set_config('aiops.tenant', 'default', false) AS tenant)
			SELECT 'emitted' FROM t, LATERAL events_outbox.emit('aiops-test/nobody', 'news', convert_to('%s' || left(tenant, 0), 'UTF8'))`, payload)); got != "emitted" {
			t.Fatalf("emit %s: %s", payload, got)
		}
	}
	taken := func() []string {
		got, _ := smokeboot.Column(t.Context(), s.db, "SELECT convert_from(payload, 'UTF8') FROM "+deliveries+" ORDER BY delivered_at")
		return got
	}

	// The boot of a process of its own takes most of poll's 30 s on a busy machine, and more.
	booted := func(what, query, want string) {
		t.Helper()
		for begun := time.Now(); ask(query) != want; time.Sleep(100 * time.Millisecond) {
			if time.Since(begun) > 2*time.Minute {
				t.Fatalf("timed out waiting for %s: %s", what, ask(query))
			}
		}
	}
	kill := start()
	defer kill()
	booted("a subscriber", "SELECT topic FROM events_outbox.subscriber", "news")
	emit("one")
	poll(t, "the first event", func() bool { return slices.Equal(taken(), []string{"one"}) })
	locks := func(granted string) bool {
		return ask("SELECT count(*)::text FROM pg_locks WHERE "+granted+" AND relation = '"+deliveries+"'::regclass") == "1"
	}
	lock, release := context.WithCancel(t.Context())
	defer release()
	released := make(chan error, 1)
	go func() {
		released <- smokeboot.Exec(lock, s.db, "LOCK TABLE "+deliveries+" IN SHARE MODE; SELECT pg_sleep(600)")
	}()
	poll(t, "the lock", func() bool { return locks("granted") })
	emit("two") // whose handler waits for it
	poll(t, "a handler at work", func() bool { return locks("NOT granted") })
	other := func() (kill func()) {
		kill = start()
		booted("the client of the other process", "SELECT count(*)::text FROM jobs_queue.client_beat", "2") // that of the first stays
		return kill
	}
	if beside {
		defer other()()
	}
	kill()
	began := time.Now()
	release()
	<-released
	emit("three")
	if !beside {
		defer other()()
		began = time.Now()
	}
	for len(taken()) < 3 && time.Since(began) < 3*time.Minute {
		time.Sleep(200 * time.Millisecond)
	}
	if got := taken(); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Fatalf("after %s the deliveries are %q, want one, two and three", time.Since(began).Round(time.Second), got)
	}
	t.Logf("the last event came %s after the kill, or after the start that followed it", time.Since(began).Round(time.Second))
}
