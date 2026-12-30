// SPDX-License-Identifier: Apache-2.0

package review

import (
	"context"
	"errors"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

type rowManifests struct {
	launch.Toolbox
	release string
	kept    launch.ManifestSummary
}

func (m rowManifests) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{Manifest: []byte(m.release)}, nil
}

func (m rowManifests) ReadManifest(context.Context, launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	return m.kept, nil, nil
}

func TestEnablingAPersonsRowReadsItsManifest(t *testing.T) {
	const plugin = "acme/echo"
	r := launch.Row{ID: "echo:worker", Plugin: plugin}
	for _, c := range []struct {
		name, manifest string
		kept           bool
		summary        launch.ManifestSummary
		want           error
	}{
		{name: "release with no registrations", manifest: "      registers: []\n"},
		{name: "release chat surface", manifest: "      registers: [{key: chatSurfaces, major: 0}]\n", want: def.ErrTwoPeople},
		{name: "unreadable release manifest", manifest: "      registers: [\n", want: def.ErrTwoPeople},
		{name: "kept identity", kept: true, summary: launch.ManifestSummary{ID: plugin, Registers: []string{"identities"}}, want: def.ErrTwoPeople},
		{name: "unreadable kept manifest does not use the release", manifest: "      registers: []\n", kept: true, want: def.ErrTwoPeople},
	} {
		t.Run(c.name, func(t *testing.T) {
			const release = "plugins:\n  acme/echo:\n    manifest: |\n      id: acme/echo\n"
			m := rowManifests{release: release + c.manifest, kept: c.summary}
			if err := canEnable(t.Context(), m, t.TempDir(), r, c.kept); !errors.Is(err, c.want) {
				t.Errorf("canEnable = %v; want %v", err, c.want)
			}
		})
	}
}
