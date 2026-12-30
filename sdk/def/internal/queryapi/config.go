// SPDX-License-Identifier: Apache-2.0

package queryapi

import (
	"context"
	"crypto/x509"
	"errors"
	"strings"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the config of a row that reads a store over HTTP (ADR-028 decisions 1 to 5 and 10).
type Config struct {
	// Endpoint is the URL that stands before the path of the API: that of the store itself, or of
	// the read route of the gateway with its prefix.
	Endpoint string `json:"endpoint" title:"Store endpoint" description:"Base HTTP or HTTPS URL of the store or gateway read route, including any path prefix; this is required."`
	Auth     Auth   `json:"auth" title:"Store authentication" description:"Choose how each tenant authenticates to the store; leave blank for unauthenticated access at a single-tenant site."`
	// CA is the PEM text of the authorities to trust in place of those of the system, normally a
	// ${file:...} reference.
	CA string `json:"ca" title:"Trusted certificates" description:"PEM certificate authorities for an HTTPS endpoint; leave blank to use the system trust store."`
	// Timeout bounds one call, the body included.
	Timeout time.Duration `json:"timeout" default:"30s" title:"Request timeout" description:"Maximum time to receive a complete response, with a unit such as 30s; defaults to 30s."`
	// MaxBytes is the size of the largest answer.
	MaxBytes int64 `json:"maxBytes" default:"8388608" title:"Response size limit" description:"Largest response to accept in bytes; defaults to 8388608 (8 MiB)."`
}

// Auth is the credential for the store.
type Auth struct {
	// Secret is the name of the secret that holds it: the secret of the tenant of the call in the
	// scope of this row, read for each call. It is a name and no ${secret:...} reference, which
	// would be resolved once, for one tenant. With none a call carries no credential, and the row
	// serves the tenant of a site with one and no other.
	Secret string `json:"secret" title:"Credential secret name" description:"Name of the secret to read for each tenant, not its value or a reference expression; leave blank for unauthenticated access."`
	// Scheme says how it is sent: bearer, or basic, whose secret is user:password.
	Scheme string `json:"scheme" default:"bearer" title:"Authentication scheme" description:"Use bearer for a token or basic for a secret holding username:password; defaults to bearer."`
}

// maxCap is the highest byte cap. An answer is held in memory whole, and more than once.
const maxCap = 256 << 20

// Check returns the base of the API below prefix, or why c is refused, by the field and never by
// its value.
func (c *Config) Check(prefix string) (base string, err error) {
	base, err = BaseURL(c.Endpoint, prefix)
	switch {
	case err != nil:
		return "", err
	case c.Auth.Secret != "" && secrets.CheckName(c.Auth.Secret) != nil:
		return "", errors.New("auth.secret must be the name of a secret")
	case c.Auth.Scheme != "bearer" && (c.Auth.Scheme != "basic" || c.Auth.Secret == ""):
		return "", errors.New("auth.scheme must be bearer, or basic beside an auth.secret")
	case c.CA != "" && (!strings.HasPrefix(base, "https:") || !x509.NewCertPool().AppendCertsFromPEM([]byte(c.CA))):
		return "", errors.New("ca must be PEM certificates, for an https endpoint")
	case c.Timeout <= 0:
		return "", errors.New("timeout must be more than 0")
	case c.MaxBytes < 1 || c.MaxBytes > maxCap:
		return "", errors.New("maxBytes must be from 1 to 268435456")
	}
	return base, nil
}

// Open returns the store of c for the row of act. It dials nothing before the first call.
func (c *Config) Open(act *kernel.Context, d dialer.Dialer, held secrets.Secrets, prefix string) (*Server, error) {
	base, err := c.Check(prefix)
	if err != nil {
		return nil, err
	}
	s := &Server{Act: act, Client: dialer.Client(d, c.Timeout), Base: base, MaxBytes: c.MaxBytes, Basic: c.Auth.Scheme == "basic"}
	act.Defer("connections to the store", func(context.Context) error { s.Client.CloseIdleConnections(); return nil })
	if c.CA != "" {
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(c.CA))
		dialer.Trust(s.Client, roots)
	}
	if name := c.Auth.Secret; name != "" {
		s.Token = func(ctx context.Context) ([]byte, error) { return held.Get(ctx, name) }
	}
	return s, nil
}
