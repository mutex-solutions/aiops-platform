// SPDX-License-Identifier: Apache-2.0

package pagesprobe_test

import (
	"context"
	"testing"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	pagesprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/pages-probe"
)

type phone struct{}

func (phone) Capabilities() notifiers.Capabilities { return notifiers.Capabilities{Direct: true} }

func (phone) Send(_ context.Context, n notifiers.Notification) (string, error) {
	return n.DedupeKey, nil
}

// The obligations half of the suite runs on the probe.
func TestConformance(t *testing.T) { conformance.Run(t, MountOncallProviders) }

// MountOncallProviders is the mount that step 5 of plugin check looks up by its name.
func MountOncallProviders(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	_, sends := notifiersfake.New()
	kerneltest.Mount(root, sends, kernel.Define(kernel.Plugin{ID: "test/phone", Inject: []kernel.Dep{kernel.Need(notifiers.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return notifiers.Key.Of(c).Register(c, "phone", notifiers.Options{Receives: []notifiers.Class{notifiers.Page}}, phone{})
	}}))
	return conformance.Contribution(root.Plugin(pagesprobe.Plugin, map[string]any{"target": "phone", "address": "call me"}), conformance.Known{Policy: pagesprobe.Policy, Steps: []string{"probe#oncall"}}), root
}
