// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{
		Keys:    []kernel.AnyKey{operations.Key},
		Provide: func(c *kernel.Context) error { return operations.Key.Provide(c, nil) },
	})
}

// The routes of the manager answer nobody but a person of an issuer, or the operator of the site where
// there is one. So the last row that vouches for either stays: no request could enable it again.
func TestTheLastRowThatVouchesForAnOperatorStays(t *testing.T) {
	row := func(id, plugin string, on bool) launch.Row {
		return launch.Row{ID: id, Plugin: plugin, Enabled: on, Origin: "acme/" + strings.TrimRight(id, "0123456789")}
	}
	const oidc, site = "aiops/identity-oidc", "aiops/identity-site-operator"
	for name, c := range map[string]struct {
		rows    []launch.Row
		remove  bool // the artifact of the first row, and not that row alone
		refused bool
	}{
		"the only issuer":                           {[]launch.Row{row("a", oidc, true)}, false, true},
		"the other issuer is disabled":              {[]launch.Row{row("a", oidc, true), row("b", oidc, false)}, false, true},
		"one of two issuers":                        {[]launch.Row{row("a", oidc, true), row("b", oidc, true)}, false, false},
		"an issuer that is disabled":                {[]launch.Row{row("a", oidc, false)}, false, false},
		"an issuer beside the operator of the site": {[]launch.Row{row("a", oidc, true), row("b", site, true)}, false, false},
		"the operator of the site alone":            {[]launch.Row{row("a", site, true)}, false, true},
		"the operator beside an issuer":             {[]launch.Row{row("a", site, true), row("b", oidc, true)}, false, false},
		"the bundle of every issuer":                {[]launch.Row{row("a1", oidc, true), row("a2", oidc, true)}, true, true},
		"the bundle of one issuer":                  {[]launch.Row{row("a1", oidc, true), row("b", oidc, true)}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			rd := launch.Rendered{Composition: launch.Composition{Rows: c.rows}}
			err := operations.CannotDisable(rd, "dev", c.rows[0].ID)
			if c.remove {
				err = operations.CannotRemove(rd, "dev", c.rows[0].Origin)
			}
			if errors.Is(err, operations.ErrRefused) != c.refused || !c.refused && err != nil {
				t.Errorf("the answer is %v, want a refusal: %v", err, c.refused)
			}
		})
	}
}
