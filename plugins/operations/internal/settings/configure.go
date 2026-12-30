// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Plan is the profile patch and optional undo record to write in one generation.
type Plan struct {
	Layer, Keep string
	Patch, Held []byte
	Candidate   launch.Rendered
	Activating  []string
	Disabling   []string
}

// Configure checks the request and renders the pending files before the home replaces anything.
func Configure(ctx context.Context, box launch.Toolbox, r def.ConfigureRequest, preview func(string, []byte) (string, error)) (Plan, error) {
	var p Plan
	q := def.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile}
	v, err := read(ctx, box, os.DirFS(r.Home), q)
	if err != nil {
		return p, err
	}
	rows, err := configureRows(v, r.Rows)
	if err != nil {
		return p, err
	}
	manifests := make(map[string]Manifest, len(rows))
	var manifestErr error
	for _, row := range rows {
		m, ok := manifests[row.Plugin]
		var err error
		if !ok {
			m, err = v.manifest(ctx, row.Plugin)
		}
		if r.Person && (err != nil || def.SettingsTwoPeople(row, m.Registers)) {
			return p, fmt.Errorf("%w: %s", def.ErrTwoPeople, row.ID)
		}
		if err != nil {
			manifestErr = err
			continue
		}
		manifests[row.Plugin] = m
	}
	p.Layer = "profiles/" + r.Profile + "/aiops.patch.yml"
	layer, err := OpenLayer(filepath.Join(r.Home, p.Layer))
	if err != nil {
		return p, err
	}
	var back *Back
	if r.Back != "" {
		path, err := ActPath(r.Profile, r.Back)
		if err != nil {
			return p, err
		}
		if r.On || r.Back == r.Keep {
			return p, fmt.Errorf("%w: a restore takes no switch and must use a different name to keep its undo", def.ErrUsage)
		}
		back, err = layer.ReadBack(filepath.Join(r.Home, path), r.Rows)
		if err != nil {
			return p, err
		}
	}
	upper, err := laterLayers(r.Home, r.Patches)
	if err != nil {
		return p, err
	}
	for i, row := range rows {
		touched, err := layer.Touched(r.Rows[i], back)
		if err != nil {
			return p, err
		}
		touched.Enabled = touched.Enabled || r.On
		if err := upper.check(r.Home, row, touched); err != nil {
			return p, err
		}
	}
	for i, row := range rows {
		if def.ConfigDigest(row.Config) != r.Rows[i].Digest {
			return p, fmt.Errorf("%w: %s", def.ErrChanged, row.ID)
		}
	}
	if manifestErr != nil {
		return p, manifestErr
	}
	on := map[string]bool{}
	if r.On {
		base := q
		base.Patches = nil
		rd, err := render(ctx, box, base, p.Layer, "aiops.patch.yml")
		if err != nil {
			return p, err
		}
		for _, row := range rows {
			on[row.ID] = !rowOf(rd.Composition.Rows, row.ID).Enabled
		}
	}
	var held []byte
	if r.Keep != "" {
		p.Keep, err = ActPath(r.Profile, r.Keep)
		if err == nil {
			held, err = layer.Keep(r.Rows, back)
		}
		if err != nil {
			return p, err
		}
	}
	parse := func(data []byte, example bool) (any, error) { return box.ParseConfig(ctx, data, example) }
	p.Patch, err = layer.Edit(r.Rows, on, back, parse, func(id string, values any) error {
		if faults := def.ReferenceErrors(values, manifests[rowOf(rows, id).Plugin].Schema); len(faults) != 0 {
			return &def.FieldError{Row: id, Fields: faults}
		}
		return nil
	})
	if err != nil || p.Patch == nil {
		return p, err
	}
	if p.Keep != "" {
		if err := canKeep(filepath.Join(r.Home, p.Keep)); err != nil {
			return p, err
		}
		p.Held = held
	}
	q.Home, err = preview(p.Layer, p.Patch)
	if err != nil {
		return p, err
	}
	p.Candidate, err = render(ctx, box, q)
	if err != nil {
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		return p, configFault(rows[0].ID, "", "The changed profile does not compose.")
	}
	for _, row := range rows {
		x := rowOf(p.Candidate.Composition.Rows, row.ID)
		if x.ID == "" || r.On && !x.Enabled {
			return p, fmt.Errorf("%w: the changed profile does not show row %s", def.ErrRefused, row.ID)
		}
		if err := Validate(row.ID, x.Config, manifests[row.Plugin].Schema); err != nil {
			return p, err
		}
		if x.Enabled && (r.On || !row.Enabled) {
			p.Activating = append(p.Activating, row.ID)
		} else if !x.Enabled && row.Enabled {
			p.Disabling = append(p.Disabling, row.ID)
		}
	}
	if len(p.Candidate.Admission.Denied) != 0 || hasErrors(p.Candidate.Diagnostics) {
		return p, fmt.Errorf("%w: the changed profile does not pass admission", def.ErrRefused)
	}
	return p, nil
}

func hasErrors(ds []launch.Diagnostic) bool {
	for _, d := range ds {
		if !d.Warning {
			return true
		}
	}
	return false
}

func configureRows(v reader, requested []def.RowConfig) ([]launch.Row, error) {
	if len(requested) == 0 {
		return nil, fmt.Errorf("%w: name at least one row to configure", def.ErrUsage)
	}
	var rows []launch.Row
	owner := v.owners[requested[0].Row]
	for _, q := range requested {
		if owner == "" || v.owners[q.Row] != owner {
			return nil, fmt.Errorf("%w: row %s is not of the same addition", def.ErrNotAdded, q.Row)
		}
		row := rowOf(v.rows, q.Row)
		if row.ID == "" || row.Group || row.Plugin == "core:include" {
			return nil, fmt.Errorf("%w: row %s does not run a plugin", def.ErrNotAdded, q.Row)
		}
		rows = append(rows, row)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if seen[row.ID] {
			return nil, fmt.Errorf("%w: name each row once", def.ErrUsage)
		}
		seen[row.ID] = true
	}
	return rows, nil
}

func canKeep(path string) error {
	if err := actDir(path); err != nil {
		return fmt.Errorf("%w: the settings records directory is not available", def.ErrRefused)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: the settings record cannot be created under this name", def.ErrRefused)
	}
	return nil
}

// CanForget permits removal of a record, not a directory or anything through a link.
func CanForget(path string) (bool, error) {
	if err := actDir(path); err != nil {
		return false, fmt.Errorf("%w: the settings records directory is not available", def.ErrRefused)
	}
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return false, fmt.Errorf("%w: the settings record is not a regular file", def.ErrRefused)
	}
	return true, nil
}
