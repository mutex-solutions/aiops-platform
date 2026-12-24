// SPDX-License-Identifier: Apache-2.0

package composer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Limits are the limits of the guard, each per row and tenant.
type Limits struct {
	Deadline   time.Duration
	InFlight   int
	BreakAfter int
	Rest       time.Duration
}

// New returns the registry of the activation act, with no template.
func New(act *kernel.Context, limits Limits, log *slog.Logger) fleettemplates.Registry {
	return &registry{act: act, cfg: limits, log: log, rows: map[string]*row{}, guards: map[guardKey]*guard{}}
}

// registry holds the templates of one activation.
type registry struct {
	act *kernel.Context
	cfg Limits
	log *slog.Logger

	mu     sync.Mutex
	rows   map[string]*row
	guards map[guardKey]*guard
}

// row is one registration.
type row struct {
	c      *kernel.Context
	spec   fleettemplates.Spec
	fields plugin.Validator // of a whole block; nil for a template with no feature key
	t      fleettemplates.Template
	digest string // of spec, which holds the digest of the content
}

// newRow checks s and compiles the schema of its block.
func newRow(c *kernel.Context, s fleettemplates.Spec, t fleettemplates.Template) (*row, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	refuse := func(err error) error { return fmt.Errorf("%w: %q: %w", fleettemplates.ErrTemplate, s.Name, err) }
	if t == nil {
		return nil, refuse(errors.New("there is no template"))
	}
	s.Fields, s.Receivers = slices.Clone(s.Fields), slices.Clone(s.Receivers)
	b, err := json.Marshal(s)
	if err != nil {
		return nil, refuse(err)
	}
	r := &row{c: c, spec: s, t: t, digest: digest(b)}
	if s.Feature == "" {
		return r, nil
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}
	if s.Fields != nil {
		if err := json.Unmarshal(s.Fields, &schema); err != nil {
			return nil, refuse(err)
		}
	}
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	props[fleettemplates.Enabled] = map[string]any{"type": "boolean"}
	if s.OptIn {
		props[fleettemplates.OptIn] = map[string]any{"type": "boolean"}
	}
	schema["properties"] = props
	whole, err := json.Marshal(schema)
	if err == nil {
		r.fields, err = plugin.NewValidator(whole)
	}
	if err == nil {
		_, err = r.block(nil) // its defaults
	}
	if err != nil {
		return nil, refuse(err)
	}
	return r, nil
}

// block returns b with its defaults, checked against the schema.
func (r *row) block(b fleettemplates.Feature) (fleettemplates.Feature, error) {
	if r.spec.Feature == "" {
		return nil, nil
	}
	full, err := r.spec.Fill(b)
	if err == nil {
		err = r.fields.Validate(map[string]any(full))
	}
	return full, err
}

// Register implements fleettemplates.Registry.
func (r *registry) Register(c *kernel.Context, s fleettemplates.Spec, t fleettemplates.Template) error {
	leave, ok := r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	n, err := newRow(c, s, t)
	if err != nil {
		return err
	}
	return c.Effect(fleettemplates.Label(s.Name), func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, o := range r.rows {
			if o.spec.Name == s.Name || s.Feature != "" && o.spec.Feature == s.Feature {
				return nil, fmt.Errorf("%w: %q: the name or the feature key %q is registered", fleettemplates.ErrTemplate, s.Name, s.Feature)
			}
		}
		r.rows[s.Name] = n
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(r.rows, s.Name)
			maps.DeleteFunc(r.guards, func(k guardKey, _ *guard) bool { return k.row == c.Std() })
			return nil
		}, nil
	})
}

// set returns the templates registered now, by name, and the version that they give.
func (r *registry) set() ([]*row, string) {
	r.mu.Lock()
	rows := slices.SortedFunc(maps.Values(r.rows), func(a, b *row) int { return cmp.Compare(a.spec.Name, b.spec.Name) })
	r.mu.Unlock()
	version := []string{Release}
	for _, w := range rows {
		version = append(version, w.spec.Name+"@"+w.digest)
	}
	return rows, strings.Join(version, " ")
}

// Version implements fleettemplates.Registry.
func (r *registry) Version(context.Context) string {
	leave, ok := r.act.Enter()
	if !ok {
		return ""
	}
	defer leave()
	_, v := r.set()
	return v
}

// Inventory implements fleettemplates.Registry.
func (r *registry) Inventory() []string {
	leave, ok := r.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.rows))
}

// Validate implements fleettemplates.Registry.
func (r *registry) Validate(_ context.Context, doc []byte) (fleettemplates.Document, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return fleettemplates.Document{}, kernel.ErrInactive
	}
	defer leave()
	d, err := fleettemplates.ParseDocument(doc)
	if err != nil {
		return fleettemplates.Document{}, err
	}
	rows, _ := r.set()
	var refused []error
	for _, key := range slices.Sorted(maps.Keys(d.Features)) {
		block := d.Features[key]
		if i := slices.IndexFunc(rows, func(w *row) bool { return w.spec.Feature == key }); i >= 0 {
			d.Features[key], err = rows[i].block(block)
		} else if len(block) != 1 || block[fleettemplates.Enabled] != false {
			err = errors.New(`no template with this key is registered, so its block is {"enabled": false} or none`)
		}
		if err != nil {
			refused = append(refused, fmt.Errorf("features.%s: %w", key, err))
		}
		err = nil
	}
	if len(refused) > 0 {
		return fleettemplates.Document{}, fmt.Errorf("%w: %w", fleettemplates.ErrDocument, errors.Join(refused...))
	}
	return d, nil
}
