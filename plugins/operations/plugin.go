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
	"errors"
	"time"

	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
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
		return def.Key.Provide(c, served{lib: lib, act: c})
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

// served is what an activation provides: the library, each call refused with
// kernel.ErrInactive once the activation is released (07-c4-plugin-sdk.md:520).
type served struct {
	lib ops.Library
	act *kernel.Context
}

func call[R, Q any](s served, ctx context.Context, r Q, m func(ops.Library, context.Context, Q) (R, error)) (R, error) {
	leave, ok := s.act.Enter()
	if !ok {
		var zero R
		return zero, kernel.ErrInactive
	}
	defer leave()
	return m(s.lib, ctx, r)
}

func (s served) Home(ctx context.Context, r def.HomeRequest) (def.Home, error) {
	return call(s, ctx, r, ops.Library.Home)
}

func (s served) Render(ctx context.Context, r def.RenderRequest) (launch.Rendered, error) {
	return call(s, ctx, r, ops.Library.Render)
}

func (s served) VerifyProfile(ctx context.Context, r def.RenderRequest) (launch.Rendered, error) {
	return call(s, ctx, r, ops.Library.VerifyProfile)
}

func (s served) InitProfile(ctx context.Context, r def.ProfileRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.InitProfile)
}

func (s served) SanitizeProfile(ctx context.Context, r def.ProfileRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.SanitizeProfile)
}

func (s served) AddTrust(ctx context.Context, r def.TrustRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.AddTrust)
}

func (s served) GenerateKey(ctx context.Context, r def.KeyRequest) (def.Written, error) {
	return call(s, ctx, r, ops.Library.GenerateKey)
}

func (s served) SignDist(ctx context.Context, r def.SignDistRequest) (def.Written, error) {
	return call(s, ctx, r, ops.Library.SignDist)
}

func (s served) UseDist(ctx context.Context, r def.UseRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.UseDist)
}

func (s served) Pack(ctx context.Context, r def.PackRequest) (def.Written, error) {
	return call(s, ctx, r, ops.Library.Pack)
}

func (s served) Sign(ctx context.Context, r def.SignRequest) (def.Written, error) {
	return call(s, ctx, r, ops.Library.Sign)
}

func (s served) Push(ctx context.Context, r def.PushRequest) (def.Pushed, error) {
	return call(s, ctx, r, ops.Library.Push)
}

func (s served) Inspect(ctx context.Context, r def.SpecRequest) (def.Inspected, error) {
	return call(s, ctx, r, ops.Library.Inspect)
}

func (s served) Verify(ctx context.Context, r def.SpecRequest) (def.Verified, error) {
	return call(s, ctx, r, ops.Library.Verify)
}

func (s served) New(ctx context.Context, r def.NewRequest) (def.Written, error) {
	return call(s, ctx, r, ops.Library.New)
}

func (s served) Check(ctx context.Context, r def.CheckRequest) (def.CheckReport, error) {
	return call(s, ctx, r, ops.Library.Check)
}

func (s served) Build(ctx context.Context, r def.BuildRequest) (launch.Built, error) {
	return call(s, ctx, r, ops.Library.Build)
}

func (s served) Smoke(ctx context.Context, r def.BuildRequest) (launch.Built, error) {
	return call(s, ctx, r, ops.Library.Smoke)
}

func (s served) Gate(ctx context.Context, r def.GateRequest) (launch.Verdict, error) {
	return call(s, ctx, r, ops.Library.Gate)
}

func (s served) Install(ctx context.Context, r def.InstallRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.Install)
}

func (s served) Enable(ctx context.Context, r def.RowRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.Enable)
}

func (s served) Disable(ctx context.Context, r def.RowRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.Disable)
}

func (s served) Remove(ctx context.Context, r def.RemoveRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.Remove)
}

func (s served) Purge(ctx context.Context, r def.PurgeRequest) (def.Purged, error) {
	return call(s, ctx, r, ops.Library.Purge)
}

func (s served) Start(ctx context.Context, r def.StartRequest) (def.Started, error) {
	return call(s, ctx, r, ops.Library.Start)
}

func (s served) RenewKernel(ctx context.Context, r def.RenewKernelRequest) (def.Renewed, error) {
	return call(s, ctx, r, ops.Library.RenewKernel)
}
