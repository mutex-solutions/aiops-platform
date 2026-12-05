// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ContributionSet is what the code behind a FromManifest value can carry for a
// manifest, as Go values: a manifest names keys and hooks, and a kernel.Plugin holds
// them. It is the contribution set of a remote plugin (08-profiles-roadmap-adrs.md:391)
// as far as that code serves it, and FromManifest takes nothing of a manifest that is
// outside it.
type ContributionSet struct {
	// Registries are the registry keys of the definitions marked contrib.
	Registries []kernel.AnyKey
	// Callbacks are the keys of the definitions marked callback, each as kernel.Need
	// and as kernel.Want: a uses entry takes the one that its "as" names.
	Callbacks []kernel.Dep
	// Hooks are the hooks marked remote, one HookUse per stage.
	Hooks []kernel.HookUse
}

// ManifestConfig is the config of a row of a FromManifest value, which its apply
// receives: the parsed config tree of the row, valid under the configSchema of the
// manifest. A commit in place hands the committed tree to the running activation
// (ADR-034 decision 21), so Tree follows the commits and Changed wakes a reader.
type ManifestConfig struct {
	tree atomic.Pointer[any]
	wake chan struct{}
}

// Tree returns the tree committed last, or the one the activation was applied with,
// each reference resolved as Apply receives it. A commit and every reader share it, so
// a reader must not modify it. The zero ManifestConfig holds none.
func (c *ManifestConfig) Tree() any {
	if t := c.tree.Load(); t != nil {
		return *t
	}
	return nil
}

// Changed returns a channel that holds a value after a commit in place, until one
// reader takes it: a wake for the goroutine that forwards Tree, not a count of the
// commits. A commit never waits for a reader.
func (c *ManifestConfig) Changed() <-chan struct{} { return c.wake }

// manifestHandOff is the hand-off of a FromManifest value: it stores the committed
// tree in the config of the running activation and leaves a wake, without waiting.
func manifestHandOff(applied, committed any) {
	to := applied.(*ManifestConfig)
	to.tree.Store(committed.(*ManifestConfig).tree.Load())
	select {
	case to.wake <- struct{}{}:
	default:
	}
}

// FromManifest returns the kernel.Plugin of a remote plugin's manifest: a copy of
// defined, the value that has the entry of the plugin whose code runs the manifest,
// under the id of m and with the declarations of m beside its own (ADR-063 decisions
// 10, 41 and 49; ADR-034 decision 21). The copy keeps the entry of defined, so it
// resolves what the bindings give that entry, and it takes no key from m that they
// would give:
//
//   - Inject is that of defined, a Need of each registry of registers, and of each
//     other entry of uses the Need or the Want that its "as" names (ADR-048 decision 39).
//     A uses entry that registers lists adds nothing (ADR-048 decision 46). A key is held
//     once: where defined wants it and m needs it, the Need takes the place of the Want.
//   - Hooks is that of defined and each entry of hooks, a hook and stage held once.
//   - Decode checks the row's config against configSchema, with the validator of this
//     package, and returns the *ManifestConfig that apply receives with m.
//   - The value has a hand-off (kernel.WithCommit) that restarts nothing.
//
// It fails, and returns no value, when m has no id or the id of defined, when runtimes
// does not hold remote, when provides holds an entry, when an entry of registers, uses
// or hooks is outside set, when a key m names is consumer-bound or signed or a hook
// sealed, whatever set holds, and when configSchema uses a keyword the validator does
// not read. It runs no code of m.
func FromManifest(defined kernel.Plugin, m Manifest, set ContributionSet, apply func(*kernel.Context, Manifest, *ManifestConfig) error) (kernel.Plugin, error) {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if m.ID == "" || m.ID == defined.ID {
		bad("id %q: a manifest has an id of its own, which is not that of the code that runs it", m.ID)
	}
	if !slices.Contains(m.Runtimes, "remote") {
		bad("runtimes %v does not hold remote", m.Runtimes)
	}
	for _, k := range m.Provides {
		bad("provides %s major %d: a remote plugin provides no key", k.Key, k.Major)
	}
	p := defined
	p.ID, p.Inject, p.Hooks = m.ID, slices.Clone(defined.Inject), slices.Clone(defined.Hooks)
	inject := func(field string, d kernel.Dep) {
		k := d.Key()
		i := slices.IndexFunc(p.Inject, func(o kernel.Dep) bool { return same(o.Key(), k.Name(), k.Major()) })
		switch _, bound, _ := kernel.KeyClasses(k); {
		case bound:
			bad("%s %s major %d: the key is consumer-bound or signed, and a manifest takes no key through the bindings of %s", field, k.Name(), k.Major(), defined.ID)
		case i < 0:
			p.Inject = append(p.Inject, d)
		case p.Inject[i].Optional() && !d.Optional():
			p.Inject[i] = d // the row waits for a key that either declaration needs
		}
	}
	for _, r := range m.Registers {
		if i := slices.IndexFunc(set.Registries, func(k kernel.AnyKey) bool { return same(k, r.Key, r.Major) }); i >= 0 {
			inject("registers", kernel.NeedKey(set.Registries[i]))
		} else {
			bad("registers %s major %d: no registry marked contrib", r.Key, r.Major)
		}
	}
	for _, u := range m.Uses {
		i := slices.IndexFunc(set.Callbacks, func(d kernel.Dep) bool {
			return same(d.Key(), u.Key, u.Major) && (u.As == "need" && !d.Optional() || u.As == "want" && d.Optional())
		})
		switch {
		case slices.Contains(m.Registers, KeyRef{Key: u.Key, Major: u.Major}):
		case i < 0:
			bad("uses %s major %d as %s: no key of a definition marked callback", u.Key, u.Major, u.As)
		default:
			inject("uses", set.Callbacks[i])
		}
	}
	for _, h := range m.Hooks {
		i := slices.IndexFunc(set.Hooks, func(u kernel.HookUse) bool { return u.Hook() == h.Hook && u.Stage() == h.Stage && h.Stage != "" })
		switch {
		case i < 0:
			bad("hooks %s at stage %s: no hook marked remote", h.Hook, h.Stage)
		case set.Hooks[i].Sealed():
			bad("hooks %s: the hook is sealed", h.Hook)
		case !slices.ContainsFunc(p.Hooks, func(u kernel.HookUse) bool { return u.Hook() == h.Hook && u.Stage() == h.Stage }):
			p.Hooks = append(p.Hooks, set.Hooks[i])
		}
	}
	schema, err := json.Marshal(m.ConfigSchema)
	if m.ConfigSchema == nil {
		schema = []byte("{}")
	}
	var v Validator
	if err == nil {
		v, err = NewValidator(schema)
	}
	if err != nil {
		bad("configSchema: %w", err)
	}
	if apply == nil {
		bad("no apply")
	}
	if err := errors.Join(errs...); err != nil {
		return kernel.Plugin{}, fmt.Errorf("plugin.FromManifest %s: %w", m.ID, err)
	}
	p.Decode = func(raw any) (any, error) {
		if raw == nil {
			raw = map[string]any{}
		}
		if err := v.Validate(raw); err != nil {
			return nil, fmt.Errorf("invalid config: %w", err)
		}
		c := &ManifestConfig{wake: make(chan struct{}, 1)}
		c.tree.Store(&raw)
		return c, nil
	}
	p.Apply = func(c *kernel.Context, cfg any) error { return apply(c, m, cfg.(*ManifestConfig)) }
	return kernel.WithCommit(p, manifestHandOff), nil
}

// same reports whether k is the key name at major; a nil or zero key is none.
func same(k kernel.AnyKey, name string, major int) bool {
	return k != nil && k.Name() == name && name != "" && k.Major() == major
}
