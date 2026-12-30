// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func review(t *testing.T, mount Mount) {
	answers := map[string]operations.Review{}
	u := use(t, mount, Setup{Reviews: answers})
	dir, pub := u.plugin(), u.key("author")
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
	out := filepath.Join(dir, "artifact")
	if _, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); err != nil {
		t.Fatal(err)
	}
	before := u.homeOf("dev")
	in, key := u.inspect(out), before.Signers[0].KeyID
	bare := operations.Review{ID: in.ID, Version: in.Version, Digest: in.Digest}
	trusted := bare
	trusted.Key, trusted.Pattern = key, "acme/*"
	trusted.Added = operations.Added{Title: "Acme connector for X", License: "Apache-2.0",
		Rows: []operations.AddedRow{{ID: Row, Plugin: "aiops/echoer", Settings: []string{"endpoint"}}}}
	bare.Stops = []operations.Stop{{Cause: operations.StopUntrusted, Reason: "no trusted key signed the pack"}}
	var files string
	if u.s.HomeFiles != nil {
		files = u.s.HomeFiles()
	}
	for _, signed := range []bool{false, true} {
		repo, answer := u.s.Registry+"/unsigned-pack", bare
		if signed {
			repo, answer = u.s.Registry+"/trusted-pack", trusted
			if _, err := u.ops.Sign(t.Context(), operations.SignRequest{Caller: u.caller(), Out: out, Key: private(pub)}); err != nil {
				t.Fatal(err)
			}
		}
		p, err := u.ops.Push(t.Context(), operations.PushRequest{Caller: u.caller(), Out: out, Registry: repo})
		if err != nil {
			t.Fatal(err)
		}
		answers[p.Spec] = answer
		q := operations.ReviewRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Spec: p.Spec}
		got, err := u.ops.Review(t.Context(), q)
		if err != nil || got.ID != in.ID || got.Version != in.Version || got.Digest != in.Digest || got.Key != answer.Key || got.Pattern != answer.Pattern {
			t.Fatalf("Review of a pack (signed: %v) = %+v, %v; want its identity, digest and trust", signed, got, err)
		}
		if signed {
			if len(got.Stops) != 0 || got.Added.Title != answer.Added.Title || got.Added.License != answer.Added.License ||
				len(got.Added.Rows) != 1 || got.Added.Rows[0].ID != Row || got.Added.Rows[0].Enabled || !slices.Equal(got.Added.Rows[0].Settings, []string{"endpoint"}) {
				t.Errorf("trusted Review = %+v; want publisher facts and the row off, with the name of its setting", got)
			}
		} else if !reflect.DeepEqual(got.Added, operations.Added{}) || len(got.Stops) != 1 || got.Stops[0].Cause != operations.StopUntrusted || got.Stops[0].Reason == "" {
			t.Errorf("unsigned Review = %+v; want no publisher facts and one untrusted stop", got)
		}
		data, err := json.Marshal(got)
		if err != nil || strings.Contains(string(data), "http://x.example.test") {
			t.Errorf("Review JSON exposes a config value or does not marshal: %v", err)
		}
	}
	missing := operations.ReviewRequest{Home: u.s.Home, Profile: "dev", Spec: "oci://" + u.s.Registry + "/not-offered:0.1.0"}
	if _, err := u.ops.Review(t.Context(), missing); !errors.Is(err, operations.ErrUnreachable) {
		t.Errorf("Review of an unoffered artifact: %v; want ErrUnreachable", err)
	}
	if !reflect.DeepEqual(u.homeOf("dev"), before) || u.s.HomeFiles != nil && u.s.HomeFiles() != files {
		t.Error("Review changed the home")
	}
}

func stagedInstall(t *testing.T, mount Mount) {
	for _, end := range []reload.Status{reload.Passed, reload.RolledBack} {
		u := use(t, mount, Setup{})
		spec := u.signedPack()
		digest, before := u.inspect(spec).Digest, u.homeOf("dev")
		q, _ := reloadfake.New()
		q.Next = &reload.Result{Status: reload.Running}
		r := operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Spec: spec, Digest: "sha256:" + strings.Repeat("0", 64)}
		r.Reload = q
		if _, err := u.ops.Install(t.Context(), r); !errors.Is(err, operations.ErrRefused) || len(q.Submissions()) != 0 || !reflect.DeepEqual(u.homeOf("dev"), before) {
			t.Fatalf("Install of a different digest = %v; want a refusal without a write or submission", err)
		}
		var stages []string
		r.Digest = digest
		r.Stage = func(s string) {
			stages = append(stages, s)
			switch s {
			case operations.StageWritten:
				if h := u.homeOf("dev"); len(h.Locked) != 1 || h.Locked[0].Digest != digest || len(q.Submissions()) != 0 {
					t.Error("written did not see the pinned artifact before submission")
				}
			case operations.StageRestored:
				if !reflect.DeepEqual(u.homeOf("dev"), before) {
					t.Error("restored did not see the home as it was")
				}
			}
		}
		r.Told = func(w wire.Result) {
			if !slices.Contains(stages, operations.StageSubmitted) {
				t.Error("the result arrived before the submitted stage")
			}
			q.Finish(w.ID, reload.Result{Status: end, Generation: 4})
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		ch, err := u.ops.Install(ctx, r)
		cancel()
		want := []string{operations.StageFetched, operations.StageVerified, operations.StageFits, operations.StageWritten, operations.StageSubmitted}
		passed := end == reload.Passed
		if !passed {
			want = append(want, operations.StageRestored)
		}
		if passed != (err == nil) || !passed && !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || ch.Result.Status != end ||
			!slices.Equal(stages, want) || len(q.Submissions()) != 1 || passed == reflect.DeepEqual(u.homeOf("dev"), before) {
			t.Errorf("Install ending %s = %+v, %v with stages %q; want stages %q and the home to change only on a pass", end, ch, err, stages, want)
		}
	}
}

func switchTogether(t *testing.T, mount Mount) {
	const audit, person = "connector-x:audit", "connector-x:person"
	dev := Rendered["dev"]
	dev.Composition.Rows = append(slices.Clone(dev.Composition.Rows),
		launch.Row{ID: audit, Plugin: "aiops/echoer", Origin: Artifact.ID},
		launch.Row{ID: person, Plugin: "aiops/person-source", Origin: Artifact.ID, Registers: []string{"identities"}})
	u := use(t, mount, Setup{Rendered: map[string]launch.Rendered{"dev": dev}, PatchRender: func(q launch.RenderRequest, d launch.Rendered) launch.Rendered {
		const layer = "profiles/dev/aiops.patch.yml"
		if q.Profile != "dev" || slices.Contains(q.Aside, layer) {
			return d
		}
		b, _ := os.ReadFile(filepath.Join(q.Home, layer))
		d.Composition.Rows = slices.Clone(d.Composition.Rows)
		for i, x := range d.Composition.Rows {
			if x.ID == Row || x.ID == audit || x.ID == person {
				d.Composition.Rows[i].Enabled = strings.Contains(string(b), "{id: '"+x.ID+"', enabled: true}")
			}
		}
		return d
	}})
	dir := u.plugin()
	bundle := string(Pack["bundle.yaml"]) + "- insert: [{id: audit, plugin: aiops/echoer, roles: [api], enabled: false}, " +
		"{id: person, plugin: aiops/person-source, roles: [api], enabled: false}]\n"
	if err := os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte(bundle), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, out := u.key("author"), filepath.Join(dir, "artifact")
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
	u.packed(dir, out, private(pub))
	install := operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Spec: out}
	install.Stage = func(stage string) { t.Errorf("an install without a queue reported %s", stage) }
	if _, err := u.ops.Install(t.Context(), install); err != nil {
		t.Fatal(err)
	}
	q, _ := reloadfake.New()
	r := u.row(Row)
	r.Reload, r.Person = q, true
	before := u.homeOf("dev")
	for _, c := range []struct {
		row  string
		more []string
		want error
	}{{"store", nil, operations.ErrNotAdded}, {Row, []string{person}, operations.ErrTwoPeople}} {
		r.Row, r.More = c.row, c.more
		if _, err := u.ops.Enable(t.Context(), r); !errors.Is(err, c.want) || len(q.Submissions()) != 0 || !reflect.DeepEqual(u.homeOf("dev"), before) {
			t.Fatalf("Enable of %s and %q by a person = %v; want %v and no change", c.row, c.more, err, c.want)
		}
	}
	r.Row, r.More = Row, []string{audit}
	q.Next = &reload.Result{Status: reload.Passed, Generation: 2, Report: composition.Report{Pass: true, Rows: []composition.RowReport{
		{ID: Row, Outcome: "pass", State: kernel.Active}, {ID: audit, Outcome: "pass", State: kernel.Active},
	}}}
	ch, err := u.ops.Enable(t.Context(), r)
	if h := u.homeOf("dev"); err != nil || ch.Result == nil || ch.Result.Generation != 2 || len(q.Submissions()) != 1 || !h.Enabled[Row] || !h.Enabled[audit] {
		t.Fatalf("Enable of two rows = %+v, %v; want both enabled in one generation", ch, err)
	}
	q.Next = &reload.Result{Status: reload.Passed, Generation: 3}
	ch, err = u.ops.Disable(t.Context(), r)
	if h := u.homeOf("dev"); err != nil || ch.Result == nil || ch.Result.Generation != 3 || len(q.Submissions()) != 2 || h.Enabled[Row] || h.Enabled[audit] {
		t.Errorf("Disable of two rows = %+v, %v; want both disabled in one generation", ch, err)
	}
}
