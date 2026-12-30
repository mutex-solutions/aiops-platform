// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func (s served) Site(ctx context.Context, r operations.SiteRequest) (operations.Site, error) {
	return do(s, "Site", func() (operations.Site, error) {
		if err := cmp.Or(ctx.Err(), homeOf(r.Home), operations.ProfileName(r.Profile)); err != nil {
			return operations.Site{}, err
		}
		if r.Trust != "" {
			if err := absolute("trust file", r.Trust); err != nil {
				return operations.Site{}, err
			}
		}
		for _, p := range r.Patches {
			if err := absolute("patch file", p); err != nil {
				return operations.Site{}, err
			}
		}
		if answer := s.f.cfg.Site; answer != nil {
			return answer(ctx, r)
		}
		return operations.Site{Added: []operations.Added{}, Blocked: []operations.Blocked{}, Trust: operations.SiteTrust{
			File: r.Trust, Release: true, Additions: "two-people", Signers: []operations.SiteSigner{},
			Indexes: []operations.SiteIndex{}, AllowUnsigned: []string{}, Confirmers: []string{},
		}}, nil
	})
}

func (s served) Review(ctx context.Context, r operations.ReviewRequest) (operations.Review, error) {
	return do(s, "Review", func() (operations.Review, error) {
		if err := cmp.Or(ctx.Err(), homeOf(r.Home), operations.ProfileName(r.Profile)); err != nil {
			return operations.Review{}, err
		}
		answer, ok := s.f.cfg.Reviews[r.Spec]
		if !ok {
			return operations.Review{}, operations.ErrUnreachable
		}
		return answer, nil
	})
}
