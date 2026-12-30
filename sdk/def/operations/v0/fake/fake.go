// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory engine of the operations definition (ADR-061
// decision 18): it holds each home in memory, keeps the key pairs it generates and the
// signatures it makes, and the artifacts it packs, and writes no file. It reads a file
// only where a request names one that it did not make: a public key file of trust add,
// and the directory and the layout of plugin pack. It takes from its config what it
// cannot compute without the libraries of the operations row: a holder of every write
// lock, an interrupted write in every home, whether a process runs the profile, what
// the launcher's toolbox ships and renders, the distribution manifest of each image a
// registry holds, what a plugin directory packs to, the verdict of the gate at install
// and the final result of a submission. On that model it keeps the
// rules that do not concern files: the forms and refusals of trust add, the default
// root, the refusals of dist use and of plugin verify, the copy of a shipped profile,
// the restore of an interrupted write before the next one, and a lock with its wait.
// It imports the standard library, sdk/kernel and its definition only.
package fake

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is what the fake takes.
type Config struct {
	// LockWait is how long a second writer waits for the lock of a home; zero is two
	// minutes, the row's default.
	LockWait time.Duration
	// Held, when set, is the command of a holder of the lock of every home, which
	// never releases it.
	Held string
	// Interrupted gives every home what a trust add killed after its rename left: one
	// signer for left/* that the home did not hold before, and the snapshot of that
	// write.
	Interrupted bool
	// Running says that a process runs the profile of every home, so a trust add
	// answers restart-required with the reason not-submitted.
	Running bool
	// Shipped and Rendered stand for the launcher's toolbox: the shipped files by path,
	// and what Render answers for each profile.
	Shipped  map[string][]byte
	Rendered map[string]launch.Rendered
	// Images stand for a registry: the distribution manifest of each image, by its
	// reference.
	Images map[string][]byte
	// Artifact is what the fake packs of every plugin directory, its digest aside.
	Artifact operations.Inspected
	// Template is the toolbox's Go template of echoers, its only Go template, by path,
	// and PyTemplate the Python template of echoers, by path; nil PyTemplate answers a
	// refusal, as a toolbox that carries no Python template (ADR-061 decision 51).
	Template   map[string][]byte
	PyTemplate map[string][]byte
	// Summary, Failed and Skipped are what plugin check finds in any plugin: the
	// summary that ReadManifest answers, the obligations of its suite that fail, and the
	// generated tests that skip.
	Summary         launch.ManifestSummary
	Failed, Skipped []string
	// Verdict is what the gate answers at plugin install, and Result the final result
	// with which the running process of every home answers a submission; nil: no
	// process runs.
	Verdict launch.Verdict
	Result  *wire.Result
	// Process, when set, is the outcome of every submission in place of Result:
	// SubmitRefused, NoFinalResult, VerdictUnknown or ReasonNoAnswer, as the suite's
	// Setup.Process names them.
	Process string
	// Purge, when set, is how the running process of every home answers a purge, as the
	// suite's Setup.Purge says (added at 0.7).
	Purge func(scope string, cleared []string) (*wire.Purged, *wire.Error)
	// Judge is what the agent's binary says against a configuration, "" for one that it
	// accepts; nil accepts every one (added at 0.8).
	Judge func(config string) string
	// Built is what dist build answers.
	Built launch.Built
	// Site answers the inventory of the requested profile. It receives the caller's
	// patches and trust path; nil answers an empty site with the default trust policy.
	Site func(context.Context, operations.SiteRequest) (operations.Site, error)
	// SettingPlugins supplies config schemas and manifest destinations keyed by row plugin ID.
	SettingPlugins map[string]SettingPlugin
	// PatchRender models what later layers do to the fixture's rendered profile.
	PatchRender func(launch.RenderRequest, launch.Rendered) launch.Rendered
	// WholeConfigBy names a later whole config whose origin is obscured by a set.
	WholeConfigBy func(launch.RenderRequest, string) launch.Layer
	// DecodeConfig supplies the layer parser for non-JSON YAML when a test uses it. The fake
	// handles the JSON subset of YAML itself.
	DecodeConfig func(string) (map[string]any, error)
	// Reviews is what Review answers, by spec. A spec not offered is unreachable.
	Reviews map[string]operations.Review
	// Remote are the remote artifacts that every home holds, by plugin id, and Runtime
	// what the container runtime answers until SetRuntime (added at 0.5).
	Remote  map[string]Remote
	Runtime Runtime
}

// Remote and Runtime have the fields of the Remote and the Runtime of the suite,
// sdk/def/operations/v0/conformance, which say what each means.
type Remote struct {
	Profiles, Enabled         []string
	NoUnit, NoEndpoint, NoPin bool
	Tampered                  bool
}

type Runtime struct {
	None                    bool
	Kernel                  string
	Running, Systemd        []string
	StopFails, RestartFails bool
	// Program is the program of the container runtime that stops and restarts a unit of
	// the compose target; the fake words its commands with it, "runtime" when empty.
	Program string
}

// Fake is the in-memory engine.
type Fake struct {
	cfg       Config
	mu        sync.Mutex
	homes     map[string]*home
	keys      map[string]key       // the key files it generated, by path
	images    map[string]signature // the images it signed, by reference
	artifacts map[string]*artifact // the artifacts it packed, by layout and by spec
	news      map[string]bool      // the directories plugin new wrote
	calls     []string
	run       runtime              // the container runtime of 0.5
	docs      map[string]*document // the documents index compose wrote, by path
	served    map[string]string    // the path of each document that Serve serves, by URL
}

type home struct {
	state    state
	snapshot *state        // the state an interrupted write left to restore
	lock     chan struct{} // one slot: full while a writer holds the lock
}

type state struct {
	profiles []string // the profiles copied into the home, sorted
	signers  []operations.Signer
	dists    []string // nil when the field is absent
	records  []operations.Record
	current  string
	image    string
	layers   map[string]layer  // by profile
	kept     map[string]string // bundles/<id>/: the digest of the kept artifact, by id
	remote   map[string]remoteID
	kernel   string // the fingerprint of the kernel's pair, "" for none
	indexes  []operations.Index
	seen     map[string]uint64 // the serial of the last document accepted, by index
}

type key struct {
	id, password string
	private      bool
}

type signature struct{ digest, id string }

// New returns the fake with no config and the plugin that provides it under
// operations.Key. It takes no argument, so the generated cycle test of a consumer
// mounts it (ADR-060 decision 12).
func New() (*Fake, kernel.Plugin) { return NewWith(Config{}) }

// NewWith returns the fake with cfg and the plugin that provides it under
// operations.Key. Each activation provides the methods of operations.Operations
// only; Inventory and Calls are the test's (no side door, 07-c4-plugin-sdk.md §4.3).
func NewWith(cfg Config) (*Fake, kernel.Plugin) {
	if cfg.LockWait == 0 {
		cfg.LockWait = 2 * time.Minute
	}
	if cfg.Process != "" {
		cfg.Result = nil // such an outcome replaces the default result
	}
	f := &Fake{cfg: cfg, homes: map[string]*home{}, keys: map[string]key{}, images: map[string]signature{},
		artifacts: map[string]*artifact{}, news: map[string]bool{}, docs: map[string]*document{}, served: map[string]string{}}
	f.SetRuntime(cfg.Runtime)
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/operations-fake",
		Provides: []kernel.AnyKey{operations.Key},
		Apply:    func(c *kernel.Context, _ any) error { return operations.Key.Provide(c, served{f, c}) },
	})
}

// Inventory lists nothing: the definition takes no registration (ADR-060 decision 12).
func (f *Fake) Inventory() []string { return nil }

// Calls returns the methods called, in order.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// served is what an activation provides: each call is refused with kernel.ErrInactive
// once the activation is released, as the row refuses it.
type served struct {
	f   *Fake
	act *kernel.Context
}

// do runs f as the method name, refused with kernel.ErrInactive once the activation
// is released.
func do[T any](s served, name string, f func() (T, error)) (T, error) {
	leave, ok := s.act.Enter()
	if !ok {
		var zero T
		return zero, kernel.ErrInactive
	}
	defer leave()
	s.f.mu.Lock()
	s.f.calls = append(s.f.calls, name)
	s.f.mu.Unlock()
	return f()
}

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: %s", operations.ErrUsage, fmt.Sprintf(format, a...))
}

func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", operations.ErrRefused, fmt.Sprintf(format, a...))
}

func homeOf(dir string) error {
	if dir == "" {
		return usage("no home: %s is unset or empty", operations.HomeVar)
	}
	if !filepath.IsAbs(dir) {
		return usage("the home %s is not an absolute path", dir)
	}
	return nil
}

// absolute refuses a request path that is not absolute, as the row does.
func absolute(what, p string) error {
	if !filepath.IsAbs(p) {
		return usage("%s %q is not an absolute path", what, p)
	}
	return nil
}

// layoutSpec refuses a spec that names a layout by a relative path: a spec with
// oci:// names a reference, and any other names the absolute path of a layout.
func layoutSpec(spec string) error {
	if strings.HasPrefix(spec, "oci://") {
		return nil
	}
	return absolute("the layout", spec)
}

func password(c operations.Caller) (string, error) {
	if c.Env != nil {
		if v, ok := c.Env(operations.KeyPasswordVar); ok {
			return v, nil
		}
	}
	return "", usage("%s is unset", operations.KeyPasswordVar)
}

// home returns the home at dir, made on first use in the state the config gives.
// f.mu is held.
func (f *Fake) home(dir string) *home {
	h := f.homes[dir]
	if h == nil {
		h = &home{lock: make(chan struct{}, 1)}
		if f.cfg.Held != "" {
			h.lock <- struct{}{}
		}
		if f.cfg.Interrupted {
			h.state.signers = []operations.Signer{{KeyID: newID(), IDs: []string{"left/*"}}}
			h.snapshot = &state{}
		}
		f.installed(&h.state)
		f.homes[dir] = h
	}
	return h
}

// lock takes the lock of the home at dir within LockWait.
func (f *Fake) lock(ctx context.Context, dir string) (*home, func(), error) {
	f.mu.Lock()
	h := f.home(dir)
	f.mu.Unlock()
	t := time.NewTimer(f.cfg.LockWait)
	defer t.Stop()
	select {
	case h.lock <- struct{}{}:
		return h, func() { <-h.lock }, nil
	case <-t.C:
		return nil, nil, fmt.Errorf("%w, after %v, by %s", operations.ErrLocked, f.cfg.LockWait, f.cfg.Held)
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// write runs change on the state of the home at dir under its lock, after it restores
// an interrupted write; a change that fails leaves the state as it was.
func (f *Fake) write(ctx context.Context, dir string, change func(*state) error) ([]string, error) {
	return f.writeWith(ctx, dir, change, nil, nil, nil)
}

// writeWith lets submit observe the new state while the home is still locked for writes.
func (f *Fake) writeWith(ctx context.Context, dir string, change func(*state) error, beforeWrite func(), submit func() error, restored func()) ([]string, error) {
	h, unlock, err := f.lock(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	var notes []string
	var before, next state
	func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if h.snapshot != nil {
			h.state, h.snapshot = *h.snapshot, nil
			notes = append(notes, "restored the snapshot that an interrupted write left")
		}
		before = h.state
		next = before
		next.signers, next.dists, next.records = slices.Clone(next.signers), slices.Clone(next.dists), slices.Clone(next.records)
		next.profiles, next.layers, next.kept = slices.Clone(next.profiles), maps.Clone(next.layers), maps.Clone(next.kept)
		next.remote, next.indexes, next.seen = maps.Clone(next.remote), slices.Clone(next.indexes), maps.Clone(next.seen)
		if next.layers == nil { // a home no write has kept: kept is nil too
			next.layers, next.kept = map[string]layer{}, map[string]string{}
		}
	}()
	if err := ctx.Err(); err != nil {
		return notes, err
	}
	if err := change(&next); err != nil {
		return notes, err
	}
	if beforeWrite != nil {
		beforeWrite()
	}
	f.mu.Lock()
	h.state = next
	f.mu.Unlock()
	if submit != nil {
		if err := submit(); err != nil {
			f.mu.Lock()
			h.state = before
			f.mu.Unlock()
			if restored != nil {
				restored()
			}
			return notes, err
		}
	}
	return notes, nil
}

// Settle restores what an interrupted write left, as each write does.
func (s served) Settle(ctx context.Context, r operations.SettleRequest) (operations.Change, error) {
	return do(s, "Settle", func() (operations.Change, error) {
		notes, err := s.f.write(ctx, r.Home, func(*state) error { return homeOf(r.Home) })
		return operations.Change{Notes: notes}, err
	})
}

func (s served) Home(_ context.Context, r operations.HomeRequest) (operations.Home, error) {
	return do(s, "Home", func() (operations.Home, error) {
		if err := homeOf(r.Home); err != nil {
			return operations.Home{}, err
		}
		f := s.f
		f.mu.Lock()
		defer f.mu.Unlock()
		h := f.home(r.Home)
		if r.IndexesOnly {
			return operations.Home{Indexes: slices.Clone(h.state.indexes)}, nil
		}
		out := operations.Home{Profiles: slices.Clone(h.state.profiles), Signers: slices.Clone(h.state.signers), Indexes: slices.Clone(h.state.indexes), Distributions: slices.Clone(h.state.dists),
			Records: slices.Clone(h.state.records), Current: h.state.current, Image: h.state.image, Snapshot: h.snapshot != nil}
		if out.Distributions == nil {
			out.Distributions = []string{operations.Release}
		}
		if l, ok := h.state.layers[r.Profile]; ok {
			out.Bundles, out.Enabled, out.Locked = slices.Clone(l.bundles), maps.Clone(l.enabled), slices.Clone(l.locked)
		}
		out.Remote.Kernel = h.state.kernel
		for id, x := range h.state.remote {
			if out.Remote.IDs == nil {
				out.Remote.IDs = map[string]operations.RemoteID{}
			}
			out.Remote.IDs[id] = operations.RemoteID{Unit: x.unit, Endpoint: x.endpoint, Pin: x.pin}
		}
		return out, nil
	})
}

func (s served) AddTrust(ctx context.Context, r operations.TrustRequest) (operations.Change, error) {
	return do(s, "AddTrust", func() (operations.Change, error) {
		if err := homeOf(r.Home); err != nil {
			return operations.Change{}, err
		}
		if err := absolute("the key file", r.KeyFile); err != nil {
			return operations.Change{}, err
		}
		if err := operations.TrustForm(r); err != nil {
			return operations.Change{}, err
		}
		id, err := s.f.publicKey(r.KeyFile)
		if err != nil {
			return operations.Change{}, err
		}
		set := func(v []string) []string { return slices.Compact(slices.Sorted(slices.Values(v))) }
		notes, err := s.f.write(ctx, r.Home, func(st *state) error {
			if !r.Distribution {
				st.signers = append(st.signers, operations.Signer{KeyID: id, IDs: set(r.IDs), Runtimes: set(r.Runtimes), Signed: set(r.Signed)})
				return nil
			}
			if st.dists == nil {
				st.dists = []string{operations.Release}
			}
			if slices.Contains(st.dists, id) {
				return refused("distributions lists the key %s already", id)
			}
			st.dists = append(st.dists, id)
			return nil
		})
		ch := operations.Change{Notes: notes}
		if err != nil {
			return ch, err
		}
		ch.Written, ch.Outcome = []string{filepath.Join(r.Home, "trust.yaml")}, operations.NotRunning
		if s.f.cfg.Running {
			ch.Outcome, ch.Reason = operations.RestartRequired, operations.ReasonNotSubmitted
		}
		return ch, nil
	})
}

// publicKey returns the id of the public key file p: one the fake generated, or a
// file of one PEM block PUBLIC KEY of an ECDSA P-256 key.
func (f *Fake) publicKey(p string) (string, error) {
	f.mu.Lock()
	k, ok := f.keys[p]
	f.mu.Unlock()
	switch {
	case ok && k.private:
		return "", refused("%s is a private key file", p)
	case ok:
		return k.id, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", refused("read the public key: %v", err)
	}
	blk, rest := pem.Decode(b)
	if blk == nil || !bytes.HasPrefix(bytes.TrimSpace(b), []byte("-----BEGIN ")) || blk.Type != "PUBLIC KEY" || len(blk.Headers) > 0 || len(bytes.TrimSpace(rest)) > 0 {
		return "", refused("%s: not a public key file: one PEM block PUBLIC KEY and nothing else (ADR-020 decision 4)", p)
	}
	pk, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if ec, ok := pk.(*ecdsa.PublicKey); err != nil || !ok || ec.Curve != elliptic.P256() {
		return "", refused("%s: the public key is not an ECDSA P-256 key, the one algorithm taken at S2a (ADR-020 decision 2)", p)
	}
	sum := sha256.Sum256(blk.Bytes)
	return base64.StdEncoding.EncodeToString(sum[:]), nil
}

func (s served) GenerateKey(_ context.Context, r operations.KeyRequest) (operations.Written, error) {
	return do(s, "GenerateKey", func() (operations.Written, error) {
		if !filepath.IsAbs(r.Prefix) {
			return operations.Written{}, usage("the prefix %q is not an absolute path", r.Prefix)
		}
		pw, err := password(r.Caller)
		if err != nil {
			return operations.Written{}, err
		}
		paths := []string{r.Prefix + ".key", r.Prefix + ".pub"}
		f := s.f
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, p := range paths {
			_, statErr := os.Lstat(p)
			if _, ok := f.keys[p]; ok || statErr == nil {
				return operations.Written{}, refused("%s exists", p)
			}
		}
		id := newID()
		f.keys[paths[0]] = key{id: id, password: pw, private: true}
		f.keys[paths[1]] = key{id: id}
		return operations.Written{Paths: paths}, nil
	})
}

func (s served) ShowKey(_ context.Context, r operations.KeyShowRequest) (operations.KeyShown, error) {
	return do(s, "ShowKey", func() (operations.KeyShown, error) {
		if err := absolute("the key file", r.Key); err != nil {
			return operations.KeyShown{}, err
		}
		f := s.f
		f.mu.Lock()
		k, ok := f.keys[r.Key]
		f.mu.Unlock()
		if ok && k.private {
			pw, err := password(r.Caller)
			if err != nil {
				return operations.KeyShown{}, err
			}
			if pw != k.password {
				return operations.KeyShown{}, refused("%s is no private key this fake made, or the password is not its own", r.Key)
			}
			return operations.KeyShown{Fingerprint: k.id}, nil
		}
		id, err := f.publicKey(r.Key)
		if err != nil {
			return operations.KeyShown{}, err
		}
		return operations.KeyShown{Fingerprint: id}, nil
	})
}

func (s served) SignDist(_ context.Context, r operations.SignDistRequest) (operations.Written, error) {
	return do(s, "SignDist", func() (operations.Written, error) {
		if !filepath.IsAbs(r.Key) {
			return operations.Written{}, usage("the key file %q is not an absolute path", r.Key)
		}
		pw, err := password(r.Caller)
		if err != nil {
			return operations.Written{}, err
		}
		f := s.f
		f.mu.Lock()
		k, ok := f.keys[r.Key]
		f.mu.Unlock()
		if !ok || !k.private || k.password != pw {
			return operations.Written{}, refused("%s is no private key this fake made, or the password is not its own", r.Key)
		}
		ref, digest, err := f.image(r.Image)
		if err != nil {
			return operations.Written{}, err
		}
		f.mu.Lock()
		f.images[ref] = signature{digest: digest, id: k.id}
		f.mu.Unlock()
		return operations.Written{Paths: []string{repository(ref) + "@" + digestOf(ref+k.id)}}, nil
	})
}

// image returns the reference of an image of the config, oci:// trimmed, and the
// digest of its distribution manifest.
func (f *Fake) image(ref string) (string, string, error) {
	ref = strings.TrimPrefix(ref, "oci://")
	m, ok := f.cfg.Images[ref]
	if !ok {
		return "", "", refused("the registry holds no %s", ref)
	}
	return ref, digestOf(string(m)), nil
}

// repository returns ref without its tag.
func repository(ref string) string {
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// unitName is the name of the unit of the remote plugin id (ADR-047 decision 46).
func unitName(id string) string {
	base := strings.Replace(id, "/", "--", 1)
	if len(base) > 32 {
		base = base[:32]
	}
	sum := sha256.Sum256([]byte(id))
	return "remote-plugin-" + strings.TrimRight(base, "-") + "-" + hex.EncodeToString(sum[:])[:16]
}

func (s served) UseDist(ctx context.Context, r operations.UseRequest) (operations.Change, error) {
	return do(s, "UseDist", func() (operations.Change, error) {
		if err := homeOf(r.Home); err != nil {
			return operations.Change{}, err
		}
		ref, digest, err := s.f.image(r.Image)
		if err != nil {
			return operations.Change{}, err
		}
		s.f.mu.Lock()
		sig, signed := s.f.images[ref]
		s.f.mu.Unlock()
		notes, err := s.f.write(ctx, r.Home, func(st *state) error {
			if !signed || sig.digest != digest || !slices.Contains(st.dists, sig.id) {
				return refused("no key of distributions verifies a distribution manifest of %s", ref)
			}
			st.records = slices.DeleteFunc(st.records, func(x operations.Record) bool { return x.Digest == digest })
			st.records = append(st.records, operations.Record{Digest: digest, Kind: "distribution", Signer: sig.id})
			slices.SortFunc(st.records, func(a, b operations.Record) int { return strings.Compare(a.Digest, b.Digest) })
			st.current, st.image = digest, repository(ref)+"@"+digestOf(ref)
			return nil
		})
		ch := operations.Change{Notes: notes}
		if err != nil {
			return ch, err
		}
		rec := filepath.Join(r.Home, "verified", strings.Replace(digest, ":", "-", 1))
		ch.Written = []string{rec, filepath.Join(r.Home, "verified", "current"), filepath.Join(r.Home, "image.yaml")}
		ch.Outcome, ch.Reason = operations.RestartRequired, operations.ReasonImage
		return ch, nil
	})
}

// newID returns a key id: the base64 of 32 random bytes, as a real id is of the
// SHA-256 of a key.
func newID() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func (s served) Render(ctx context.Context, r operations.RenderRequest) (launch.Rendered, error) {
	return do(s, "Render", func() (launch.Rendered, error) { return s.f.render(ctx, r) })
}

// render answers the Rendered of the config for the profile of r, the dumps of r only.
func (f *Fake) render(ctx context.Context, r operations.RenderRequest) (launch.Rendered, error) {
	if r.Home != "" {
		if err := homeOf(r.Home); err != nil {
			return launch.Rendered{}, err
		}
	}
	if err := operations.ProfileName(r.Profile); err != nil {
		return launch.Rendered{}, err
	}
	out := f.cfg.Rendered[r.Profile]
	if r.Home != "" {
		f.mu.Lock()
		l := f.home(r.Home).state.layers[r.Profile]
		f.mu.Unlock()
		if len(f.cfg.SettingPlugins) != 0 || len(l.configs) != 0 {
			if slices.Contains(r.Aside, "profiles/"+r.Profile+"/aiops.patch.yml") {
				l = layer{}
			}
			patches := r.RenderRequest.Patches
			if len(r.Caller.Patches) != 0 {
				patches = r.Caller.Patches
			}
			out = f.settingsRender(operations.SiteRequest{Home: r.Home, Profile: r.Profile, Caller: operations.Caller{
				Patches: patches, Trust: cmp.Or(r.RenderRequest.Trust, r.Caller.Trust),
			}}, l)
		}
	}
	if out.Dumps != nil {
		dumps := map[string]string{}
		for _, d := range r.Dumps {
			dumps[d] = out.Dumps[d]
		}
		out.Dumps = dumps
	}
	return out, ctx.Err()
}

func (s served) VerifyProfile(ctx context.Context, r operations.RenderRequest) (launch.Rendered, error) {
	return do(s, "VerifyProfile", func() (launch.Rendered, error) {
		r.Profile, r.Dumps = cmp.Or(r.Profile, "cli"), nil
		return s.f.render(ctx, r)
	})
}

func (s served) InitProfile(ctx context.Context, r operations.ProfileRequest) (operations.Change, error) {
	return do(s, "InitProfile", func() (operations.Change, error) {
		if err := cmp.Or(homeOf(r.Home), operations.ProfileName(r.Profile)); err != nil {
			return operations.Change{}, err
		}
		rel := "profiles/" + r.Profile + "/profile.yaml"
		if _, ok := s.f.cfg.Shipped[rel]; !ok {
			return operations.Change{}, refused("no shipped profile %s", r.Profile)
		}
		var copied bool
		notes, err := s.f.write(ctx, r.Home, func(st *state) error {
			var err error
			copied, err = s.f.copyProfile(st, r.Profile)
			return err
		})
		ch := operations.Change{Notes: notes}
		switch {
		case err != nil:
			return ch, err
		case !copied:
			ch.Notes = append(ch.Notes, "the home holds "+rel+", which is kept")
			return ch, nil
		}
		ch.Written = []string{filepath.Join(r.Home, filepath.FromSlash(rel))}
		ch.Notes = append(ch.Notes, "copied the shipped profile "+r.Profile+" to "+rel)
		ch.Outcome = operations.NotRunning
		if s.f.cfg.Running {
			ch.Outcome, ch.Reason = operations.RestartRequired, operations.ReasonNotSubmitted
		}
		return ch, nil
	})
}

// SanitizeProfile sets aside each layer file that a compose diagnostic of the
// Rendered of the config names, the profile layer and the site layer; the fake holds
// no file, so it reports the paths it would write.
func (s served) SanitizeProfile(ctx context.Context, r operations.ProfileRequest) (operations.Change, error) {
	return do(s, "SanitizeProfile", func() (operations.Change, error) {
		if err := homeOf(r.Home); err != nil {
			return operations.Change{}, err
		}
		p := cmp.Or(r.Profile, "cli")
		if err := operations.ProfileName(p); err != nil {
			return operations.Change{}, err
		}
		layers := []string{"profiles/" + p + "/aiops.patch.yml", "aiops.patch.yml"}
		var written []string
		notes, err := s.f.write(ctx, r.Home, func(*state) error {
			for _, d := range s.f.cfg.Rendered[p].Diagnostics {
				if !d.Warning && d.Check == "compose" && slices.Contains(layers, d.File) {
					f := filepath.Join(r.Home, filepath.FromSlash(d.File))
					written = append(written, f+".bak", f)
				}
			}
			return nil
		})
		ch := operations.Change{Notes: notes, Written: written}
		if err != nil {
			return operations.Change{Notes: notes}, err
		}
		if len(written) == 0 {
			ch.Notes = append(ch.Notes, "no layer file of the home stops the composition of "+p)
			return operations.Change{Notes: ch.Notes}, nil
		}
		ch.Outcome = operations.NotRunning
		if s.f.cfg.Running {
			ch.Outcome, ch.Reason = operations.RestartRequired, operations.ReasonNotSubmitted
		}
		return ch, nil
	})
}
