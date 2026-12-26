// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// seedFile writes data as a seed of mode and returns its path.
func seedFile(t testing.TB, data string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "seed.json")
	if err := errors.Join(os.WriteFile(p, []byte(data), mode), os.Chmod(p, mode)); err != nil {
		t.Fatal(err)
	}
	return p
}

// seedBox answers step 4 and step 5 with callbacks, and fails step 4 with texts, each of
// which holds what the case gives.
type seedBox struct {
	checkRemoteBox
	calls []launch.Call
	fails []string
}

func (b seedBox) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	rep, err := b.checkRemoteBox.Suite(ctx, q)
	rep.Calls = b.calls
	if len(q.Definitions) == 0 && len(b.fails) > 0 {
		rep.Definitions = []launch.SuiteResult{{Failed: b.fails}}
	}
	return rep, err
}

func seedCheck(t testing.TB, b seedBox, files map[string]string, seed string) (def.CheckReport, error) {
	t.Helper()
	against := pluginDir(t, map[string]string{"dist.yaml": "the release"})
	return Library{Box: b}.Check(t.Context(), def.CheckRequest{Caller: caller(), Dir: pluginDir(t, files), Against: against + "/dist.yaml", Seed: seed})
}

// plugin check --seed is for remote code alone, whose fakes a run seeds: another plugin, a
// path that is not absolute and a file that is no seed are ErrUsage, before a suite runs
// (ADR-041, the addition of 2026-12-23 under decision 35).
func TestSeedIsRemoteOnly(t *testing.T) {
	good := `{"tenant": "acme", "secrets": {"api-token": "a value"}}`
	t.Run("remote code gets the seed in each run", func(t *testing.T) {
		b := seedBox{checkRemoteBox: checkRemoteBox{remoteBox: newRemoteBox()}}
		if r, err := seedCheck(t, b, remotePlugin, seedFile(t, good, 0o600)); err != nil || !r.Passed() {
			t.Fatalf("Check with a seed: %+v, %v", r.Steps, err)
		}
		want := launch.Seed{Tenant: "acme", Secrets: map[string]string{"api-token": "a value"}}
		if len(b.suites) != 2 || !reflect.DeepEqual(b.suites[0].Seed, want) || !reflect.DeepEqual(b.suites[1].Seed, want) {
			t.Errorf("the suites ran %+v; want steps 4 and 5 with the seed %+v", b.suites, want)
		}
	})
	refused := func(t *testing.T, name string, sum launch.ManifestSummary, seed func(t testing.TB) string, want string) {
		t.Run(name, func(t *testing.T) {
			b := seedBox{checkRemoteBox: checkRemoteBox{remoteBox: newRemoteBox()}}
			b.sum = sum
			_, err := seedCheck(t, b, remotePlugin, seed(t))
			if !errors.Is(err, def.ErrUsage) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "a value") {
				t.Errorf("Check: %v; want ErrUsage with %q and no value of a secret", err, want)
			}
			if len(b.suites) > 0 {
				t.Errorf("%d suites ran", len(b.suites))
			}
		})
	}
	file := func(data string, mode os.FileMode) func(testing.TB) string {
		return func(t testing.TB) string { return seedFile(t, data, mode) }
	}
	inproc, pack := remoteSummary(), remoteSummary()
	inproc.Runtimes, pack.Runtimes = []string{"inproc"}, nil
	refused(t, "in-process code", inproc, file(good, 0o600), "--seed is for a plugin of the runtime remote alone")
	refused(t, "a pack", pack, file(good, 0o600), "--seed is for a plugin of the runtime remote alone")
	refused(t, "a relative path", remoteSummary(), func(testing.TB) string { return "seed.json" }, `"seed.json" is not an absolute path`)
	refused(t, "a file that others read", remoteSummary(), file(good, 0o640), "mode 0600")
	refused(t, "a directory", remoteSummary(), func(t testing.TB) string { return t.TempDir() }, "no regular file")
	refused(t, "no file", remoteSummary(), func(t testing.TB) string { return filepath.Join(t.TempDir(), "none") }, "no such file")
	refused(t, "a field that is not known", remoteSummary(), file(`{"tenants": "acme"}`, 0o600), "tenants")
	refused(t, "a value that is no string", remoteSummary(), file(`{"secrets": {"a value": 1}}`, 0o600), "no seed")
	refused(t, "text after the seed", remoteSummary(), file(good+"{}", 0o600), "one JSON object")
}

// The report of plugin check lists the callbacks of both runs, and no text of it holds a
// value of a secret of the seed: an argument, a failure of the plugin, plain or quoted. A
// value of one or two letters stays in the words that hold it, which say nothing of it, and
// the name of a secret stays where the plugin asked for it.
func TestReportHoldsNoSecret(t *testing.T) {
	call := func(definition string, args ...string) launch.Call {
		return launch.Call{Definition: definition, Tenant: "acme", Method: "Get", Args: args}
	}
	for _, c := range []struct {
		name, seed string
		calls      []launch.Call
		fails      []string
		want       []launch.Call // of one run
		text       string        // of the first diagnostic of step 4
		never      string
	}{
		{name: "the sketch of the fixture", seed: `{"tenant": "acme", "secrets": {"api-token": "x"}}`,
			calls: []launch.Call{call("secrets", "api-token"), call("kv", "x"), call("kv", "index")},
			want:  []launch.Call{call("secrets", "api-token"), call("kv", "[secret]"), call("kv", "index")}},
		{name: "a value in a text", seed: `{"secrets": {"api-token": "s3cr\"et-value", "short": "zz"}}`,
			calls: []launch.Call{call("kv", `by-s3cr"et-value-key`, "zz")}, want: []launch.Call{call("kv", "by-[secret]-key", "[secret]")},
			fails: []string{`the entrypoint ended: "bad token s3cr\"et-value", as3cr"et-values, zz, buzz`},
			text:  `the entrypoint ended: "bad token [secret]", a[secret]s, [secret], buzz failed`, never: "et-value"},
		{name: "a value that holds another", seed: `{"secrets": {"a": "long-value", "b": "long-value-and-more"}}`,
			calls: []launch.Call{call("kv", "long-value-and-more")}, want: []launch.Call{call("kv", "[secret]")}, never: "and-more"},
		{name: "a value that is the name of a secret", seed: `{"secrets": {"token": "token", "none": ""}}`,
			calls: []launch.Call{call("secrets", "token"), call("kv", "token")}, want: []launch.Call{call("secrets", "token"), call("kv", "[secret]")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := seedBox{checkRemoteBox: checkRemoteBox{remoteBox: newRemoteBox()}, calls: c.calls, fails: c.fails}
			r, err := seedCheck(t, b, remotePlugin, seedFile(t, c.seed, 0o600))
			if err != nil {
				t.Fatal(err)
			}
			want := c.want
			if len(c.fails) == 0 { // step 5 ran too
				want = append(want[:len(want):len(want)], want...)
			} else if got := r.Steps[3].Diagnostics[0].Text; got != c.text {
				t.Errorf("step 4 says %q; want %q", got, c.text)
			}
			if !reflect.DeepEqual(r.Calls, want) {
				t.Errorf("the report lists %+v; want %+v", r.Calls, want)
			}
			if text, _ := json.Marshal(r); c.never != "" && strings.Contains(string(text), c.never) {
				t.Errorf("the report holds %q: %s", c.never, text)
			}
		})
	}
}

// needsSeed answers a run that has the secret, and fails one that has not, naming what it has.
type needsSeed struct{ *runBox }

func (b needsSeed) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	rep, err := b.runBox.Suite(ctx, q)
	if v := q.Seed.Secrets["api-token"]; v != "a long value" && !q.Preflight {
		rep.Definitions = []launch.SuiteResult{{Failed: []string{"the entrypoint has " + v}}}
	}
	return rep, err
}

// plugin pack, plugin verify and plugin smoke run the suites again, and give remote code the
// seed that plugin check gave it: a plugin that reads a secret passes neither without. A
// refusal holds no value of the seed, and other code has none (ADR-041, the addition of
// 2026-12-23 under decision 35).
func TestPackVerifyAndSmokeTakeTheSeed(t *testing.T) {
	t.Parallel()
	b := needsSeed{newRunBox()}
	l := Library{Box: b, LockWait: time.Second}
	good, other := seedFile(t, `{"secrets": {"api-token": "a long value"}}`, 0o600), seedFile(t, `{"secrets": {"api-token": "another value"}}`, 0o600)
	dir := pluginDir(t, remotePlugin)
	pack := func(seed string) (string, error) {
		out := filepath.Join(t.TempDir(), "artifact")
		_, err := l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: dir, Out: out, Seed: seed})
		return out, err
	}
	if _, err := pack(""); !errors.Is(err, def.ErrRefused) {
		t.Fatalf("Pack with no seed: %v; want the refusal of its suites", err)
	}
	if _, err := pack(other); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "[secret]") || strings.Contains(err.Error(), "another value") {
		t.Errorf("Pack with another secret: %v; want a refusal without its value", err)
	}
	if _, err := pack(good); err != nil {
		t.Errorf("Pack with the seed: %v", err)
	}
	verify := func(seed string) (def.Verified, error) {
		_, _, home, spec := verifySite(t, b.runBox)
		return l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: spec, Home: home, Seed: seed})
	}
	if v, err := verify(good); err != nil || !v.Passed {
		t.Errorf("Verify with the seed: %+v, %v", v, err)
	}
	if v, err := verify(other); err != nil || v.Passed || strings.Contains(v.Steps[len(v.Steps)-1].Reason, "another value") {
		t.Errorf("Verify with another secret: %+v, %v; want its suites failed, without the value", v, err)
	}
	b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	repo, _, against := smokeRelease(t, ocitest.New(t, ocitest.Options{}))
	if _, err := l.Smoke(t.Context(), def.BuildRequest{Caller: caller(), BuildRequest: launch.BuildRequest{Plugin: dir, Against: against}, Repository: repo, Seed: good}); err != nil {
		t.Errorf("Smoke with the seed: %v", err)
	}
	inproc := newRunBox()
	inproc.sum = remoteSummary()
	inproc.sum.Runtimes = []string{"inproc"}
	in := Library{Box: inproc}
	_, err := in.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: dir, Out: filepath.Join(t.TempDir(), "a"), Seed: good})
	_, serr := in.Smoke(t.Context(), def.BuildRequest{Caller: caller(), BuildRequest: launch.BuildRequest{Plugin: dir, ModCache: dir,
		Against: "oci://registry.test/release@sha256:" + strings.Repeat("ab", 32)}, Seed: good})
	if !errors.Is(err, def.ErrUsage) || !errors.Is(serr, def.ErrUsage) {
		t.Errorf("in-process code with a seed: pack %v, smoke %v; want ErrUsage", err, serr)
	}
}

// The site that plugin smoke boots holds no secret of the seed, so remote code that reads one
// in Apply is not ACTIVE there, and the refusal says why.
func TestSmokeSaysThatItsSeedServesThePackAlone(t *testing.T) {
	t.Parallel()
	b := needsSeed{newRunBox()}
	b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	b.rows = []launch.RowWait{{ID: "echo-remote:echo", State: kernel.Failed}}
	repo, _, against := smokeRelease(t, ocitest.New(t, ocitest.Options{}))
	_, err := Library{Box: b, LockWait: time.Second, smoke: 100 * time.Millisecond}.Smoke(t.Context(), def.BuildRequest{Caller: caller(),
		BuildRequest: launch.BuildRequest{Plugin: pluginDir(t, remotePlugin), Against: against}, Repository: repo, Seed: seedFile(t, `{"secrets": {"api-token": "a long value"}}`, 0o600)})
	if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "is not ACTIVE within") || !strings.Contains(err.Error(), "the site of this run holds none of its secrets") {
		t.Errorf("Smoke of a row that is not ACTIVE, with a seed: %v", err)
	}
}
