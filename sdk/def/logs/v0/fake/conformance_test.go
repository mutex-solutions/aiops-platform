// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		root := kerneltest.New(t)
		return &conformance.Env{Root: root, Kept: fake.Kept,
			Log: func(ctx context.Context, level slog.Level, msg string, attrs ...logs.Attr) {
				h, _ := tenants.FromContext(ctx)
				f.Add(logs.Record{Time: time.Now(), Level: level, Message: msg, Attrs: attrs, Tenant: h.Tenant()})
			},
			Provide: func(t *testing.T) *kernel.Fiber {
				t.Helper()
				fiber := root.Plugin(p, nil)
				deftest.Active(t, fiber)
				return fiber
			}}
	})
}
