// SPDX-License-Identifier: Apache-2.0

// Package identitysiteoperator is the row identity-site-operator of aiops-selfhost, the verifier of
// the site operator, a contribution to identities (03-c3-kernel.md section 3; ADR-067 decision 9).
// aiopsctl, run by the user who owns the home, signs a token for each request with the key pair in
// operator/ of the home, and the row verifies it with the public key, which it reads at each request:
// a pair that was removed is refused at the next one. The token is good for the listener alone whose
// certificate it names, so on one that speaks no TLS there is none.
//
// The caller is aiops-site:<key id>#site-operator of the tenant default, the one of a self-host. It is
// not verified, so no vote of it counts for an approval, and authz gives it the plugin operations and
// nothing else (identities.IsSiteOperator). A site with an identity issuer has the row beside it.
package identitysiteoperator

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/identity-site-operator"

// tenant is the one of aiops-selfhost (00-decisions.md section 4.4).
const tenant = "default"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(identities.Key), kernel.Need(launch.CmdlineKey)},
	Registers: []kernel.AnyKey{identities.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		home, _ := launch.CmdlineKey.Of(c).Flag("home")
		return identities.Key.Of(c).Register(c, "site-operator", verifier{c, home})
	},
})

type verifier struct {
	c    *kernel.Context
	home string
}

// Mine reports whether a token of the site operator is in any of the Authorization headers of r.
func (verifier) Mine(_ context.Context, r *http.Request) bool { return len(carried(r)) > 0 }

func carried(r *http.Request) (out []string) {
	for _, h := range r.Header.Values("Authorization") {
		scheme, token, _ := strings.Cut(h, " ")
		if token = strings.TrimSpace(token); strings.EqualFold(scheme, "Bearer") && wire.IsSiteToken(token) {
			out = append(out, token)
		}
	}
	return out
}

func (v verifier) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	leave, ok := v.c.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	tokens := carried(r)
	switch {
	case len(tokens) == 0:
		return identities.Claim{}, identities.ErrNotMine
	case len(tokens) > 1:
		return identities.Claim{}, errors.New("the request carries more than one token of the site operator")
	}
	der := httpdef.Certificate(ctx)
	if der == nil {
		return identities.Claim{}, errors.New("a token of the site operator is good for a listener with a certificate alone")
	}
	pub, err := os.ReadFile(filepath.Join(v.home, wire.OperatorDir, wire.SitePubFile))
	switch {
	case v.home == "" || errors.Is(err, fs.ErrNotExist):
		return identities.Claim{}, errors.New("the home has no key of the site operator")
	case err != nil:
		return identities.Claim{}, fmt.Errorf("%w: %w", identities.ErrUnavailable, err)
	}
	issuer, err := wire.VerifySiteToken(tokens[0], pub, wire.SiteAudience(der), time.Now())
	if err != nil {
		return identities.Claim{}, err
	}
	return identities.Claim{Tenant: tenant, Issuer: issuer, Subject: wire.SiteSubject}, nil
}
