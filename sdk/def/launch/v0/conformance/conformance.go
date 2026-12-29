// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the launch definition: what every provider of
// the launch keys, the launcher, and the fake must do (07-c4-plugin-sdk.md §8.2, T2
// "every provider and the fake behave the same"). The obligations half holds a
// launcher to the services as the setup describes the process, the two keys of 0.3
// among them (suite revision 3): an entry of the gate is made only of a kept file that
// reads, and the recheck runs the availability check of sidecars again; and, from 0.4
// (suite revision 4), it takes the instances held after a report; from 0.5 (suite
// revision 5) the parts of 0.5 that reach a container runtime, and Suite of the runtime
// remote, answer ErrNotCarried where it carries no Tools. The guard half
// holds it to what it refuses, its release and its method sets: Commit and
// RequiredOf refuse a composition it did not compose; after the launcher's release
// the consumer it served is released, a read of any of the six keys fails with
// kernel.ErrInactive, and so does every method with an error result of the
// profileContext and the recheck kept from before, Reported among them (07-c4-plugin-sdk.md:518), while an exit request
// still returns at once; no provided value has a method outside its interface. Each
// obligation has an id, the first word of its case's name. The package imports the
// standard library, sdk/kernel and definitions only.
package conformance

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Setup is the process a launcher is to describe.
type Setup struct {
	Profile, Role string
	Args          []string
	Flags         map[string]string
	// Env is the environment of the process, which Cmdline.Environ lists as the launcher
	// of aiopsctl does.
	Env map[string]string
	// Stdin, Stdout and Stderr are the streams of the process and Dir its working
	// directory.
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Dir            string
	// Switches names the kill switches that are on.
	Switches []string
	// Consumer is the plugin that needs the eight keys. The launcher lists it in its
	// catalog and admits it as a consumer of profileContext, appExit, remoteHandshake and
	// sidecarsRecheck, which are consumer-bound.
	Consumer kernel.Plugin
	// Module and Schema are what moduleTable and moduleSchemas answer for the
	// consumer's entry with no origin, and DurableKey is the key it provides for
	// drained and availabilityRecheck (added at 0.7).
	Module launch.ModuleInfo
	Schema launch.Schema
	// Sidecars is the key that the recheck notifies, sidecars.Key, which the launcher's
	// key table holds as a module table that holds a provider of sidecars has it.
	Sidecars kernel.AnyKey
	// The launcher carries no Tools, as in aiops.
}

// Mount starts a launcher that provides the six keys as s says, and returns, once the
// launcher has booted, the root on which the suite mounts s.Consumer and the function
// that releases the launcher, which for a launcher is the stop of the process.
// A bundle inserts the consumer row, the profile patch sets its config, and the
// layer 4 file conformance.patch.yml enables it.
type Mount func(t *testing.T, s Setup) (root *kernel.Root, release func())

const (
	refName   = launch.EnvPrefix + "CONFORMANCE"
	otherName = "CONFORMANCE_OTHER" // set, but without the prefix
)

func setup(consumer kernel.Plugin) Setup {
	module := launch.ModuleInfo{ID: consumer.ID, Scope: consumer.ID, Provides: []string{DurableKey.Name(), PlainKey.Name()},
		Durable: launch.Durable{Entries: []any{map[string]any{"kind": "kv"}}, Catalog: "catalog"}}
	endpoint := fstest.MapFS{"0001_expand.sql": &fstest.MapFile{Data: []byte("SELECT 1")}}
	return Setup{
		Profile: "conformance", Role: "api",
		Args:     []string{"--profile", "conformance", "--role", "api"},
		Flags:    map[string]string{"profile": "conformance", "role": "api"},
		Env:      map[string]string{refName: "ref-value", otherName: "other-value"},
		Switches: []string{launch.AgentsPaused},
		Consumer: consumer,
		Module:   module,
		Schema:   launch.Schema{Migrations: endpoint, Migrator: "migrator"},
		Stdin:    strings.NewReader("conformance input"),
		Stdout:   &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		Dir:      "/conformance/dir",
		Sidecars: sidecars.Key,
	}
}

// DurableKey is the durable-class key that the suite's consumer provides, and PlainKey one
// of no durable-class definition that it provides too: a launcher under the suite serves
// a definition with DurableKey as durable, and none with PlainKey.
var (
	DurableKey = kernel.NewKey[struct{}]("conformanceDurable", 0)
	PlainKey   = kernel.NewKey[struct{}]("conformancePlain", 0)
)

var keys = []kernel.AnyKey{launch.ProfileContextKey, launch.CatalogKey, launch.CmdlineKey, launch.ReadyKey,
	launch.KillSwitchesKey, launch.AppExitKey, launch.RemoteHandshakeKey, launch.SidecarsRecheckKey,
	launch.ModuleTableKey, launch.ModuleSchemasKey, launch.DrainedKey, launch.AvailabilityRecheckKey, launch.LogTapKey}

// ManifestDir is the directory where the suite keeps plugin.yaml, ManifestText;
// ManifestJSON is the form of its reading that the toolbox's ReadManifest answers
// (G4-D43): the keys as plugin.yaml names them, an absent optional field left out, the
// sets as read and configSchema as parsed; and ManifestRead is the summary of those
// fields.
const (
	ManifestDir  = "/conformance/manifest"
	ManifestText = `manifestVersion: "1.0"
id: acme/conformance
version: 0.1.0
title: Conformance
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [inproc]
uses: []
provides: []
registers: []
hooks: []
configSchema: {}
durable: []
requires: {pluginApi: "0.1", definitions: {echoers: ["0.2"]}}
`
	ManifestJSON = `{"configSchema":{},"durable":[],"hooks":[],"id":"acme/conformance","license":"Apache-2.0","manifestVersion":"1.0","provides":[],"publisher":{"id":"acme"},"registers":[],"requires":{"definitions":{"echoers":["0.2"]},"pluginApi":"0.1"},"runtimes":["inproc"],"scope":["process"],"stability":"experimental","title":"Conformance","uses":[],"version":"0.1.0"}`
)

var ManifestRead = launch.ManifestSummary{ID: "acme/conformance", Version: "0.1.0", Runtimes: []string{"inproc"},
	Definitions: map[string][]string{"echoers": {"0.2"}}, Manifest: []byte(ManifestJSON)}

// Run runs the suite, each case on a launcher of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "launch", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "launch.O1 profileContext names the process", func(t *testing.T) {
			u := use(t, mount)
			if p, r := u.pc.Profile(), u.pc.Role(); p != u.s.Profile || r != u.s.Role {
				t.Errorf("Profile, Role = %q, %q; want %q, %q", p, r, u.s.Profile, u.s.Role)
			}
		})

		rec.Run(t, "launch.O2 a composed candidate is admitted, planned and committed", func(t *testing.T) {
			pc, ctx := use(t, mount).pc, t.Context()
			c, err := pc.Compose(ctx)
			if err != nil {
				t.Fatalf("Compose = %v", err)
			}
			if _, err := pc.Admit(ctx, c); err != nil {
				t.Errorf("Admit = %v", err)
			}
			if _, err := pc.Plan(ctx, pc.Committed(), c); err != nil {
				t.Errorf("Plan = %v", err)
			}
			if _, err := pc.Signed(c); err != nil {
				t.Errorf("Signed of a candidate = %v", err)
			}
			if err := pc.Commit(c); err != nil {
				t.Fatalf("Commit = %v", err)
			}
			if got := pc.Committed().Digest; got != c.Digest {
				t.Errorf("Committed after Commit has the digest %x, want %x", got[:6], c.Digest[:6])
			}
			req, err := pc.RequiredOf(c)
			if have := pc.Required(); err != nil || !slices.Equal(req.Rows, have.Rows) || !slices.Equal(req.Keys, have.Keys) {
				t.Errorf("RequiredOf(committed) = %+v, %v; Required = %+v", req, err, have)
			}
		})

		rec.Run(t, "launch.O3 the catalog lists its entries and the keys they name", func(t *testing.T) {
			u := use(t, mount)
			es := u.cat.Entries()
			if !slices.IsSortedFunc(es, func(a, b launch.CatalogEntry) int { return strings.Compare(a.ID, b.ID) }) {
				t.Errorf("Entries are not sorted by id: %+v", es)
			}
			names := []string{}
			for _, k := range keys {
				names = append(names, k.Name())
			}
			for _, e := range es {
				if got, ok := u.cat.Lookup(e.ID); !ok || got.ID != e.ID {
					t.Errorf("Lookup(%s) = %+v, %v", e.ID, got, ok)
				}
				names = append(names, slices.Concat(e.Provides, e.Needs)...)
			}
			if _, ok := u.cat.Lookup(u.s.Consumer.ID); !ok {
				t.Errorf("Lookup of the consumer %s found nothing", u.s.Consumer.ID)
			}
			if e, ok := u.cat.Lookup("conformance/none"); ok {
				t.Errorf("Lookup of an unknown id = %+v", e)
			}
			if got := u.cat.Signer("conformance/none"); got != "" {
				t.Errorf("Signer of an id that no artifact has = %q", got)
			}
			for i, x := range u.cat.Content() {
				if _, rows := x.Files["bundle.yaml"]; x.Owner == "" || i > 0 && u.cat.Content()[i-1].Owner >= x.Owner || rows || (x.Err == nil) == (len(x.Files) == 0) {
					t.Errorf("Content has %q with %d files and the error %v; want the owners in order, each with its files but bundle.yaml or an error", x.Owner, len(x.Files), x.Err)
				}
			}
			for _, n := range names {
				if k, ok := u.cat.Key(n); !ok || k.Name() != n {
					t.Errorf("Key(%s) = %v, %v", n, k, ok)
				}
			}
			if k, ok := u.cat.Key("conformanceNone"); ok {
				t.Errorf("Key of an unknown name = %v", k)
			}
		})

		rec.Run(t, "launch.O4 cmdline serves argv, flags and only prefixed environment names", func(t *testing.T) {
			u := use(t, mount)
			args := u.cl.Args()
			if !slices.Equal(args, u.s.Args) {
				t.Errorf("Args = %q, want %q", args, u.s.Args)
			}
			args[0] = "changed"
			if again := u.cl.Args(); !slices.Equal(again, u.s.Args) {
				t.Errorf("Args after the caller changed what it got = %q", again)
			}
			for n, v := range u.s.Flags {
				if got, ok := u.cl.Flag(n); !ok || got != v {
					t.Errorf("Flag(%s) = %q, %v; want %q", n, got, ok, v)
				}
			}
			if got, ok := u.cl.Flag("conformance-none"); ok {
				t.Errorf("Flag of an unknown name = %q", got)
			}
			if got, ok := u.cl.Env(refName); !ok || got != u.s.Env[refName] {
				t.Errorf("Env(%s) = %q, %v; want %q", refName, got, ok, u.s.Env[refName])
			}
			for _, n := range []string{otherName, launch.EnvPrefix + "CONFORMANCE_NONE"} {
				if got, ok := u.cl.Env(n); ok {
					t.Errorf("Env(%s) = %q, want it not set", n, got)
				}
			}
		})

		rec.Run(t, "launch.O5 the ready latch follows Set and Drop", func(t *testing.T) {
			rd := use(t, mount).rd
			for _, step := range []struct {
				do   func()
				want bool
			}{{func() {}, false}, {rd.Set, true}, {rd.Set, true}, {rd.Drop, false}} {
				step.do()
				if got := rd.IsReady(); got != step.want {
					t.Fatalf("IsReady = %v, want %v", got, step.want)
				}
			}
		})

		rec.Run(t, "launch.O6 the kill switches are the setup's", func(t *testing.T) {
			ks := use(t, mount).ks
			for name, want := range map[string]bool{launch.AgentsPaused: true, launch.TelemetryDisabled: false, "conformance-none": false} {
				if got := ks.On(name); got != want {
					t.Errorf("On(%s) = %v, want %v", name, got, want)
				}
			}
		})

		rec.Run(t, "launch.O7 an exit request returns at once", func(t *testing.T) {
			ex := use(t, mount).ex
			ex.RequestExit(launch.ExitRequest{Reason: launch.ExitGaveUp, Detail: "conformance"})
			ex.RequestExit(launch.ExitRequest{Reason: launch.ExitDisposeLeak, Detail: "conformance"})
			ex.RequestExit(launch.ExitRequest{Reason: launch.ExitCommand, Detail: "conformance", Code: 1})
		})

		rec.Run(t, "launch.O8 cmdline serves the streams, the working directory and the environment", func(t *testing.T) {
			u := use(t, mount)
			if r := u.cl.Stdin(); r == nil {
				t.Error("Stdin = nil")
			} else if in, err := io.ReadAll(r); err != nil || string(in) != "conformance input" {
				t.Errorf("Stdin reads %q, %v; want the setup's input", in, err)
			}
			for name, w := range map[string]struct {
				got  io.Writer
				want io.Writer
			}{"Stdout": {u.cl.Stdout(), u.s.Stdout}, "Stderr": {u.cl.Stderr(), u.s.Stderr}} {
				if w.got == nil {
					t.Errorf("%s = nil", name)
					continue
				}
				if _, err := io.WriteString(w.got, name+" line"); err != nil {
					t.Errorf("a write to %s = %v", name, err)
				}
				if got := w.want.(*bytes.Buffer).String(); got != name+" line" {
					t.Errorf("the setup's %s holds %q after a write to %s", name, got, name)
				}
			}
			if d := u.cl.Dir(); d != u.s.Dir {
				t.Errorf("Dir = %q, want %q", d, u.s.Dir)
			}
			var want []string
			for n, v := range u.s.Env {
				want = append(want, n+"="+v)
			}
			got := u.cl.Environ()
			slices.Sort(want)
			if slices.Sort(got); !slices.Equal(got, want) {
				t.Errorf("Environ = %q, want %q", got, want)
			}
		})

		rec.Run(t, "launch.O10 the parts of Tools answer ErrNotCarried where the launcher carries none", func(t *testing.T) {
			tb, ctx := toolbox(t, use(t, mount).pc), t.Context()
			_, errBuild := tb.Build(ctx, launch.BuildRequest{})
			_, errGenerate := tb.Generate(ctx, launch.GenerateRequest{})
			_, errVet := tb.Vet(ctx, "/conformance")
			_, errSuite := tb.Suite(ctx, launch.SuiteRequest{})
			_, errTemplate := tb.Template(ctx, launch.TemplateRequest{})
			_, errScenario := tb.Scenario(ctx, launch.ScenarioRequest{})
			_, errDeny := tb.DenyList(ctx)
			for name, err := range map[string]error{"Build": errBuild, "Generate": errGenerate, "Vet": errVet,
				"Suite": errSuite, "Template": errTemplate, "Scenario": errScenario, "DenyList": errDeny} {
				if !errors.Is(err, launch.ErrNotCarried) {
					t.Errorf("%s = %v, want ErrNotCarried", name, err)
				}
			}
		})

		rec.Run(t, "launch.O11 remoteHandshake makes no entry of a kept file that does not read", func(t *testing.T) {
			if e, err := use(t, mount).hs.Entry([]byte("manifestVersion: [")); err == nil || e != nil {
				t.Errorf("Entry of a kept file that does not read = %v, %v; want no entry and an error", e, err)
			}
		})

		rec.Run(t, "launch.O12 sidecarsRecheck runs the availability check of sidecars again", func(t *testing.T) {
			u := use(t, mount)
			var checks atomic.Int32
			deftest.Active(t, u.root.Plugin(deftest.Plugin("conformance/sidecars", nil, []kernel.AnyKey{sidecars.Key}, nil, func(c *kernel.Context) error {
				return sidecars.Key.Provide(c, noSidecars{}, kernel.Available(func(*kernel.Context) bool { checks.Add(1); return true }))
			}), nil))
			deftest.Consume(t, u.root, sidecars.Key)
			before := checks.Load()
			if err := u.rc.Recheck(); err != nil {
				t.Fatalf("Recheck = %v", err)
			}
			if err := u.root.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if after := checks.Load(); after <= before {
				t.Errorf("the availability check of sidecars ran %d times before Recheck and %d after; want more", before, after)
			}
		})

		rec.Run(t, "launch.O13 sidecarsRecheck takes the instances held after a report", func(t *testing.T) {
			u := use(t, mount)
			for _, held := range []map[string]time.Time{{"conformance/held": time.Unix(1_800_000_000, 0)}, {}} {
				if err := u.rc.Reported(held); err != nil {
					t.Errorf("Reported(%v) = %v, want nil", held, err)
				}
			}
		})

		rec.Run(t, "launch.O14 the parts that reach a container runtime answer ErrNotCarried where the launcher carries none", func(t *testing.T) {
			tb, ctx := toolbox(t, use(t, mount).pc), t.Context()
			_, errUnit := tb.Unit(ctx, launch.UnitRequest{Home: "/conformance/home", ID: "conformance/x", Action: "state"})
			_, errImage := tb.Image(ctx, launch.ImageRequest{Dir: "/conformance/plugin", Out: "/conformance/out"})
			_, errBoot := tb.Boot(ctx, launch.BootRequest{Action: "state", Home: "/conformance/home"})
			_, errSuite := tb.Suite(ctx, launch.SuiteRequest{Dir: "/conformance/plugin", Runtime: "remote"})
			_, errStore := tb.Store(ctx, launch.StoreRequest{Action: "clean"})
			_, errObjects := tb.Store(ctx, launch.StoreRequest{Action: "clean", Engine: launch.StoreObject})
			for name, err := range map[string]error{"Unit": errUnit, "Image": errImage, "Boot": errBoot, "Store": errStore, "Store of the object store": errObjects, "Suite of the runtime remote": errSuite} {
				if !errors.Is(err, launch.ErrNotCarried) {
					t.Errorf("%s = %v, want ErrNotCarried", name, err)
				}
			}
		})

		rec.Run(t, "launch.O15 the toolbox's ReadManifest hands out the manifest as read", func(t *testing.T) {
			sum, ds, err := toolbox(t, use(t, mount).pc).ReadManifest(t.Context(), launch.ManifestRequest{Dir: ManifestDir})
			if err != nil || len(ds) != 0 || sum.ID != ManifestRead.ID || sum.Version != ManifestRead.Version ||
				!slices.Equal(sum.Runtimes, ManifestRead.Runtimes) || !slices.Equal(sum.Provides, ManifestRead.Provides) ||
				!slices.Equal(sum.Registers, ManifestRead.Registers) || !maps.EqualFunc(sum.Definitions, ManifestRead.Definitions, slices.Equal) ||
				sum.Entrypoint != ManifestRead.Entrypoint || string(sum.Manifest) != string(ManifestJSON) {
				t.Errorf("ReadManifest = %+v, %+v, %v; want the manifest as read, %s", sum, ds, err, ManifestJSON)
			}
		})

		rec.Run(t, "launch.O16 moduleTable maps an entry and an origin to the row's module", func(t *testing.T) {
			u := use(t, mount)
			entry, ok := kernel.EntryOf(u.c)
			if !ok {
				t.Fatal("EntryOf = no entry")
			}
			m, ok := u.mt.Lookup(entry, "")
			if !ok || m.ID != u.s.Module.ID || m.Scope != u.s.Module.Scope || !slices.Equal(m.Provides, u.s.Module.Provides) ||
				!reflect.DeepEqual(m.Durable.Entries, u.s.Module.Durable.Entries) || m.Durable.Catalog != u.s.Module.Durable.Catalog ||
				m.Durable.Migrations != nil || m.Durable.Migrator != nil {
				t.Errorf("Lookup(entry, \"\") = %+v, %v; want %+v", m, ok, u.s.Module)
			}
			if _, ok := u.mt.Lookup(kernel.Entry{}, ""); ok {
				t.Error("Lookup of the zero entry found a module")
			}
			if m, ok := u.mt.Lookup(entry, "acme/pack"); !ok || m.Scope != "acme/pack" {
				t.Errorf("Lookup(entry, origin) = %+v, %v; want the artifact scope", m, ok)
			}
			ms := u.mt.Modules()
			if !slices.IsSortedFunc(ms, func(a, b launch.ModuleInfo) int { return cmp.Compare(a.ID, b.ID) }) {
				t.Errorf("Modules is not sorted by id: %+v", ms)
			}
			i := slices.IndexFunc(ms, func(m launch.ModuleInfo) bool { return m.ID == u.s.Module.ID })
			if i < 0 || ms[i].Scope != "" || !slices.Equal(ms[i].Provides, u.s.Module.Provides) ||
				!reflect.DeepEqual(ms[i].Durable.Entries, u.s.Module.Durable.Entries) || ms[i].Durable.Migrations != nil || ms[i].Durable.Migrator != nil {
				t.Errorf("Modules = %+v; want it to hold %+v with no scope, migrations or migrator", ms, u.s.Module)
			}
		})

		rec.Run(t, "launch.O17 moduleSchemas serves the migrations and migrator of a module", func(t *testing.T) {
			u := use(t, mount)
			entry, _ := kernel.EntryOf(u.c)
			s, ok := u.ms.Lookup(entry, "")
			if !ok || !reflect.DeepEqual(s.Migrations, u.s.Schema.Migrations) || !reflect.DeepEqual(s.Migrator, u.s.Schema.Migrator) {
				t.Errorf("Lookup = %+v, %v; want %+v", s, ok, u.s.Schema)
			}
			if _, ok := u.ms.Lookup(kernel.Entry{}, ""); ok {
				t.Error("Lookup of the zero entry found a schema")
			}
			mounted := u.ms.Mounted()
			if ref, ok := mounted["consumer"]; !ok || ref.Entry != entry || ref.Origin != "" {
				t.Error("mounted consumer must carry its registered entry and no artifact origin")
			}
			delete(mounted, "consumer")
			if _, ok := u.ms.Mounted()["consumer"]; !ok {
				t.Error("caller changed the mounted module index")
			}
			why := map[string]string{"consumer": "no schema"}
			if err := u.ms.Waits(why); err != nil {
				t.Errorf("Waits = %v", err)
			}
			why["other"] = "changed after the call"
			if got := u.pc.Waits(); !maps.Equal(got, map[string]string{"consumer": "no schema"}) {
				t.Errorf("profileContext.Waits = %v after moduleSchemas.Waits", got)
			}
			if err := u.ms.Waits(nil); err != nil || len(u.pc.Waits()) != 0 {
				t.Errorf("Waits of nothing = %v and leaves %v", err, u.pc.Waits())
			}
		})

		rec.Run(t, "launch.O18 drained registers Drained for a key the provider holds", func(t *testing.T) {
			u := use(t, mount)
			fn := func(context.Context) (bool, error) { return true, nil }
			if got := u.dr.Inventory(); len(got) != 0 {
				t.Errorf("Inventory before Register = %v", got)
			}
			if err := u.dr.Register(u.c, DurableKey, fn); err != nil {
				t.Fatalf("Register(DurableKey) = %v", err)
			}
			if got := u.dr.Inventory(); !slices.Equal(got, []string{DurableKey.Name()}) {
				t.Errorf("Inventory after Register = %v, want %q", got, DurableKey.Name())
			}
			if err := u.dr.Register(u.c.Extend(), DurableKey, fn); err == nil {
				t.Error("a second Register of one key by one provider = nil")
			}
			if err := u.dr.Register(u.c, launch.CatalogKey, fn); err == nil {
				t.Error("Register of a key the consumer does not provide = nil")
			}
			if err := u.dr.Register(u.c, PlainKey, fn); err == nil || !strings.Contains(err.Error(), PlainKey.Name()) {
				t.Errorf("Register of a key of no durable class = %v, want a refusal that names it", err)
			}
		})

		rec.Run(t, "launch.O19 availabilityRecheck runs the check of a key the provider holds", func(t *testing.T) {
			u := use(t, mount)
			before := u.checks.Load()
			if err := u.ar.Recheck(DurableKey); err != nil {
				t.Fatalf("Recheck(DurableKey) = %v", err)
			}
			if err := u.root.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if after := u.checks.Load(); after <= before {
				t.Errorf("the availability check ran %d times before Recheck and %d after; want more", before, after)
			}
			if err := u.ar.Recheck(launch.CatalogKey); err == nil {
				t.Error("Recheck of a key the consumer does not provide = nil")
			}
			if err := errors.Join(u.ar.Withheld(map[string]string{"acme/one": "no role"}), u.ar.Withheld(nil)); err != nil {
				t.Errorf("Withheld = %v", err)
			}
		})

		rec.Run(t, "launch.O20 a generation that replaces no durable provider is no swap", func(t *testing.T) {
			pc := use(t, mount).pc
			end, err := pc.BeginSwap(t.Context(), pc.Committed(), pc.Committed())
			if err != nil {
				t.Fatalf("BeginSwap = %v", err)
			}
			if err := end(true); err != nil {
				t.Errorf("end = %v", err)
			}
		})

		rec.Run(t, "launch.O21 the parts of agent render and agent check answer ErrNotCarried where the launcher carries none", func(t *testing.T) {
			tb, ctx := toolbox(t, use(t, mount).pc), t.Context()
			_, errAgent := tb.Agent(ctx, launch.AgentRequest{Binary: "/conformance/agent", Version: "1.0", Configs: []string{""}})
			errRun := tb.Run(ctx, launch.RunRequest{Profile: "conformance", Use: func(context.Context, *kernel.Context) error {
				t.Error("Run calls Use")
				return nil
			}})
			for name, err := range map[string]error{"Agent": errAgent, "Run": errRun} {
				if !errors.Is(err, launch.ErrNotCarried) {
					t.Errorf("%s = %v, want ErrNotCarried", name, err)
				}
			}
		})

		rec.Run(t, "launch.O22 logTap passes the records of the logger on while the fiber lives", func(t *testing.T) {
			u := use(t, mount)
			log, first := u.log.With("a", 1).WithGroup("g"), &lines{}
			log.Warn("before")
			attach := func(to *lines) *kernel.Fiber {
				return u.c.When([]kernel.Dep{kernel.NeedKey(DurableKey)}, func(c *kernel.Context) error { return u.lt.Attach(c, slog.NewTextHandler(to, nil)) })
			}
			holder := attach(first)
			deftest.Active(t, holder)
			log.Warn("during", "b", 2)
			log.Debug("under the level of the launcher")
			if err := deftest.Failure(t, attach(first)); err == nil {
				t.Error("a second Attach = nil")
			}
			deftest.Dispose(t, u.root, holder)
			log.Warn("after")
			second := &lines{}
			deftest.Active(t, attach(second))
			log.Warn("again")
			want := " level=WARN msg=during plugin=" + u.s.Consumer.ID + " a=1 g.b=2\n"
			if got := first.of("plugin=" + u.s.Consumer.ID); len(got) != 1 || !strings.HasSuffix(got[0], want) {
				t.Errorf("the first handler got %q; want one line that ends in %q", got, want)
			}
			if got := second.of("plugin=" + u.s.Consumer.ID); len(got) != 1 || !strings.Contains(got[0], "msg=again") {
				t.Errorf("the handler attached after it got %q", got)
			}
		})

		rec.Run(t, "launch.O23 a composed row names the layers that set its switch and config", func(t *testing.T) {
			u := use(t, mount)
			c, err := u.pc.Compose(t.Context())
			if err != nil {
				t.Fatalf("Compose = %v", err)
			}
			i := slices.IndexFunc(c.Rows, func(r launch.Row) bool { return r.ID == "consumer" })
			if i < 0 {
				t.Fatal("Compose did not return the consumer row")
			}
			r := c.Rows[i]
			enabledBy := launch.Layer{Number: 4, Source: "patch:conformance.patch.yml", File: "conformance.patch.yml"}
			configBy := launch.Layer{Number: 2, Source: "profile:" + u.s.Profile, File: "profiles/" + u.s.Profile + "/aiops.patch.yml"}
			if r.EnabledBy != enabledBy || r.ConfigBy != configBy {
				t.Errorf("EnabledBy, ConfigBy = %+v, %+v; want %+v, %+v", r.EnabledBy, r.ConfigBy, enabledBy, configBy)
			}
		})

		rec.Run(t, "launch.O9 Booted is closed once the launcher has booted", func(t *testing.T) {
			rd := use(t, mount).rd
			select {
			case <-rd.Booted():
			default:
				t.Error("Booted is not closed once Mount returned")
			}
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "launch.G1 a composition the launcher did not compose is refused", func(t *testing.T) {
			pc := use(t, mount).pc
			before := pc.Committed().Digest
			foreign := launch.Composition{Rows: []launch.Row{{ID: "foreign", Plugin: "conformance/none", Enabled: true}}, Digest: launch.Digest{0xc0, 0xff, 0xee}}
			if err := pc.Commit(foreign); err == nil {
				t.Error("Commit of a foreign composition = nil")
			}
			if got := pc.Committed().Digest; got != before {
				t.Errorf("a refused Commit changed the committed digest to %x", got[:6])
			}
			if _, err := pc.RequiredOf(foreign); err == nil {
				t.Error("RequiredOf of a foreign composition = nil")
			}
		})

		rec.Run(t, "launch.G2 after release the keys fail with ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			ctx := t.Context()
			c, err := u.pc.Compose(ctx)
			if err != nil {
				t.Fatalf("Compose = %v", err)
			}
			u.release()
			// The values kept from before the release refuse every call that can.
			if u.ms.Mounted() != nil {
				t.Error("moduleSchemas returned identities after release")
			}
			if err := u.ms.Waits(nil); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Waits after release = %v, want ErrInactive", err)
			}
			_, errCompose := u.pc.Compose(ctx)
			_, errAdmit := u.pc.Admit(ctx, c)
			_, errPlan := u.pc.Plan(ctx, c, c)
			_, errSwap := u.pc.BeginSwap(ctx, c, c)
			errCommit := u.pc.Commit(c)
			_, errRequired := u.pc.RequiredOf(c)
			for name, err := range map[string]error{"Compose": errCompose, "Admit": errAdmit, "Plan": errPlan,
				"BeginSwap": errSwap, "Commit": errCommit, "RequiredOf": errRequired} {
				if !errors.Is(err, kernel.ErrInactive) {
					t.Errorf("%s after release = %v, want ErrInactive", name, err)
				}
			}
			u.ex.RequestExit(launch.ExitRequest{Reason: launch.ExitGaveUp, Detail: "after release"}) // returns at once
			if err := u.rc.Recheck(); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Recheck after release = %v, want ErrInactive", err)
			}
			if err := u.rc.Reported(map[string]time.Time{}); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Reported after release = %v, want ErrInactive", err)
			}
			for _, read := range []func(){
				func() { launch.ProfileContextKey.Of(u.c) }, func() { launch.CatalogKey.Of(u.c) },
				func() { launch.CmdlineKey.Of(u.c) }, func() { launch.ReadyKey.Of(u.c) },
				func() { launch.KillSwitchesKey.Of(u.c) }, func() { launch.AppExitKey.Of(u.c) },
				func() { launch.RemoteHandshakeKey.Of(u.c) }, func() { launch.SidecarsRecheckKey.Of(u.c) },
				func() { launch.ModuleTableKey.Of(u.c) }, func() { launch.ModuleSchemasKey.Of(u.c) },
				func() { launch.DrainedKey.Of(u.c) }, func() { launch.AvailabilityRecheckKey.Of(u.c) },
				func() { launch.LogTapKey.Of(u.c) },
			} {
				if err := deftest.ReadError(read); !errors.Is(err, kernel.ErrInactive) {
					t.Errorf("a read of a launch key after release = %v, want ErrInactive", err)
				}
			}
		})

		rec.Run(t, "launch.G3 no side door", func(t *testing.T) {
			u := use(t, mount)
			for name, doors := range map[string][]string{
				"profileContext":      deftest.SideDoors[launch.ProfileContext](u.pc),
				"catalog":             deftest.SideDoors[launch.Catalog](u.cat),
				"cmdline":             deftest.SideDoors[launch.Cmdline](u.cl),
				"ready":               deftest.SideDoors[launch.Ready](u.rd),
				"killSwitches":        deftest.SideDoors[launch.KillSwitches](u.ks),
				"appExit":             deftest.SideDoors[launch.AppExit](u.ex),
				"remoteHandshake":     deftest.SideDoors[launch.RemoteHandshake](u.hs),
				"sidecarsRecheck":     deftest.SideDoors[launch.SidecarsRecheck](u.rc),
				"moduleTable":         deftest.SideDoors[launch.ModuleTable](u.mt),
				"moduleSchemas":       deftest.SideDoors[launch.ModuleSchemas](u.ms),
				"drained":             deftest.SideDoors[launch.Drained](u.dr),
				"availabilityRecheck": deftest.SideDoors[launch.AvailabilityRecheck](u.ar),
				"logTap":              deftest.SideDoors[launch.LogTap](u.lt),
			} {
				if len(doors) > 0 {
					t.Errorf("the value provided under %s has methods outside its interface: %v", name, doors)
				}
			}
			if doors := deftest.SideDoors[launch.Toolbox](toolbox(t, u.pc)); len(doors) > 0 {
				t.Errorf("the toolbox has methods outside its interface: %v", doors)
			}
		})
	})
}

// toolbox returns the launcher's toolbox, and fails the case when there is none.
func toolbox(t *testing.T, pc launch.ProfileContext) launch.Toolbox {
	t.Helper()
	tb := pc.Toolbox()
	if tb == nil {
		t.Fatal("Toolbox = nil")
	}
	return tb
}

// noSidecars is a value of sidecars.Sidecars that knows no instance.
type noSidecars struct{}

func (noSidecars) Endpoint(string) (sidecars.Endpoint, error) {
	return sidecars.Endpoint{}, sidecars.ErrNotReady
}
func (noSidecars) Report(string, string) {}

// lines keeps the lines that a text handler writes.
type lines struct {
	mu  sync.Mutex
	all []string
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = append(l.all, string(p))
	return len(p), nil
}

func (l *lines) of(text string) (out []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.all {
		if strings.Contains(s, text) {
			out = append(out, s)
		}
	}
	return out
}

// user is the consumer of the eight keys on a started launcher.
type user struct {
	s       Setup
	release func()
	root    *kernel.Root
	c       *kernel.Context
	pc      launch.ProfileContext
	cat     launch.Catalog
	cl      launch.Cmdline
	rd      launch.Ready
	ks      launch.KillSwitches
	ex      launch.AppExit
	hs      launch.RemoteHandshake
	rc      launch.SidecarsRecheck
	mt      launch.ModuleTable
	ms      launch.ModuleSchemas
	dr      launch.Drained
	ar      launch.AvailabilityRecheck
	lt      launch.LogTap
	log     *slog.Logger // of the consumer, as its plugin has it
	checks  atomic.Int32
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{}
	p := kernel.Plugin{ID: "conformance/launch-consumer", Provides: []kernel.AnyKey{DurableKey, PlainKey}, Apply: func(c *kernel.Context, _ any) error {
		u.c = c
		u.pc, u.cat, u.cl = launch.ProfileContextKey.Of(c), launch.CatalogKey.Of(c), launch.CmdlineKey.Of(c)
		u.rd, u.ks, u.ex = launch.ReadyKey.Of(c), launch.KillSwitchesKey.Of(c), launch.AppExitKey.Of(c)
		u.hs, u.rc = launch.RemoteHandshakeKey.Of(c), launch.SidecarsRecheckKey.Of(c)
		u.mt, u.ms = launch.ModuleTableKey.Of(c), launch.ModuleSchemasKey.Of(c)
		u.dr, u.ar, u.lt = launch.DrainedKey.Of(c), launch.AvailabilityRecheckKey.Of(c), launch.LogTapKey.Of(c)
		u.log = kernel.LoggerKey.Of(c).For(c)
		return DurableKey.Provide(c, struct{}{}, kernel.Available(func(*kernel.Context) bool { u.checks.Add(1); return true }))
	}}
	p.Inject = []kernel.Dep{kernel.Need(kernel.LoggerKey)}
	for _, k := range keys {
		p.Inject = append(p.Inject, kernel.NeedKey(k))
	}
	u.s = setup(kernel.Define(p))
	root, release := mount(t, u.s)
	u.root, u.release = root, release
	if u.c == nil {
		deftest.Active(t, root.Plugin(u.s.Consumer, nil))
	}
	deftest.Active(t, root.Plugin(deftest.Plugin("conformance/durable-user", []kernel.Dep{kernel.NeedKey(DurableKey)}, nil, nil,
		func(*kernel.Context) error { return nil }), nil))
	return u
}
