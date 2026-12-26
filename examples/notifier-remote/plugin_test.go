// SPDX-License-Identifier: Apache-2.0

package notifierremote_test

import (
	"strings"
	"testing"

	notifierremote "github.com/mutex-solutions/aiops-platform/examples/notifier-remote"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestConformance runs the obligations of the notifiers suite on the plugin in process (T2), the
// value that its main serves in the runtime remote.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(notifierremote.Plugin, nil)), root
	})
}

func TestAConfigThatDoesNotHoldIsRefused(t *testing.T) {
	for want, cfg := range map[string]map[string]any{
		"hours, 0 to 23": {"quietFrom": int64(22), "quietTo": int64(24)},
		`"pager"`:        {"receives": []any{"pager"}},
	} {
		if _, err := notifierremote.Plugin.Decode(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the config %v: %v, want %s", cfg, err, want)
		}
	}
}
