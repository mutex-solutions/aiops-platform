// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

func TestReviewRefreshesIndexesWithoutKeepingThem(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	project, mirror := m.index("project", "acme/*"), m.index("mirror", "acme/*")
	p := m.packed(reg, "0.1.0", pack)
	m.publish("project", project, bytesOf(t, document("project", 1, p)))
	m.publish("mirror", mirror, bytesOf(t, document("mirror", 1, p)))
	ctx, h := t.Context(), Home{Dir: m.home}
	if _, err := m.l.Search(ctx, def.SearchRequest{Home: h.Dir, Index: "project"}); err != nil {
		t.Fatal(err)
	}
	yanked := p
	yanked.Versions = slices.Clone(p.Versions)
	yanked.Versions[0].Yanked = "it drops alerts"
	m.publish("mirror", mirror, bytesOf(t, document("mirror", 2, yanked)))
	before := tree(t, h)
	lockBefore, err := os.ReadFile(h.path(lockFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []def.ReviewRequest{
		{Home: h.Dir, Profile: "dev", Spec: p.Versions[0].Artifact},
		{Home: h.Dir, Profile: "dev", Spec: p.ID, Index: "project"},
	} {
		r, err := m.l.Review(ctx, req)
		if err != nil || r.Index != "project" || !hasStop(r, def.StopTaken) || !equal(tree(t, h), before) {
			t.Fatalf("%s: index %s, stops %v, error %v, or the home changed", req.Spec, r.Index, r.Stops, err)
		}
		if lock, err := os.ReadFile(h.path(lockFile)); err != nil || string(lock) != string(lockBefore) {
			t.Error("Review changed the write lock")
		}
	}
	if _, err := m.l.Search(ctx, def.SearchRequest{Home: h.Dir, Index: "mirror"}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	delete(m.files, "/mirror.json")
	m.mu.Unlock()
	for _, req := range []def.InstallRequest{
		{Home: h.Dir, Profile: "dev", Spec: p.Versions[0].Artifact},
		{Home: h.Dir, Profile: "dev", Spec: p.ID, Index: "project"},
	} {
		if _, err := m.l.Install(ctx, req); !isStop(err, def.StopTaken) {
			t.Errorf("%s: %v; want taken-down from the kept index", req.Spec, err)
		}
	}
}

func TestInstallHoldsTheKeyAfterRemoval(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	p := m.packed(reg, "0.1.0", pack)
	ctx := t.Context()
	if _, err := m.l.Install(ctx, def.InstallRequest{Home: m.home, Profile: "dev", Spec: p.Versions[0].Artifact}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.l.Remove(ctx, def.RemoveRequest{Home: m.home, Profile: "dev", ID: p.ID}); err != nil {
		t.Fatal(err)
	}
	m.author = ""
	other := m.packed(reg, "0.2.0", pack).Versions[0].Artifact
	person := def.Caller{Person: true}
	r, err := m.l.Review(ctx, def.ReviewRequest{Caller: person, Home: m.home, Profile: "dev", Spec: other})
	if err != nil || r.Installed != "" || !hasStop(r, def.StopKey) {
		t.Errorf("Review: installed %q, stops %v, error %v", r.Installed, r.Stops, err)
	}
	if _, err := m.l.Install(ctx, def.InstallRequest{Caller: person, Home: m.home, Profile: "dev", Spec: other}); !isStop(err, def.StopKey) {
		t.Errorf("Install: %v; want key-changed", err)
	}
	if _, err := m.l.Install(ctx, def.InstallRequest{Home: m.home, Profile: "dev", Spec: other}); err != nil {
		t.Errorf("Install by the operator of the host: %v; want it, for nobody else could change the key", err)
	}
}

func TestReviewDoesNotVouchForAllowedUnsignedText(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	h := Home{Dir: m.home}
	put(t, h, "trust.yaml", "allowUnsigned: [acme/connector-x]\n")
	ctx, out := t.Context(), filepath.Join(t.TempDir(), "artifact")
	if _, err := m.l.Pack(ctx, def.PackRequest{Dir: pluginDir(t, pack), Out: out}); err != nil {
		t.Fatal(err)
	}
	p, err := m.l.Push(ctx, def.PushRequest{Out: out, Registry: reg.Host + "/x"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := m.l.Review(ctx, def.ReviewRequest{Home: h.Dir, Profile: "dev", Spec: p.Spec})
	if err != nil || r.ID != "acme/connector-x" || r.Key != "" || r.Pattern != "" || r.Added.Title != "" || len(r.Added.Rows) != 0 || len(r.Stops) != 0 {
		t.Errorf("Review: identity or unsigned policy differs: %v", err)
	}
}

func TestReviewNamesAnUntrustedSignatureAsAClaim(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	p := m.packed(reg, "0.1.0", pack)
	k, err := m.l.ShowKey(t.Context(), def.KeyShowRequest{Key: m.author + ".pub"})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	r, err := m.l.Review(t.Context(), def.ReviewRequest{Home: home, Profile: "dev", Spec: p.Versions[0].Artifact})
	if err != nil || r.ID != p.ID || r.Key != k.Fingerprint || r.Pattern != "" || r.Added.Title != "" || !hasStop(r, def.StopUntrusted) {
		t.Errorf("Review: the signature claim was not kept separate from trust: %v", err)
	}
}

func TestReviewPreservesTheRegistryRefusal(t *testing.T) {
	t.Parallel()
	cause := errors.New("connection refused")
	c := def.Caller{Dial: func(context.Context, string, string) (net.Conn, error) { return nil, cause }}
	l := Library{Box: installBox{&packBox{sum: packSummary()}}}
	home := filepath.Join(t.TempDir(), "home")
	_, err := l.Review(t.Context(), def.ReviewRequest{Caller: c, Home: home, Profile: "dev", Spec: "oci://registry.example/packs:latest"})
	if !errors.Is(err, def.ErrUnreachable) || !errors.Is(err, cause) {
		t.Errorf("Review: %v; want ErrUnreachable wrapping the dial refusal", err)
	}
}

func TestInstallDoesNotKeepAnIndexForADigestItRefuses(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	key := m.index("project", "acme/*")
	p := m.packed(reg, "0.1.0", pack)
	m.publish("project", key, bytesOf(t, document("project", 1, p)))
	h := Home{Dir: m.home}
	before := tree(t, h)
	_, err := m.l.Install(t.Context(), def.InstallRequest{Home: h.Dir, Profile: "dev", Spec: p.ID, Digest: "sha256:" + strings.Repeat("0", 64)})
	if !isStop(err, def.StopGate) || !equal(tree(t, h), before) {
		t.Errorf("Install: %v; want a gate stop and no write", err)
	}
}

func hasStop(r def.Review, cause string) bool {
	return slices.ContainsFunc(r.Stops, func(s def.Stop) bool { return s.Cause == cause })
}

func isStop(err error, cause string) bool {
	var stop *def.Stop
	return errors.As(err, &stop) && stop.Cause == cause && errors.Is(err, def.ErrRefused)
}
