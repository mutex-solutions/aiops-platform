// SPDX-License-Identifier: Apache-2.0

// Package operations is the operations row, aiops/operations: it provides the
// operations key with the operations library of internal/operations (ADR-061
// decisions 14 to 19; ADR-060 decision 41). The library writes a home under its one
// write lock, signs and verifies with the signing library of ADR-020, writes the
// records under verified/ that boot reads, and reads the environment only through the
// caller of each request. It reaches the launcher's toolbox through profileContext, the
// one consumer of it among the command paths, as reload reaches compose, admit and plan
// (ADR-061 decisions 20 and 33), and no other row.
package operations

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"time"

	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/served"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Config is the config of the row.
type Config struct {
	// LockWait is how long a second writer waits for the write lock of a home before
	// it fails naming the holder: two minutes, the wait of the reference design
	// (ADR-061 decision 19).
	LockWait time.Duration `default:"2m"`
}

// Plugin is the operations row. Each binary has one value of it: the module table
// holds it and the release manifest lists its consumers.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       "aiops/operations",
	Inject:   []kernel.Dep{kernel.Need(launch.ProfileContextKey)},
	Provides: []kernel.AnyKey{def.Key},
	Validate: func(c *Config) error {
		if c.LockWait < 0 {
			return errors.New("lockWait is a duration of zero or more")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		lib := ops.Library{LockWait: cfg.LockWait, Box: launch.ProfileContextKey.Of(c).Toolbox()}
		return def.Key.Provide(c, served.New(lib, c))
	},
})

// Pair makes the key pairs of the remote plugin id in the home dir, under its write
// lock, and writes nothing outside that home: on first need the kernel's pair, then a
// new pair of the instance with a copy of the kernel's certificate, and its pin (ADR-041
// decisions 20, 23 and 27). It is the one function that makes a pair; a test harness
// gives it a throwaway home and deletes the home when it ends.
func Pair(ctx context.Context, home, id string) error { return ops.Pair(ctx, home, id) }

// RemoteRow writes into the home what install keeps, records and locks of the remote
// artifact of the OCI image layout for the profile, through the code of install, with
// key, a public key file, in trust.yaml for its id and the runtime remote, and nothing of
// its unit: a remote row that no install made, for a test harness (ADR-020 decisions 32
// and 38). Where release is true, key is the release key of the binary under test, which
// alone signs an id under aiops/ or contrib/, and trust.yaml gains nothing.
func RemoteRow(ctx context.Context, home, profile, layout, key string, release bool) error {
	return ops.Library{LockWait: 2 * time.Minute}.RemoteRow(ctx, home, profile, layout, key, release)
}

// KeepReplayDraft verifies and keeps a draft pack for the connector scenario.
func KeepReplayDraft(ctx context.Context, home, profile, dir, id, version string, statement func(string) []byte, key *ecdsa.PrivateKey) error {
	return ops.KeepReplayDraft(ctx, home, profile, dir, id, version, statement, key)
}

// KeepReplay writes a published pack when the scenario was given one.
func KeepReplay(ctx context.Context, home, profile string) (bool, error) {
	return ops.KeepReplay(ctx, home, profile)
}

// SignLayout writes a signature referrer offline and checks it with the expected public key.
func SignLayout(ctx context.Context, dir, tag, name, key, pub, password string) error {
	return ops.SignLayout(ctx, dir, tag, name, key, pub, password)
}
