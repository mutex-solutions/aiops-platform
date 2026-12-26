// SPDX-License-Identifier: Apache-2.0

// Command seeded is the process of the fixture acme/seeded: its Apply reads the secret
// api-token, keeps its value in kv and reads it back, reads the record of its tenant, and
// fails where a callback does not answer as the fakes of plugin check do. It serves through
// sdk/remotehost in the form that AIOPS_REMOTE_LISTEN gives until a termination signal.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	remotesecrets "github.com/mutex-solutions/aiops-platform/sdk/remote/def/secrets/v0"
	remotetenants "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost/telemetry"
)

//go:embed plugin.yaml
var manifest []byte

var plugin = kernel.Define(kernel.Plugin{ID: "acme/seeded", Inject: []kernel.Dep{kernel.Need(kv.Key), kernel.Want(metrics.Key), kernel.Need(secrets.Key), kernel.Need(tenants.Key)},
	Apply: func(c *kernel.Context, _ any) error {
		ctx, cancel := context.WithTimeout(c.Std(), 5*time.Second)
		defer cancel()
		// A callback that the definition refuses is none that the run served.
		if err := kv.Key.Of(c).Set(ctx, "", nil, 0); err == nil {
			return errors.New("kv took an empty key")
		}
		if v, err := secrets.Key.Of(c).Get(ctx, "absent"); !errors.Is(err, secrets.ErrNotFound) {
			return fmt.Errorf("the secret absent is %d bytes, %v; want the not-found error", len(v), err)
		}
		token, err := secrets.Key.Of(c).Get(ctx, "api-token")
		if err != nil {
			return fmt.Errorf("the secret api-token: %w", err)
		}
		if err := kv.Key.Of(c).Set(ctx, "seen", token, 0); err != nil {
			return err
		}
		if v, ok, err := kv.Key.Of(c).Get(ctx, "seen"); err != nil || !ok || string(v) != string(token) {
			return fmt.Errorf("kv answered %d bytes, %t, %v", len(v), ok, err)
		}
		if r, err := tenants.Key.Of(c).Record(ctx); err != nil || r.ID == "" || r.Status != tenants.StatusActive || r.Plan == "" || r.Cohort == "" {
			return fmt.Errorf("the record of the tenant is %+v, %v", r, err)
		}
		return nil
	}})

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, plugin, "0.1.0", manifest, remotekv.Adapter, remotesecrets.Adapter, remotetenants.Adapter, telemetry.Metrics)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "seeded:", err)
		os.Exit(1)
	}
}
