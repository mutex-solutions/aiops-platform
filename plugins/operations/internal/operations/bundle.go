// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/profile"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/review"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The bundles that the release ships and a profile does not list, such as the optional ones (ADR-047 decision
// 98). There is nothing to fetch, to verify or to keep: the binary has the bundle and its modules, so plugin
// install and plugin remove change the list of the profile and its layer alone.

// bundled returns the files that this binary ships where name is a bundle among them, and nil for any other.
func (l Library) bundled(ctx context.Context, name string) (map[string][]byte, error) {
	if !def.BundleName(name) {
		return nil, nil
	}
	files, err := l.Box.Shipped(ctx)
	if files["bundles/"+name+"/bundle.yaml"] == nil {
		return nil, err
	}
	return files, err
}

// addBundle appends the bundle to the list of the profile, with each of its rows off in the profile layer.
func (l Library) addBundle(ctx context.Context, h Home, r def.InstallRequest) (def.Change, error) {
	waits := [2]time.Duration{r.ConnectWait, r.Wait}
	if ch, asked, err := l.managed(ctx, r.Caller, op{home: r.Home, profile: r.Profile, command: reload.CommandInstall, route: "install", body: wire.Request{Spec: r.Spec, AcceptLoss: r.AcceptLoss}, waits: waits}); asked {
		return ch, err
	}
	ch, res, at := def.Change{Artifact: def.Locked{ID: r.Spec}}, error(nil), "profiles/"+r.Profile+"/"
	stage := stageOf(r.Caller)
	done, err := h.Write(ctx, Write{Command: "plugin install " + r.Spec, Stage: stage,
		Plan: func() ([]Change, error) {
			was, note, err := l.profile(ctx, h, r.Profile)
			var b []byte
			if err == nil {
				b, err = profile.With(was, r.Profile, r.Spec)
			}
			if err != nil {
				return nil, err
			}
			rows, err := l.brings(ctx, h, r.Profile, was, b)
			if err != nil {
				return nil, err
			}
			patch, err := profile.Switch(h.path(at+"aiops.patch.yml"), false, nil, rows...)
			if err != nil {
				return nil, err
			}
			changes := []Change{{Path: at + "profile.yaml", Data: b}, {Path: at + "aiops.patch.yml", Data: patch}}
			dir, err := view(h, changes)
			if err == nil {
				_, err = l.composes(ctx, Home{Dir: dir, trustFile: h.trustFile}, r.Profile, r.Patches)
			}
			ch.Notes = append(ch.Notes, fmt.Sprintf("the rows of %s are off: %s", r.Spec, strings.Join(rows, ", ")))
			if note != "" {
				ch.Notes = append(ch.Notes, note)
			}
			if err = errors.Join(err, h.drop()); err == nil && stage != nil {
				stage(def.StageFits)
			}
			return changes, err
		},
		Submit: submitted(h, r.Caller, r.Profile, reload.CommandInstall, "", waits, &ch, &res, nil)})
	return changed(done, ch, err, res)
}

// dropBundle takes the bundle off the list of the profile, and what the profile layer says of its rows being on
// or off. One that the profile is shipped with stays: a site without it is another profile.
func (l Library) dropBundle(ctx context.Context, h Home, r def.RemoveRequest, files map[string][]byte) (def.Change, error) {
	ch, res, at := def.Change{Artifact: def.Locked{ID: r.ID}}, error(nil), "profiles/"+r.Profile+"/"
	submit := submitted(h, r.Caller, r.Profile, reload.CommandRemove, r.ID, [2]time.Duration{r.ConnectWait, r.Wait}, &ch, &res, nil)
	done, err := h.Write(ctx, Write{Command: "plugin remove " + r.ID, Stage: stageOf(r.Caller),
		Plan: func() ([]Change, error) {
			if err := l.canRemove(ctx, h, r); err != nil {
				return nil, err
			}
			var own struct{ Bundles []string }
			if err := yaml.Unmarshal(files[at+"profile.yaml"], &own); err != nil {
				return nil, err
			}
			if slices.Contains(own.Bundles, r.ID) {
				return nil, refused("the release ships %s with %s: edit %s to drop it", r.Profile, r.ID, h.path(at+"profile.yaml"))
			}
			was, _, err := l.profile(ctx, h, r.Profile)
			var b []byte
			if err == nil {
				b, err = profile.Without(was, r.Profile, r.ID)
			}
			var rd launch.Rendered
			var rows []string
			if err == nil {
				rows, err = l.brings(ctx, h, r.Profile, b, was)
			}
			if err == nil {
				rd, err = l.composes(ctx, h, r.Profile, r.Patches)
			}
			for i, row := range rd.Composition.Rows { // as those of an artifact have theirs
				if slices.Contains(rows, row.ID) {
					rd.Composition.Rows[i].Origin = r.ID
				}
			}
			if err == nil {
				err = def.CannotRemove(rd, r.Profile, r.ID)
			}
			if err != nil {
				return nil, err
			}
			layer := at + "aiops.patch.yml"
			patch, kept, err := profile.Forget(h.path(layer), func(id string) bool { return slices.Contains(rows, id) })
			for _, y := range kept {
				ch.Notes = append(ch.Notes, fmt.Sprintf("kept in %s, which patches a row that is gone: %s", layer, y))
			}
			changes := []Change{{Path: at + "profile.yaml", Data: b}}
			if patch != nil {
				changes = append(changes, Change{Path: layer, Data: patch})
			}
			return changes, err
		},
		Submit: func(ctx context.Context) error {
			rd, err := l.composes(ctx, h, r.Profile, r.Patches)
			if err == nil {
				err = stranded(h, r.Profile, rd)
			}
			if err != nil {
				return err
			}
			return submit(ctx)
		}})
	return changed(done, ch, err, res)
}

// brings are the ids of the rows that the profile has with its list more and not with its list less, but for
// groups, in one of which that is off no row could be turned on by itself. The layers of the site are left out: they may
// patch a row that one of the two has not.
func (l Library) brings(ctx context.Context, h Home, p string, less, more []byte) (out []string, err error) {
	var rows [2]launch.Rendered
	for i, list := range [][]byte{less, more} {
		dir, err := view(h, []Change{{Path: "profiles/" + p + "/profile.yaml", Data: list}})
		if err == nil {
			rows[i], err = l.Box.Render(ctx, launch.RenderRequest{Home: dir, Profile: p, Trust: h.trustFile, Server: p != "cli", Aside: []string{"profiles/" + p + "/aiops.patch.yml", "aiops.patch.yml"}})
		}
		if e := texts(rows[i].Diagnostics); err == nil && e != "" {
			err = refused("%s does not compose: %s", p, e)
		}
		if err = errors.Join(err, h.drop()); err != nil {
			return nil, err
		}
	}
	for _, row := range rows[1].Composition.Rows {
		if review.Row(rows[0], row.ID) == nil && row.Plugin != "core:group" {
			out = append(out, row.ID)
		}
	}
	return out, nil
}
