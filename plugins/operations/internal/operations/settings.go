// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"os"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/settings"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

func (l Library) settingsHome(home, trust, profile string) (Home, string, error) {
	h, err := l.home(home, trust)
	if err == nil {
		profile, err = profileOf(h, profile)
	}
	return h, profile, err
}

func (l Library) Settings(ctx context.Context, r def.SettingsRequest) (def.RowSettings, error) {
	h, p, err := l.settingsHome(r.Home, r.Trust, r.Profile)
	if err != nil {
		return def.RowSettings{}, err
	}
	r.Profile = p
	return settings.Read(ctx, l.Box, os.DirFS(h.Dir), r)
}

func (l Library) Wants(ctx context.Context, r def.WantsRequest) ([]def.Want, error) {
	h, p, err := l.settingsHome(r.Home, r.Trust, r.Profile)
	if err != nil {
		return nil, err
	}
	r.Profile = p
	return settings.Wants(ctx, l.Box, os.DirFS(h.Dir), r)
}

func (l Library) Configure(ctx context.Context, r def.ConfigureRequest) (def.Change, error) {
	h, p, err := l.settingsHome(r.Home, r.Trust, r.Profile)
	if err != nil {
		return def.Change{}, err
	}
	r.Profile = p
	var ch def.Change
	var res error
	var plan settings.Plan
	done, err := h.Write(ctx, Write{Command: settings.Command, Stage: r.Stage,
		Plan: func() ([]Change, error) {
			var err error
			plan, err = settings.Configure(ctx, l.Box, r, func(path string, data []byte) (string, error) {
				return view(h, []Change{{Path: path, Data: data}})
			})
			if err = errors.Join(err, h.drop()); err != nil || plan.Patch == nil {
				return nil, err
			}
			if r.Reload == nil && submit.Running(h.Dir, p) {
				return nil, usage("configure needs the reload queue of %s", p)
			}
			if err := stranded(h, p, plan.Candidate); err != nil {
				return nil, err
			}
			cs := []Change{{Path: plan.Layer, Data: plan.Patch}}
			if plan.Keep != "" {
				cs = append(cs, Change{Path: plan.Keep, Data: plan.Held})
			}
			if units := remoteSwitches(h, plan.Candidate, plan.Activating, nil); len(units) != 0 {
				data, err := rowAttempts(h, units)
				if err != nil {
					return nil, err
				}
				cs = append(cs, Change{Path: tableFile, Data: data})
			}
			return cs, nil
		},
		Submit: func(ctx context.Context) error {
			var restore error
			var wait reload.ID
			res, restore, wait = settings.Submit(ctx, r, plan, &ch)
			if wait != 0 {
				return pending(wait)
			}
			return restore
		},
	})
	return changed(done, ch, err, res)
}

func (l Library) Forget(ctx context.Context, r def.ForgetRequest) error {
	h, p, err := l.settingsHome(r.Home, r.Trust, r.Profile)
	if err != nil {
		return err
	}
	path, err := settings.ActPath(p, r.Keep)
	if err != nil {
		return err
	}
	_, err = h.Write(ctx, Write{Command: "forget settings", Plan: func() ([]Change, error) {
		ok, err := settings.CanForget(h.path(path))
		if !ok || err != nil {
			return nil, err
		}
		return []Change{{Path: path, Remove: true}}, nil
	}})
	return err
}
