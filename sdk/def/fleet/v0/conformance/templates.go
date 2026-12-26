// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Templates registers the templates of the suite, probe and fleettemplates.SelfMonitoring, with
// the provider of fleetTemplates on root, a row for each, and returns what Site.Templates is for
// a provider that composes with it. probe writes its field text, and fails for the text "fail".
func Templates(t *testing.T, root *kernel.Root) func(names ...string) {
	rows := map[string]*kernel.Fiber{}
	set := func(names ...string) {
		for name, f := range rows {
			deftest.Dispose(t, root, f)
			delete(rows, name)
		}
		for _, name := range names {
			spec := fleettemplates.Spec{Name: name, Floor: fleettemplates.TierC, Digest: "1", Receivers: []fleettemplates.Signal{fleettemplates.Metrics}}
			if name != fleettemplates.SelfMonitoring {
				spec.Feature = name
				spec.Fields = json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string","default":""}}}`)
			}
			rows[name] = root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/template-" + name, Inject: []kernel.Dep{kernel.Need(fleettemplates.Key)},
				Apply: func(c *kernel.Context, _ any) error { return fleettemplates.Key.Of(c).Register(c, spec, body{}) }}), nil)
			deftest.Active(t, rows[name])
		}
	}
	set("probe", fleettemplates.SelfMonitoring)
	return set
}

type body struct{}

func (body) Body(_ context.Context, v fleettemplates.Values) (string, error) {
	switch v.Fields["text"] {
	case "":
		return "// the pipeline of the suite", nil
	case `"fail"`:
		return "", errors.New("the template fails")
	}
	return "text = " + v.Fields["text"], nil
}
