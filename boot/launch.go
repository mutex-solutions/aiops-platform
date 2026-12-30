// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The eight launch services of the prepare step (03-c3-kernel.md:63, :360;
// 07-c4-plugin-sdk.md:1359; from launch 0.3, ADR-063 decision 57 and ADR-041 decision
// 49). Each key is provider-bound to the launcher, which provides it from the root
// context before any row mounts.

// ConfigRefsID is the plugin id of config-refs, the row that resolves references.
const ConfigRefsID = "aiops/config-refs"

// configRefsReady names the key that config-refs provides once its listener is on
// internal/config (ADR-059, "configRefsReady"). Every row whose config holds a reference has
// it as a row-level inject (refsInject), so no such row is applied before its
// references can resolve, and each unloads in the owner turn in which config-refs
// quiesces. The static graph sees the same need: the restart closure of config-refs
// holds the rows with references, and where a required row of the role holds one the
// launcher adds config-refs and the key to the required set (RequiredFor; ADR-059
// decision 18), and so it does where an active provider of a required key in the root
// realm holds one (decision 24). With no config-refs in the module table the catalog
// still has the key, which nothing provides, so such a row stays PENDING. A row with a
// reference of the scheme secret also waits there for the resolver, by the intercept that
// the launcher gives it (rowIntercept; ADR-064 decision 38).
const configRefsReady = "configRefsReady"

// configRefsDryRun names the key of the dry run of references that config-refs
// provides (sdk/def/configrefs/v0; ADR-059 decision 16). boot imports no definition but
// launch, loader and composition (07-c4-plugin-sdk.md:37), so it names the key.
const configRefsDryRun = "configRefsDryRun"

// rootKeyNames are the keys that the root provides: the eight launch keys and the four
// built-ins of the kernel. No row provides them and none waits for them: the static
// graph leaves them out of the needs of a row (builder.needs) and the run-time audit
// counts them provided.
func rootKeyNames() []string {
	return append(launchKeyNames(), kernel.ReflectKey.Name(), kernel.RegistryKey.Name(), kernel.HooksKey.Name(), kernel.LoggerKey.Name())
}

// launchKeyNames are the launch keys, which the definition makes provider-bound
// (to the launcher, which is no row), whatever dist.yaml lists.
func launchKeyNames() []string {
	return []string{launch.ProfileContextKey.Name(), launch.CatalogKey.Name(), launch.CmdlineKey.Name(),
		launch.ReadyKey.Name(), launch.KillSwitchesKey.Name(), launch.AppExitKey.Name(),
		launch.RemoteHandshakeKey.Name(), launch.SidecarsRecheckKey.Name(),
		launch.ModuleTableKey.Name(), launch.ModuleSchemasKey.Name(), launch.DrainedKey.Name(), launch.AvailabilityRecheckKey.Name(), launch.LogTapKey.Name()}
}

func isRootKey(name string) bool { return slices.Contains(rootKeyNames(), name) }

// refsInject returns the inject of a row: its own, and configRefsReady when its config
// holds a reference. config-refs itself never waits for itself.
func refsInject(r ComposedRow) []string {
	if len(r.Refs) == 0 || r.Plugin == ConfigRefsID || slices.Contains(r.Inject, configRefsReady) {
		return slices.Clone(r.Inject)
	}
	return slices.Sorted(slices.Values(append(slices.Clone(r.Inject), configRefsReady)))
}

// profileContext is the profileContext service. Compose reads the layer files
// again, so it sees a file that changed since boot; Admit and Plan work on
// compositions that this launcher composed, which it remembers by digest: the
// definition's Composition holds plain values and not the full provenance that
// gate check 8 reads (08-profiles-roadmap-adrs.md:504). A composition it never
// made is refused.
type profileContext struct {
	profile, role string
	src           Sources
	opt           Options
	mods          ModuleTable
	dist          DistManifest
	roles         []Role
	root          *kernel.Root // read for config-refs's dry run; set before the services are provided
	cat           *catalog     // the entries that stampRefs reads
	signed        Distribution
	release       *Release
	tie           map[string]Tie
	commits       chan struct{} // pinged at each commit: the run loop publishes the rows
	box           *toolbox
	guest         bool        // the run is Toolbox.Run's
	drained       *drainedSet // the registrations of Drained(), which a durable swap asks (swap.go)
	waits         *waits      // what durable said last (launch_minor.go)
	// build is Registry.Remote; limits is what the effective limits, which --limits may
	// have replaced, give a remote plugin.
	build  func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error)
	limits launch.RemoteLimits

	keepStores func(map[string][]string) // RunOptions.KeepStores; stores, guarded by mu, is what it was given last

	mu        sync.Mutex
	stores    map[string][]string
	committed Composition
	// replaced is the generation that committed took the place of, which a rollback
	// mounts again, and admittedLast the admitted copy of the generation that Admit
	// admitted last, which reload mounts before it commits it: with committed, the
	// generations whose rows the loader may mount (pinned).
	replaced, admittedLast Composition
	known                  map[Digest]Composition
	order                  []Digest
	given                  map[string]remoteModule // by artifact id, what the loader was last given (remote)
}

// maxKnown bounds the compositions remembered besides the committed one.
const maxKnown = 16

var _ launch.ProfileContext = (*profileContext)(nil)

func (p *profileContext) Profile() string { return p.profile }
func (p *profileContext) Role() string    { return p.role }

func (p *profileContext) Layers() []launch.Layer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return layersOf(p.committed)
}

func (p *profileContext) remember(c Composition) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rememberLocked(c)
}

// rememberLocked keeps c as the composition of its digest, replacing an older one: the
// digest leaves provenance out, and the newest compose is the one to judge.
func (p *profileContext) rememberLocked(c Composition) {
	if i := slices.Index(p.order, c.Digest); i >= 0 {
		p.order = slices.Delete(p.order, i, i+1)
	}
	p.known[c.Digest] = c
	p.order = append(p.order, c.Digest)
	if len(p.order) > maxKnown {
		delete(p.known, p.order[0])
		p.order = p.order[1:]
	}
}

// lookup finds the composition lc stands for. Two can share a digest: the committed one,
// which is the launcher's admitted copy, and the newest that Compose returned, which may
// enable a row the copy has detached or carry other provenance. Admit judges the newest
// (newest); Plan and Commit take the committed one when lc is it, row for row. A
// composition that is looked up again is the newest, so the one that reload plans from
// is not forgotten while it is in use.
func (p *profileContext) lookup(lc launch.Composition, newest bool) (Composition, error) {
	if err := p.released(); err != nil {
		return Composition{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	d := Digest(lc.Digest)
	k, known := p.known[d]
	if known {
		p.rememberLocked(k)
	}
	switch {
	case p.committed.Digest == d && (!known || !newest && sameEnabled(lc, p.committed)):
		return p.committed, nil
	case known:
		return k, nil
	}
	return Composition{}, fmt.Errorf("composition %x was not composed by this launcher (or was forgotten)", d[:6])
}

// released is kernel.ErrInactive once the root that the services are provided from is
// closing, which is the launcher's release, and nil before: Compose, and Admit, Plan,
// Commit and RequiredOf through lookup, then refuse (07-c4-plugin-sdk.md:518).
func (p *profileContext) released() error {
	if p.root.Context().Std().Err() != nil {
		return kernel.ErrInactive
	}
	return nil
}

// sameEnabled reports whether lc has the rows of c, each enabled as in c, and lost the same
// ones of the same artifacts, which the digest does not cover: the launcher's copy differs from
// what it was composed from in what is enabled only.
func sameEnabled(lc launch.Composition, c Composition) bool {
	return slices.Equal(lc.Lost, c.Lost) && slices.Equal(lc.Uncomposed, c.uncomposed()) &&
		slices.EqualFunc(lc.Rows, c.Rows, func(a launch.Row, b ComposedRow) bool { return a.ID == b.ID && a.Enabled == b.Enabled })
}

// admitted is the launcher's copy of c, what the tree runs of it: every row the gate
// denies is disabled (GateResult.Admitted). The loader's row is not in it.
func (p *profileContext) admitted(c Composition) Composition {
	w := WithLoader(c)
	a := GateWith(w, p.input(w)).Admitted(w)
	a.Rows = a.Rows[1:]
	return a
}

// input is what the gate reads at a live generation: the home is read again, so that
// trust.yaml, plugins.lock and the records count as they are now (ADR-060 decision 17).
func (p *profileContext) input(c Composition) GateInput {
	in, _ := bootInput(p.src.Home, p.profile, c, p.mods, p.signed, p.release, p.tie)
	return in
}

// remote is the function that the launcher hands the loader, and no one else: it turns
// the manifest that install kept of the remote plugin that plugins.lock holds under id
// into a plugin value, with the function of the module table (Registry.Remote; ADR-063
// decision 12), which it gives the effective limits of a remote plugin beside the
// manifest, and the report function that the loader gave it. It reads the home at every
// call, so it builds the value of a plugin that was locked after boot. The loader calls
// it at every mount of a row of the plugin: a create, a replacement of the
// row's fiber, a group activation that mounts its children, and a
// restart, or an update of the config, of a row whose value it did not build. A restart of
// the row's fiber, by OpRestart, a retry or a provider's epoch, reuses the value of its
// mount. The home may have changed since the gate read it: it builds the value of an
// artifact that a generation admitted, and of no other (pinned).
//
// The value is built from the home as it is now: the lock entry, the kept files and the
// record are read as the gate reads them (installedArtifact), and an id with no remote
// code to run is the loader's ErrUnknownPlugin, as is every id where the module table
// carries no function. The digest that plugins.lock names for id must be one that a
// generation the loader may mount pinned.
func (p *profileContext) remote(id string, report func(string)) (kernel.Plugin, error) {
	lock, lerr := ReadLock(p.src.Home, p.profile)
	a := installedArtifact(p.src.Home, p.profile, id, lock, lerr)
	man, err := remoteCode(id, a)
	if p.build == nil {
		err = errNoBuild
	}
	if err != nil {
		return kernel.Plugin{}, fmt.Errorf("%w %s: %w", loaderdef.ErrUnknownPlugin, id, err)
	}
	if !p.pinned(id, a.Digest) {
		return kernel.Plugin{}, fmt.Errorf("remote code of %s: plugins.lock names %s, and no generation that the gate admitted holds an enabled row of the plugin at that digest: the home changed after the gate read it", id, a.Digest)
	}
	pl, err := p.build(a.Kept.Manifest, p.limits, report)
	if err == nil {
		p.mu.Lock()
		p.given[id] = newRemoteModule(a.Digest, man)
		p.mu.Unlock()
	}
	return pl, err
}

// errNoBuild is why a module table with no Registry.Remote builds no value of remote code.
var errNoBuild = errors.New("the module table carries no function that builds the value of remote code")

// entry is the catalog's entry of the locked remote plugin id, where the module table
// holds the proxy plugin: the entry that the gate reads (bootInput), from the home as it
// is now. The loader takes a change of a row's config for a commit in place by its
// volatile paths, as the plan of a generation does by the gate's (effectOf).
func (p *profileContext) entry(id string) (launch.CatalogEntry, bool) {
	lock, lerr := ReadLock(p.src.Home, p.profile)
	man, err := remoteCode(id, installedArtifact(p.src.Home, p.profile, id, lock, lerr))
	if _, proxy := p.mods[RemoteID]; !proxy || err != nil {
		return launch.CatalogEntry{}, false
	}
	e := remoteEntry(man)
	return launch.CatalogEntry{ID: id, Version: e.Release, Needs: union(e.Needs, p.mods[RemoteID].Needs), Volatile: volatilePaths(e.Volatile)}, true
}

// signer is the signer of the record of the installed artifact id, at the digest that the
// committed composition pins, or "" where none reads.
func (p *profileContext) signer(id string) string {
	p.mu.Lock()
	lock := pinnedLock(p.committed.Locks)
	p.mu.Unlock()
	return p.signerOf(id, lock)
}

func (p *profileContext) signerOf(id string, lock []LockEntry) string {
	a := installedArtifact(p.src.Home, p.profile, id, lock, nil)
	if a.Err != nil {
		return ""
	}
	return a.Record.Signer
}

// Signed is the distribution of the process and the signer of each artifact that lc pins in
// its digest or has a row of, which code built into the distribution has and pins nothing.
func (p *profileContext) Signed(lc launch.Composition) (launch.Signed, error) {
	c, err := p.lookup(lc, false)
	if err != nil {
		return launch.Signed{}, err
	}
	out, lock := launch.Signed{Distribution: p.signed.Digest, Signers: map[string]string{}}, pinnedLock(c.Locks)
	for _, l := range lock {
		out.Signers[l.ID] = p.signerOf(l.ID, lock)
	}
	for _, r := range lc.Rows {
		if _, known := out.Signers[r.Origin]; r.Origin != "" && !known {
			out.Signers[r.Origin] = p.signerOf(r.Origin, lock)
		}
	}
	return out, nil
}

// pinned reports whether a generation whose rows the loader may mount pinned digest for
// the locked plugin id and holds an enabled row of it: the committed generation, the one
// it replaced, or the one that Admit admitted last. Each is an admitted copy, in which a
// row that the gate denied is disabled, and the lock digests of each are those that its
// generation digest covers.
func (p *profileContext) pinned(id, digest string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range []Composition{p.committed, p.replaced, p.admittedLast} {
		if slices.Contains(c.Locks, LockDigest{Name: id, Digest: digest}) &&
			slices.ContainsFunc(c.Rows, func(r ComposedRow) bool { return r.Enabled && r.Plugin == id }) {
			return true
		}
	}
	return false
}

// Committed is the composition the process runs: the one it booted until reload commits
// another (ADR-059 decision 15; the committer of S4a replaces the caller). It is the
// launcher's admitted copy, so a row the gate detached at boot is disabled in it and a
// rollback to it does not mount the row.
func (p *profileContext) Committed() launch.Composition {
	p.mu.Lock()
	defer p.mu.Unlock()
	return launchComposition(p.committed)
}

// Commit makes a composition that Compose returned the committed one, so that Committed,
// Layers and Required follow what the tree runs. The composition it replaces is
// remembered, so that a rollback can commit it again.
func (p *profileContext) Commit(lc launch.Composition) error {
	c, err := p.lookup(lc, false)
	if err != nil {
		return err
	}
	c = p.admitted(c)
	p.mu.Lock()
	was := p.committed
	if was.Digest != c.Digest {
		p.rememberLocked(was)
		p.replaced = was
	}
	p.committed = c
	p.mu.Unlock()
	p.keep(p.durables(was), p.durables(c)) // each provider that left was drained
	ping(p.commits)
	return nil
}

// Required is the required set of the committed composition for the role. The loader
// is not a row of the composition it serves, so its id is left out: boot's own mount
// of it is checked at boot, and readiness would otherwise wait for a row it cannot
// see.
func (p *profileContext) Required() launch.RequiredSet {
	p.mu.Lock()
	c := p.committed
	p.mu.Unlock()
	return p.requiredOf(c)
}

// Toolbox returns the launcher's toolbox (toolbox.go).
func (p *profileContext) Toolbox() launch.Toolbox { return p.box }

// RequiredOf is the required set of a composition that Commit would take.
func (p *profileContext) RequiredOf(lc launch.Composition) (launch.RequiredSet, error) {
	c, err := p.lookup(lc, false)
	if err != nil {
		return launch.RequiredSet{}, err
	}
	return p.requiredOf(c), nil
}

func (p *profileContext) requiredOf(c Composition) launch.RequiredSet {
	set := RequiredFor(WithLoader(c), p.mods, p.dist, p.roles)
	return launch.RequiredSet{Rows: slices.DeleteFunc(set.Rows, func(id string) bool { return id == LoaderRowID }), Keys: set.Keys}
}

func (p *profileContext) Compose(ctx context.Context) (launch.Composition, error) {
	if err := cmp.Or(ctx.Err(), p.released()); err != nil {
		return launch.Composition{}, err
	}
	opt := p.opt
	opt.Locks = lockDigests(p.src.Home, p.profile)
	c, _, err := Compose(p.src, opt)
	if err == nil {
		err = cmp.Or(CheckReserved(c), runnable(c, p.guest))
	}
	if err != nil {
		return launch.Composition{}, err
	}
	// Admit, Plan and Commit take the composition from here, so the tree that is checked is
	// the tree that is mounted. A live generation with a denied row is rejected whole, so
	// the graph of every row is that of what the process would run.
	if slices.ContainsFunc(c.Rows, holdsSecret) {
		w := WithLoader(c)
		mods := p.input(w).Mods
		g, _, _ := BuildGraph(w, mods, p.dist, p.roles)
		c = p.stampRefs(c, mods, g)
	}
	p.remember(c)
	return launchComposition(c), nil
}

func (p *profileContext) Admit(ctx context.Context, lc launch.Composition) (launch.Admission, error) {
	if err := ctx.Err(); err != nil {
		return launch.Admission{}, err
	}
	c, err := p.lookup(lc, true)
	if err != nil {
		return launch.Admission{}, err
	}
	w := WithLoader(c)
	in := p.input(w)
	a := AdmitWith(w, in, p.roles)
	// Every denied row is listed, a required one too: its denial is also an error that
	// rejects the generation, and reload reports either as ErrDenied (ADR-059 decision 15).
	// A disabled row is detached already, so only check 8 denies it here, as it did before
	// the gate evaluated an artifact's disabled rows (launchAdmission).
	errs := p.configErrors(ctx, c, in)
	if lines := errorLines(a); len(lines) > 0 {
		errs = append([]error{errors.New(strings.Join(lines, "; "))}, errs...)
	}
	p.mu.Lock()
	committed := p.committed
	p.mu.Unlock()
	lost, gone := p.drained.accepted(p.swapped(committed, c), lc.AcceptLoss)
	if err := errors.Join(p.drained.undrained(ctx, gone), p.stranded(p.durables(committed), c)); err != nil {
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		p.mu.Lock()
		p.admittedLast = a.Admitted
		p.mu.Unlock()
	}
	// An artifact with no bundle that reads, whose rows an operator disabled, does not hold up
	// the generation in which a gate stops expecting them (ADR-066 decision 6).
	out := launchAdmission(a)
	for _, v := range lost {
		out.Losses = append(out.Losses, p.drained.answer(ctx, v))
	}
	out.Denied = slices.DeleteFunc(out.Denied, func(d launch.Denial) bool { return slices.Contains(c.off, d.Row) })
	return out, errors.Join(errs...)
}

// dryRun is the dry run that config-refs provides under configRefsDryRun
// (sdk/def/configrefs/v0 DryRun), by its method set.
type dryRun interface {
	Check(ctx context.Context, config any, decode func(any) error) error
}

// configErrors checks the config of every row that the generation c creates, enables
// or changes in any field, and of the rows held by a group it replaces (changedRows;
// 03-c3-kernel.md:377, "every changed config"; ADR-059 decision 16). A config with no
// reference is decoded with the plugin's own Decode; that of a locked remote plugin is
// the Decode of the value of the artifact that the gate judges on in, which the loader
// would mount, and a value that cannot be built leaves the config unchecked, which is the
// row's error. One that holds a reference is
// checked by the dry run of the config-refs row ACTIVE in the root realm, which resolves
// it as it would for the mount, decodes the resolved tree with the plugin's Decode and
// returns no value. With no such row, or when c disables, removes or mounts config-refs
// again, so that the tree would resolve the reference with another instance or none, it
// is refused with launch.ErrRefsUnchecked. One of a row of tenant scope that holds a secret
// reference is not checked: the secret is each tenant's, and the verdict on the trees finds
// one that does not resolve (ADR-065 decision 18), unless no tree could resolve
// it. The error of a dry run is wrapped, so it still matches the definition's ErrUnresolved.
func (p *profileContext) configErrors(ctx context.Context, c Composition, in GateInput) []error {
	p.mu.Lock()
	old := p.committed
	p.mu.Unlock()
	changed, remounted := changedRows(old, c, p.roles)
	moves := refsMove(old, c, p.roles, remounted)
	var dr dryRun
	looked := false
	var out []error
	for _, r := range c.Rows {
		if !changed[r.ID] {
			continue
		}
		var decode func(any) error
		pl, _ := p.mods[r.Plugin].Plugin.(kernel.Plugin)
		if in.Mods[r.Plugin].Runs == RemoteID {
			err := errNoBuild
			if p.build != nil {
				// The value is built for its Decode alone, so the build reports nothing.
				pl, err = p.build(in.Artifacts[r.Plugin].Kept.Manifest, p.limits, nil)
			}
			if err != nil {
				out = append(out, fmt.Errorf("row %q: plugin %s: %w", r.ID, r.Plugin, err))
				continue
			}
		}
		if pl.Decode != nil {
			decode = func(v any) error {
				if err := decodes(pl.Decode, v); err != nil {
					return fmt.Errorf("config: %w", err)
				}
				return nil
			}
		}
		var err error
		switch cfg := plain(r.Config); {
		case len(r.Refs) == 0 && decode != nil:
			err = decode(cfg)
		case len(r.Refs) == 0:
		case r.Scoped && holdsSecret(r):
			if why := stampOf(r.Config).refused; why != "" {
				err = fmt.Errorf("config: %s: %w", why, launch.ErrRefsUnchecked)
			}
		case moves:
			err = fmt.Errorf("config-refs changes in this generation: %w", launch.ErrRefsUnchecked)
		default:
			if !looked {
				dr, looked = p.configRefs(ctx), true
			}
			err = fmt.Errorf("config-refs is not ACTIVE: %w", launch.ErrRefsUnchecked)
			if dr != nil {
				err = dr.Check(ctx, cfg, decode)
			}
		}
		if err != nil {
			out = append(out, fmt.Errorf("row %q: %w", r.ID, err))
		}
	}
	return out
}

// refsMove reports whether a generation from old to nw disables, removes or mounts again
// a config-refs row (remounted), or makes one: the running one cannot answer for the
// references of such a generation.
func refsMove(old, nw Composition, roles []Role, remounted map[string]bool) bool {
	was, act := ActiveRows(old, roles), ActiveRows(nw, roles)
	return slices.ContainsFunc(slices.Concat(old.Rows, nw.Rows), func(r ComposedRow) bool {
		return r.Plugin == ConfigRefsID && (was[r.ID] != act[r.ID] || remounted[r.ID])
	})
}

// configRefs returns the dry run of the config-refs row while it is ACTIVE in the root
// realm, or nil. The launcher holds the root, which resolves no key, so it reads the
// provision: Root.Inspect copies out the value of a plain Provide.
func (p *profileContext) configRefs(ctx context.Context) dryRun {
	ins, _ := p.root.Inspect(ctx) // an error lists nothing: no dry run, so a reference is refused
	for _, pv := range ins.Provisions {
		name, realm, _ := strings.Cut(pv.Key, "@")
		if d, ok := pv.Value.(dryRun); ok && pv.Active && pv.Plugin == ConfigRefsID && name == configRefsDryRun && !strings.Contains(realm, "/") {
			return d
		}
	}
	return nil
}

// changedRows returns the rows of nw that run, those of tenant scope among them, and that a
// generation from old creates, enables or changes in any field (changed), and of those the
// ones it mounts with a row other than the one that runs (remounted): created, enabled,
// changed in a field other than required and roles, or held by a group that is, which the
// loader replaces with its rows. A row held by a remounted group is changed too. A row
// whose secret reference the generation refuses, and the one that runs did not, is changed;
// one whose refusal it lifts is not (lifted).
func changedRows(old, nw Composition, roles []Role) (changed, remounted map[string]bool) {
	was, act, before := runningRows(old, roles), runningRows(nw, roles), indexRows(old)
	changed, remounted = map[string]bool{}, map[string]bool{}
	for _, r := range nw.Rows {
		fields := changedFields(lifted(before[r.ID].Row, r.Row), r.Row)
		mounts := slices.ContainsFunc(fields, func(f FieldName) bool {
			return f != FieldRequired && f != FieldRoles && (f != FieldConfig || r.Plugin != pluginGroup)
		})
		remounted[r.ID] = act[r.ID] && (!was[r.ID] || mounts || remounted[r.Parent])
		changed[r.ID] = remounted[r.ID] || act[r.ID] && len(fields) > 0
	}
	return changed, remounted
}

// decodes runs a Decode as the kernel does: a panic is an error.
func decodes(decode func(any) (any, error), raw any) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("Decode panicked: %v", v)
		}
	}()
	_, err = decode(raw)
	return err
}

// checkName names check n by its number and its name in the one gate text, or the
// module table lookup that runs before the ten checks.
func checkName(n int) string {
	if n == checkResolve {
		return "module table"
	}
	return fmt.Sprintf("%d %s", n, GateChecks()[n-1].Name)
}

// errorLines are the lines of an admission that stop boot.
func errorLines(a Admission) []string {
	var out []string
	for _, l := range a.Diagnostics() {
		if rest, ok := strings.CutPrefix(l, "error: "); ok {
			out = append(out, rest)
		}
	}
	return out
}

func (p *profileContext) Plan(ctx context.Context, from, to launch.Composition) (launch.Plan, error) {
	if err := ctx.Err(); err != nil {
		return launch.Plan{}, err
	}
	f, err := p.lookup(from, false)
	if err != nil {
		return launch.Plan{}, err
	}
	t, err := p.lookup(to, false)
	if err != nil {
		return launch.Plan{}, err
	}
	// The plan starts from what the tree runs: the committed composition is the copy the
	// gate admitted when it was committed, and a candidate the tree runs passed Admit.
	// Gating it again against the home as it is now would disable a row it still mounts.
	f, t = WithLoader(f), WithLoader(t)
	in := p.input(t)
	ta := GateWith(t, in).Admitted(t)
	g, _, _ := BuildGraph(ta, in.Mods, p.dist, p.roles)
	return launchPlan(Diff(f, ta, g)), nil
}

// catalog is the catalog service: the module table and the key table. It keeps the
// Go values of the module table for boot, which builds the binding maps and the
// loader's config from them; no method returns one. All of it is read-only after
// construction but remote, signer, content and module, which boot sets before it provides the services.
type catalog struct {
	entries []launch.CatalogEntry
	byID    map[string]launch.CatalogEntry
	plugins map[string]kernel.Plugin
	keys    map[string]kernel.AnyKey
	remote  func(id string) (launch.CatalogEntry, bool) // profileContext.entry
	signer  func(id string) string                      // profileContext.signer
	content func() []launch.Carried                     // profileContext.content
	module  func(id string) (launch.ModuleInfo, bool)   // profileContext.module
	// The launcher indexes the registered values before providing the catalog.
	// Availability checks may run before any row of a module reaches Apply.
	modules   map[string]launch.ModuleInfo
	byEntry   map[kernel.Entry]string
	entryByID map[string]kernel.Entry
}

var _ launch.Catalog = (*catalog)(nil)

func (c *catalog) Entries() []launch.CatalogEntry { return slices.Clone(c.entries) }

// Lookup returns the entry of a plugin of the module table, or of a locked remote plugin
// (profileContext.entry), which Entries does not list.
func (c *catalog) Lookup(id string) (launch.CatalogEntry, bool) {
	e, ok := c.byID[id]
	if !ok && c.remote != nil {
		return c.remote(id)
	}
	return e, ok
}

func (c *catalog) Signer(id string) string { return c.signer(id) }

func (c *catalog) Content() []launch.Carried { return c.content() }

func (c *catalog) Key(name string) (kernel.AnyKey, bool) {
	k, ok := c.keys[name]
	return k, ok
}

// newCatalog builds the catalog from a registry. It checks that every entry of the
// module table carries a defined kernel.Plugin whose own declarations, its keys and
// its hooks with their stages, agree with the entry's, which are read from its
// manifest (the static graph, the gate and the dumps read the entry and the kernel
// reads the plugin, so a disagreement would be silent), and builds the key table
// from the keys the plugins declare, the launch keys, the keys of the loader and
// composition definitions, the built-in keys of the kernel and Registry.Keys.
func newCatalog(reg Registry) (*catalog, error) {
	c := &catalog{byID: map[string]launch.CatalogEntry{}, plugins: map[string]kernel.Plugin{}, keys: map[string]kernel.AnyKey{},
		modules: map[string]launch.ModuleInfo{}, byEntry: map[kernel.Entry]string{}}
	var errs []error
	add := func(k kernel.AnyKey) {
		// A Dep holds the key's data and a Key[T] holds a wrapper of it: the two are told
		// apart by name and major, which is how the loader compares keys too.
		if old, ok := c.keys[k.Name()]; ok && old.Major() != k.Major() {
			errs = append(errs, fmt.Errorf("two keys are named %q, at majors %d and %d", k.Name(), old.Major(), k.Major()))
			return
		}
		c.keys[k.Name()] = k
	}
	for _, k := range knownKeys() {
		add(k)
	}
	for _, k := range reg.Keys {
		add(k)
	}
	for _, id := range sortedKeys2(reg.Modules) {
		e := reg.Modules[id]
		p, ok := e.Plugin.(kernel.Plugin)
		if !ok {
			errs = append(errs, fmt.Errorf("module %q: Plugin is %T, want a kernel.Plugin from kernel.Define", id, e.Plugin))
			continue
		}
		if p.ID != id {
			errs = append(errs, fmt.Errorf("module %q: its plugin declares the id %q", id, p.ID))
		}
		var provides, needs, wants []string
		for _, k := range p.Provides {
			add(k)
			provides = append(provides, k.Name())
		}
		for _, d := range p.Inject {
			add(d.Key())
			if d.Optional() {
				wants = append(wants, d.Key().Name())
			} else if !isRootKey(d.Key().Name()) {
				needs = append(needs, d.Key().Name())
			}
		}
		var hooks, declared []string
		for _, u := range p.Hooks {
			hooks = append(hooks, u.Hook()+"@"+u.Stage())
		}
		for _, h := range e.Hooks {
			declared = append(declared, h.Hook+"@"+h.StageName)
		}
		for _, f := range []struct {
			what       string
			plugin, ds []string
		}{{"provides", provides, e.Provides}, {"needs", needs, withoutRoot(e.Needs)}, {"wants", wants, e.Wants}, {"hooks", hooks, declared}} {
			if !sameSet(f.plugin, f.ds) {
				errs = append(errs, fmt.Errorf("module %q: the plugin %s %v and the module entry %s %v differ", id, f.what, sorted(f.plugin), f.what, sorted(f.ds)))
			}
		}
		for _, name := range slices.Concat(e.Provides, e.Needs, e.Wants) {
			if _, ok := c.keys[name]; !ok {
				errs = append(errs, fmt.Errorf("module %q: key %q is not in the key table (add it to Registry.Keys)", id, name))
			}
		}
		c.plugins[id] = p
		ce := launch.CatalogEntry{ID: id, Module: e.Module, Version: e.Release, Provides: slices.Clone(e.Provides),
			Needs: slices.Clone(e.Needs), Volatile: volatilePaths(e.Volatile)}
		c.entries = append(c.entries, ce)
		c.byID[id] = ce
		c.modules[id] = launch.ModuleInfo{ID: id, Provides: slices.Clone(e.Provides),
			Inject: slices.Clone(e.Needs), Durable: e.Durable}
	}
	if _, ok := c.keys[configRefsReady]; !ok { // no config-refs: a key nothing may provide
		c.keys[configRefsReady] = kernel.NewKey[struct{}](configRefsReady, 0, kernel.ProviderBound())
	}
	return c, errors.Join(errs...)
}

func sortedKeys2[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	sort.Strings(s)
	return s
}

func sameSet(a, b []string) bool { return slices.Equal(sorted(a), sorted(b)) }

func withoutRoot(in []string) []string {
	var out []string
	for _, s := range in {
		if !isRootKey(s) {
			out = append(out, s)
		}
	}
	return out
}

// cmdline is the cmdline service. Flag reads the flags the operator gave, plus the
// home as "home" whether it came from --home or from AIOPS_HOME, so a row can read
// where the process keeps its files (the documents name no flag but the references
// ${flag:name}, 03-c3-kernel.md:68). The streams, the directory and the environment
// are what RunOptions holds (launch 0.2).
type cmdline struct {
	args    []string
	flags   map[string]string
	env     func(string) string
	stdio   Stdio
	dir     string
	environ []string
}

var _ launch.Cmdline = cmdline{}

func (c cmdline) Args() []string { return slices.Clone(c.args) }

func (c cmdline) Flag(name string) (string, bool) {
	v, ok := c.flags[name]
	return v, ok
}

// Env reads the environment of the process for a name with launch.EnvPrefix: any
// other name, and a variable that is empty, is not set (08-profiles-roadmap-adrs.md:162).
func (c cmdline) Env(name string) (string, bool) {
	if !strings.HasPrefix(name, launch.EnvPrefix) {
		return "", false
	}
	v := c.env(name)
	return v, v != ""
}

func (c cmdline) Stdin() io.Reader  { return c.stdio.In }
func (c cmdline) Stdout() io.Writer { return c.stdio.Out }
func (c cmdline) Stderr() io.Writer { return c.stdio.Err }
func (c cmdline) Dir() string       { return c.dir }
func (c cmdline) Environ() []string { return slices.Clone(c.environ) }

// latch is the ready service: a flag that readiness sets when the required set is
// ACTIVE and drops while a provider restarts (03-c3-kernel.md:67). Every change
// goes to changed, which the launcher publishes to the outside, under the latch's
// lock, so that the outside reads what the latch holds. end drops it for good: after
// a leak, and once the process stops, readiness has ended (ADR-059 decision 13) and
// the readiness row's next Set changes nothing. changed must not call IsReady. booted
// is the channel of Booted, which Run closes at the end of boot.
type latch struct {
	mu        sync.Mutex
	on, ended bool
	changed   func(bool)
	booted    chan struct{}
}

var _ launch.Ready = (*latch)(nil)

func (l *latch) set(v, end bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ended = l.ended || end
	if l.on != v && !(v && l.ended) {
		l.on = v
		l.changed(v)
	}
}

func (l *latch) Set()  { l.set(true, false) }
func (l *latch) Drop() { l.set(false, false) }
func (l *latch) end()  { l.set(false, true) }

func (l *latch) IsReady() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.on
}

func (l *latch) Booted() <-chan struct{} { return l.booted }

// switches is the killSwitches service, layer 6, read once at boot from the
// environment (08-profiles-roadmap-adrs.md:111, :126; ReadKillSwitches).
type switches KillSwitches

var _ launch.KillSwitches = switches{}

func (s switches) On(name string) bool {
	switch name {
	case launch.AgentsPaused:
		return s.AgentsPaused
	case launch.TelemetryDisabled:
		return s.TelemetryDisabled
	}
	return false
}

// handshakes is the remoteHandshake service: the handshake entry of each remote row,
// against the served data of the signed distribution manifest that the process runs
// (handshake.go; ADR-063 decision 57, its note of 2026-12-05).
type handshakes struct{ signed Distribution }

var _ launch.RemoteHandshake = handshakes{}

func (h handshakes) Entry(kept []byte) (launch.HandshakeEntry, error) {
	e, err := NewHandshake(h.signed, kept)
	if err != nil {
		return nil, err
	}
	return e, nil
}

// sidecarsKey names the key that the recheck notifies. boot imports no definition but
// launch, loader and composition (07-c4-plugin-sdk.md:37), so it finds the key by its
// name in the key table, which holds it where a plugin of the module table declares it.
const sidecarsKey = "sidecars"

// recheck is the sidecarsRecheck service (ADR-041 decision 49): it notifies the key
// sidecars alone, so the kernel runs the availability check of each of its consumers
// again, and keeps in held the instances that the provider holds after a report. Once
// the root is closing it refuses with kernel.ErrInactive.
type recheck struct {
	root *kernel.Root
	keys map[string]kernel.AnyKey
	held *held
}

// held is what the provider of sidecars last said that it holds after a report: each
// instance with the time of its report, which the status names among what the row of
// that instance waits for (ADR-041 decision 18, "The report", its note of 2026-12-06).
type held struct {
	mu sync.Mutex
	at map[string]time.Time
}

// reported returns, by row of g, what the row waits for of what held holds: the key, the
// instance, the row's plugin, and the time of its report.
func (h *held) reported(rows []composition.Row) map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]string{}
	for _, row := range rows {
		if at, ok := h.at[row.Plugin]; ok {
			out[row.ID] = sidecarsKey + ": " + row.Plugin + " reported at " + at.UTC().Format(time.RFC3339)
		}
	}
	return out
}

var _ launch.SidecarsRecheck = recheck{}

func (r recheck) Recheck() error {
	ctx := r.root.Context().Std()
	if ctx.Err() != nil {
		return kernel.ErrInactive
	}
	k, ok := r.keys[sidecarsKey]
	if !ok {
		return errors.New("sidecarsRecheck: the key table holds no key sidecars, which no plugin of the module table declares")
	}
	return r.root.Notify(ctx, k)
}

// Reported keeps what the provider holds after a report, in place of what it said last.
func (r recheck) Reported(at map[string]time.Time) error {
	if r.root.Context().Std().Err() != nil {
		return kernel.ErrInactive
	}
	r.held.mu.Lock()
	defer r.held.mu.Unlock()
	r.held.at = maps.Clone(at)
	return nil
}

// appExit is the appExit service. A request is not an exit: it is queued for the
// run loop, which owns the shutdown and the exit code (03-c3-kernel.md:63). The
// first request wins; later ones are dropped.
type appExit struct{ reqs chan launch.ExitRequest }

var _ launch.AppExit = appExit{}

func (a appExit) RequestExit(r launch.ExitRequest) {
	select {
	case a.reqs <- r:
	default:
	}
}
