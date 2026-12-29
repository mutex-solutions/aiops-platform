// SPDX-License-Identifier: Apache-2.0

package gatewayrenderer

import (
	"runtime/debug"
	"testing"
)

// The page at / names a release, and no build of a commit.
func TestTheVersionOfARelease(t *testing.T) {
	const project = "github.com/mutex-solutions/aiops-platform"
	of := func(path, version string) *debug.Module { return &debug.Module{Path: path, Version: version} }
	for want, info := range map[string]*debug.BuildInfo{
		"0.2.0": {Main: *of("aiops.local/server", "(devel)"), Deps: []*debug.Module{of("example.com/other", "v9.9.9"), of(project, "v0.2.0")}},
		"0.2.1": {Main: *of(project, "v0.2.1")},
		"":      {Main: *of(project, "(devel)"), Deps: []*debug.Module{of(project, "v0.2.1-0.20261229120000-0123456789ab"), of(project+"/sdk", "v0.2.0")}},
	} {
		if got := release(info, true); got != want {
			t.Errorf("release of %v = %q, want %q", info, got, want)
		}
	}
	if got := release(nil, false); got != "" {
		t.Errorf("release of a binary that does not say = %q", got)
	}
}
