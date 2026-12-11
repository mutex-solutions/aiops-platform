// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An entrypoint that leaves a descendant holding its output, as a wrapper script that
// runs the server without exec does, is stopped with its descendants: the stop returns
// within its bound, and no process that the entrypoint started is left (ADR-044 decision
// 33).
func TestStopEndsTheDescendantsOfTheEntrypoint(t *testing.T) {
	run := shortDir(t)
	pidFile, script := filepath.Join(run, "child.pid"), filepath.Join(run, "wrapper.sh")
	text := "#!/bin/sh\nsleep 25 &\necho $! > " + pidFile + "\n: > \"$AIOPS_REMOTE_LISTEN\"\nwait\n"
	if err := errors.Join(os.Mkdir(filepath.Join(run, "socket"), 0o700), os.WriteFile(script, []byte(text), 0o700)); err != nil {
		t.Fatal(err)
	}
	stop, err := start(t.Context(), run, run, []string{script})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(pidFile)
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("stop did not return within 15 s while a descendant of the entrypoint holds its output")
	}
	// The descendant is gone once it is no process, or one that is dead or a zombie that
	// waits for its reaper; a process that is exiting may read as an empty stat file.
	alive := func() bool {
		st, err := os.ReadFile("/proc/" + strconv.Itoa(child) + "/stat")
		_, rest, ok := strings.Cut(string(st), ") ")
		return err == nil && ok && rest != "" && !strings.ContainsAny(rest[:1], "ZXx")
	}
	for end := time.Now().Add(5 * time.Second); child > 0 && alive() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if child <= 0 || alive() {
		t.Errorf("the descendant %d of the entrypoint runs after the stop", child)
	}
}
