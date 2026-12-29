// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestWhatAiopsBringsNamesTheReleaseOfTheProject(t *testing.T) {
	const module = "github.com/mutex-solutions/aiops-platform"
	const heading = `<h2 id="release">What aiops brings`
	pages, err := parse(os.DirFS("../.."), "https://issuer.example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		info *debug.BuildInfo
		want string
	}{
		{nil, heading + `</h2>`},
		{&debug.BuildInfo{Main: debug.Module{Path: module, Version: "(devel)"}}, heading + `</h2>`},
		{&debug.BuildInfo{Main: debug.Module{Path: "example.org/distribution", Version: "v4.1.2"}}, heading + `</h2>`},
		{&debug.BuildInfo{Main: debug.Module{Path: module, Version: "v0.2.0"}}, heading + ` <span>0.2.0</span></h2>`},
		{&debug.BuildInfo{Deps: []*debug.Module{{Path: module, Version: "v0.2.1-rc.1"}}}, heading + ` <span>0.2.1-rc.1</span></h2>`},
	} {
		var b bytes.Buffer
		if err := pages["admin-plugins"].ExecuteTemplate(&b, "page", frame{Body: addedPluginsView{Version: releaseVersion(tc.info)}}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), tc.want) {
			t.Errorf("Plugins does not contain %q", tc.want)
		}
	}
}

func TestAMountedWaitTakesPrecedenceOverAnUnmountedRow(t *testing.T) {
	x := operations.Added{ID: "acme/example", Rows: []operations.AddedRow{{ID: "absent", Enabled: true}, {ID: "pending", Enabled: true}}}
	s := addedOf(pluginmanager.Site{Mounted: []plugininventory.Row{{ID: "pending", State: kernel.Pending, WaitsFor: []string{"signals"}}}})
	state, reason := s.summary(x)
	if state != (mark{"Waits for you", "warn"}) || reason != "Waits for signals" {
		t.Errorf("state = %+v, %q; want the mounted row's wait", state, reason)
	}
}

func TestTheReleaseKeyCoversAReleaseArtifact(t *testing.T) {
	const signer = "abcd1234"
	trust := operations.SiteTrust{Release: true, ReleaseKey: signer}
	for _, tc := range []struct {
		id, runtime string
		trusted     bool
	}{
		{"contrib/example", "", true},
		{"aiops/example", plugininventory.RuntimeRemote, true},
		{"aiops/example", "", false},
		{"acme/example", "", false},
	} {
		x := operations.Added{ID: tc.id, Signer: signer}
		if tc.runtime != "" {
			x.Runtimes = []string{tc.runtime}
		}
		var p addedPluginView
		p.manifest(x, trust)
		if p.Trusted != tc.trusted {
			t.Errorf("%s (%s) trusted = %t; want %t", tc.id, tc.runtime, p.Trusted, tc.trusted)
		}
	}
}
