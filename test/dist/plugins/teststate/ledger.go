// SPDX-License-Identifier: Apache-2.0

package teststate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// LedgerFile is the file, beside the state file, in which the test binary writes each event
// of the kernel with the time at which it was received, one line each, when the environment
// sets LedgerVar to 1. The kernel records no time, and only its ledger tells the drain of a
// fiber from its disposal, so the restart suite reads both from here (ADR-064 decision 40).
const (
	LedgerFile = "ledger.jsonl"
	LedgerVar  = "AIOPS_TEST_LEDGER"
)

// recordLedger writes the events of root into a new LedgerFile of runDir, when the
// environment asks for it, until the kernel closes or stop is called. Events that the kernel
// dropped since the writes were too slow leave a line of the kind overflow.
func recordLedger(root *kernel.Root, runDir string) (stop func(), err error) {
	if os.Getenv(LedgerVar) != "1" {
		return func() {}, nil
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(runDir, LedgerFile), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	enc := json.NewEncoder(f) // each line is one write, so a reader sees what was received
	write := func(e kernel.LedgerEvent) error { return enc.Encode(restartgate.Received(e, time.Now())) }
	off, err := root.Observe("test ledger", func(_ context.Context, e kernel.LedgerEvent) error { return write(e) },
		kernel.OnOverflow(func(context.Context, *kernel.ObserverOverflow) error {
			return write(kernel.LedgerEvent{Kind: "overflow"})
		}))
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return func() {
		_ = off(context.Background())
		_ = f.Close() // a write after it fails, and leaves nothing in a home that is gone
	}, nil
}
