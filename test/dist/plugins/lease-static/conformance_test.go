// SPDX-License-Identifier: Apache-2.0

package leasestatic_test

import (
	"context"
	"errors"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/conformance"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	leasestatic "github.com/mutex-solutions/aiops-platform/test/dist/plugins/lease-static"
)

// The obligations half of the suite runs on the mechanism with its far end.
func TestConformance(t *testing.T) {
	target := func(s string) entity.Ref {
		r, err := entity.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		issuer, p := leasestatic.New()
		c := changes.Claims{ChangeID: "c-1", Action: "scale", Target: target("workload:prod/shop/Deployment/web"), Expires: time.Now().Add(time.Minute)}
		other := c
		other.Target = target("workload:prod/shop/Deployment/db")
		return conformance.Contribution(root.Plugin(p, map[string]any{"kinds": []any{"workload", "host:ext"}}), conformance.Far{Claims: c, Other: other,
			Use: func(ctx context.Context, l credentials.Lease, c changes.Claims) error {
				if h, _ := tenants.FromContext(ctx); !issuer.Holds(h.Tenant(), c, l.Value()) {
					return errors.New("the far end does not take it")
				}
				return nil
			}}), root
	})
}

func TestConfigIsChecked(t *testing.T) {
	for kind, good := range map[string]bool{"workload": true, "host:ext": true, "host": false, "colour": false} {
		if _, err := leasestatic.Plugin.Decode(map[string]any{"kinds": []any{kind}}); (err == nil) != good {
			t.Errorf("the kind %q: %v", kind, err)
		}
	}
}
