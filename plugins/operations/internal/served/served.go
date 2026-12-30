// SPDX-License-Identifier: Apache-2.0

// Package served is what an activation of the operations row provides: the library, each call
// refused with kernel.ErrInactive once the activation is released (07-c4-plugin-sdk.md:520).
package served

import (
	"context"

	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type served struct {
	lib ops.Library
	act *kernel.Context
}

// New returns lib as the activation act provides it.
func New(lib ops.Library, act *kernel.Context) def.Operations { return served{lib, act} }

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

func (s served) Site(ctx context.Context, r def.SiteRequest) (def.Site, error) {
	return call(s, ctx, r, ops.Library.Site)
}

func (s served) Review(ctx context.Context, r def.ReviewRequest) (def.Review, error) {
	return call(s, ctx, r, ops.Library.Review)
}

func (s served) Settings(ctx context.Context, r def.SettingsRequest) (def.RowSettings, error) {
	return call(s, ctx, r, ops.Library.Settings)
}

func (s served) Wants(ctx context.Context, r def.WantsRequest) ([]def.Want, error) {
	return call(s, ctx, r, ops.Library.Wants)
}

func (s served) Configure(ctx context.Context, r def.ConfigureRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.Configure)
}

func (s served) Forget(ctx context.Context, r def.ForgetRequest) error {
	_, err := call(s, ctx, r, func(lib ops.Library, ctx context.Context, r def.ForgetRequest) (struct{}, error) {
		return struct{}{}, lib.Forget(ctx, r)
	})
	return err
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

func (s served) ShowKey(ctx context.Context, r def.KeyShowRequest) (def.KeyShown, error) {
	return call(s, ctx, r, ops.Library.ShowKey)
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

func (s served) Agent(ctx context.Context, r def.AgentRequest) ([]def.AgentConfig, error) {
	return call(s, ctx, r, ops.Library.Agent)
}

func (s served) AddIndex(ctx context.Context, r def.IndexRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.AddIndex)
}

func (s served) ComposeIndex(ctx context.Context, r def.ComposeIndexRequest) (def.ComposedIndex, error) {
	return call(s, ctx, r, ops.Library.ComposeIndex)
}

func (s served) SignIndex(ctx context.Context, r def.SignIndexRequest) (def.Written, error) {
	return call(s, ctx, r, ops.Library.SignIndex)
}

func (s served) VerifyIndex(ctx context.Context, r def.VerifyIndexRequest) (def.IndexInfo, error) {
	return call(s, ctx, r, ops.Library.VerifyIndex)
}

func (s served) Search(ctx context.Context, r def.SearchRequest) ([]def.Found, error) {
	return call(s, ctx, r, ops.Library.Search)
}

func (s served) Resolve(ctx context.Context, r def.SpecRequest) (def.Found, error) {
	return call(s, ctx, r, ops.Library.Resolve)
}

func (s served) Settle(ctx context.Context, r def.SettleRequest) (def.Change, error) {
	return call(s, ctx, r, ops.Library.Settle)
}
