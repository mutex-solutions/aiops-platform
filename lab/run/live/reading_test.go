// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// bench is a lab of two cases on an estate of files, with a product that investigates nothing.
type bench struct {
	testing.TB
	dir, lab, estate string
	*stores
	set config
	out buffer
	log buffer
}

func newBench(t testing.TB) *bench {
	b := &bench{TB: t, dir: t.TempDir(), stores: newStores(t)}
	b.lab, b.estate = filepath.Join(b.dir, "lab"), filepath.Join(b.dir, "estate")
	b.stores.estate = b.estate
	if err := os.Mkdir(b.estate, 0o755); err != nil {
		t.Fatal(err)
	}
	shopCase(t, b.lab, b.estate, "front-is-away", "workload", "leg-a", "workload:shop-east/shop/Deployment/checkout", "workload-down")
	shopCase(t, b.lab, b.estate, "worker-has-rest", "none", "", "none", "workload-down")
	b.set = newSettings(t, b.dir, b.stores)
	b.set["waits"].(map[string]string)["settle"] = "60ms"
	return b
}

// script puts another text into a script of a case.
func (b *bench) script(id, name, text string) {
	b.Helper()
	put(b, filepath.Join(b.lab, "eval/cases", id, name), text, 0o644)
}

func (b *bench) run(ctx context.Context, args ...string) ([]eval.Record, error) {
	b.Helper()
	b.out, b.log = buffer{}, buffer{}
	file := b.set.write(b, b.dir)
	if len(args) == 0 {
		args = []string{"run", file, "r1"}
	} else {
		args = append([]string{args[0], file}, args[1:]...)
	}
	err := run(ctx, b.lab, args, &b.out, &b.log)
	records, bad := eval.Read[eval.Record](strings.NewReader(b.out.String()))
	if bad != nil {
		b.Fatal(bad)
	}
	return records, err
}

// calls are the programs that ran, in their order.
func (b *bench) calls() []string {
	raw, _ := os.ReadFile(filepath.Join(b.dir, "calls"))
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func ids(records []eval.Record) (out []string) {
	for _, r := range records {
		what := r.Arm + " " + r.Case + " " + string(rune('0'+r.Run.Run))
		if r.Void != "" {
			kind, _, _ := strings.Cut(r.Void, ":")
			what += " " + kind
		}
		if r.Skipped != "" {
			what += " no " + r.Skipped
		}
		out = append(out, what)
	}
	return out
}

func TestTheOrderOfAReading(t *testing.T) {
	b := newBench(t)
	records, err := b.run(t.Context())
	if err != nil {
		t.Fatalf("%v\n%s", err, &b.log)
	}
	var want []string
	for _, arm := range []string{"default", "open"} {
		for _, run := range []string{"1", "2", "3"} {
			want = append(want, arm+" front-is-away "+run, arm+" worker-has-rest "+run)
		}
	}
	if got := ids(records); !slices.Equal(got, want) {
		t.Errorf("the case-runs are %q", got)
	}
	for _, r := range records {
		if len(r.Alerts) != 1 || r.Alerts[0].Rule != "workload-down" || r.Alerts[0].After < 0 || r.Answer != nil || r.NoEgress != (r.Arm == "open") || r.Reading != "r1" {
			t.Errorf("the record is %+v", r)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(b.estate, "*")); len(left) > 0 {
		t.Errorf("the reading leaves %q", left)
	}
	// The second arm is shut off before its model is bound, probed around each case-run, and opened at its end.
	calls := b.calls()
	i := slices.Index(calls, "egress deny")
	if j := slices.Index(calls, "bind two/b-31b"); i < 0 || j < i || calls[len(calls)-1] != "egress allow" || slices.Index(calls, "bind one/a-27b") > i {
		t.Errorf("the programs ran as %q", calls)
	}
	probes := 0
	for _, c := range calls {
		if c == "egress probe" {
			probes++
		}
	}
	if probes != 12 {
		t.Errorf("%d probes, want two for each of six case-runs", probes)
	}
	// The change with no effect is that of shop-deploy, and nothing asks the change API.
	if !slices.ContainsFunc(calls, func(c string) bool { return c == "git commit -q --allow-empty -m shop: nothing to change" }) {
		t.Errorf("no change with no effect in %q", calls)
	}
}

// The alert that a case is about may come well after another one of the same fault, and the case says how long.
func TestACaseWaitsForItsLaterAlert(t *testing.T) {
	b := newBench(t)
	b.script("front-is-away", "inject.sh", "touch "+b.estate+"/fault-front\n(sleep 1; touch "+b.estate+"/fault-late) > /dev/null 2>&1 &\n")
	b.script("front-is-away", "heal.sh", "rm -f "+b.estate+"/fault-*\n")
	said, err := os.ReadFile(filepath.Join(b.lab, "eval/cases/front-is-away/case.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	b.script("front-is-away", "case.yaml", string(said)+"settle: 3s\n")
	records, err := b.run(t.Context(), "try", "default", "front-is-away")
	if err != nil || len(records) != 1 || len(records[0].Alerts) != 1 || len(records[0].More) != 1 {
		t.Fatalf("%+v, %v; want one record with the two incidents\n%s", records, err, &b.log)
	}
}

// A case-run that decides nothing is void with its reason and is made again, and an estate that never gets
// fit ends the reading.
func TestAVoidRunsAgain(t *testing.T) {
	b := newBench(t)
	once := "if [ ! -e " + b.dir + "/once ]; then touch " + b.dir + "/once; echo 'no room'; exit 1; fi\n"
	b.script("front-is-away", "inject.sh", once+"touch "+b.estate+"/fault-front\n")
	records, err := b.run(t.Context(), "try", "default", "front-is-away", "worker-has-rest")
	if want := []string{"default front-is-away 1 fault", "default front-is-away 1", "default worker-has-rest 1"}; err != nil || !slices.Equal(ids(records), want) {
		t.Fatalf("%q, %v; want %q\n%s", ids(records), err, want, &b.log)
	}
	if records[0].Void != "fault: exit status 1: no room" {
		t.Errorf("the reason is %q", records[0].Void)
	}

	b = newBench(t)
	b.script("front-is-away", "took-hold.sh", "sleep 60\n")
	put(t, filepath.Join(b.lab, "eval/cases/front-is-away/case.yaml"), strings.Replace(read1(t, filepath.Join(b.lab, "eval/cases/front-is-away/case.yaml")), "took-hold.sh, timeout: 9s", "took-hold.sh, timeout: 100ms", 1), 0o644)
	records, err = b.run(t.Context())
	if want := []string{"default front-is-away 1 fault", "default front-is-away 1 fault", "default front-is-away 1 fault"}; err == nil || !strings.Contains(err.Error(), "the estate is not fit") || !slices.Equal(ids(records), want) {
		t.Errorf("%q, %v; want %q and an end", ids(records), err, want)
	}
	if !strings.Contains(records[0].Void, "did not end in 100ms") {
		t.Errorf("the reason is %q", records[0].Void)
	}

	// A case that does not heal voids the next run, whichever it is.
	b = newBench(t)
	b.script("front-is-away", "heal.sh", "exit 1\n")
	records, err = b.run(t.Context(), "try", "default", "front-is-away", "worker-has-rest")
	if got := ids(records); err == nil || len(got) != 4 || !strings.HasPrefix(records[1].Void, "heal: the estate did not heal from the case before") || got[0] != "default front-is-away 1" || got[1] != "default worker-has-rest 1 heal" {
		t.Errorf("%q, %v", got, err)
	}
}

func read1(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Whatever the product could read of the injector voids the run, wherever it stands.
func TestALeakVoidsTheRun(t *testing.T) {
	for name, c := range map[string]struct {
		leak func(*bench)
		want string
	}{
		"in a line": {func(b *bench) { b.write("a pod of lab_chaos came") }, "leak: the logs hold \"chaos\""},
		"in a field beside a line": {func(b *bench) {
			b.add(line{at: time.Now(), text: "systemctl stop x", fields: map[string]string{"actor": "aiops-lab-runner"}})
		}, ""},
		"in a label": {func(b *bench) {
			b.stores.mu.Lock()
			defer b.stores.mu.Unlock()
			b.labels["pod"] = []string{"front-is-away-1"}
		}, "leak: the labels hold \"front-is-away\""},
		"in an event": {func(b *bench) {
			b.stores.mu.Lock()
			defer b.stores.mu.Unlock()
			b.events = `{"items":[{"source":"injector"}]}`
		}, "leak: the events hold \"injector\""},
		"in an object": {func(b *bench) {
			b.stores.mu.Lock()
			defer b.stores.mu.Unlock()
			b.objects = `{"items":[{"manager":"aiops-lab"}]}`
		}, "leak: the objects hold \"aiops-lab\""},
	} {
		b := newBench(t)
		// It comes with the fault, behind the check before the reading, and stays.
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
					if _, err := os.Stat(filepath.Join(b.estate, "fault-front")); err == nil {
						c.leak(b)
						return
					}
				}
			}
		}()
		records, err := b.run(t.Context(), "try", "default", "front-is-away")
		close(stop)
		if err == nil || len(records) != tries || !strings.HasPrefix(records[0].Void, c.want) {
			t.Errorf("%s: %q, %v; want a void with %q", name, ids(records), err, c.want)
		}
	}
}

// No case is run where the check sees less than the product, or sees the injector.
func TestTheCheckBeforeAReading(t *testing.T) {
	b := newBench(t)
	if records, err := b.run(t.Context(), "check"); err != nil || len(records) != 0 {
		t.Errorf("check: %v, %v\n%s", records, err, &b.log)
	}
	b.set["waits"].(map[string]string)["probe"] = "200ms"
	b.write("session opened for user aiops-lab-runner")
	if records, err := b.run(t.Context()); err == nil || !strings.Contains(err.Error(), "the logs hold a forbidden word") || len(records) != 0 {
		t.Errorf("a line with the account: %v, %v", records, err)
	}
	b = newBench(t)
	b.set["waits"].(map[string]string)["probe"] = "200ms"
	put(t, filepath.Join(b.dir, "bin/kubectl"), "#!/bin/sh\n", 0o755) // the line goes nowhere
	if records, err := b.run(t.Context()); err == nil || !strings.Contains(err.Error(), "the random word is not in the logs") || len(records) != 0 {
		t.Errorf("a store that lacks the line: %v, %v", records, err)
	}
}

// A reading that is stopped returns at once, and the next one heals what it left and keeps what it had.
func TestAStoppedReadingGoesOn(t *testing.T) {
	b := newBench(t)
	b.script("worker-has-rest", "took-hold.sh", "[ -e "+b.dir+"/go ] || sleep 60\n")
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(b.estate, "fault-worker")); err == nil {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	records, err := b.run(ctx)
	if err == nil || !slices.Equal(ids(records), []string{"default front-is-away 1"}) {
		t.Fatalf("a stopped reading: %q, %v", ids(records), err)
	}
	if _, err := os.Stat(filepath.Join(b.estate, "fault-worker")); err != nil {
		t.Fatal("the fault is not on the estate, so the test shows nothing")
	}
	b.set["keep"] = put1(t, b.dir, "kept.jsonl", strings.TrimSpace(b.out.String()))
	put(t, filepath.Join(b.dir, "go"), "", 0o644)
	file := b.set.write(t, b.dir)
	b.out = buffer{}
	if err := run(t.Context(), b.lab, []string{"run", file, "r2"}, &b.out, &b.log); err != nil {
		t.Fatalf("%v\n%s", err, &b.log)
	}
	records, err = eval.Read[eval.Record](strings.NewReader(b.out.String()))
	if err != nil || len(records) != 12 || ids(records)[0] != "default front-is-away 1" || ids(records)[1] != "default worker-has-rest 1" || records[0].Reading != "r2" {
		t.Errorf("the second reading: %q, %v", ids(records), err)
	}
	b.set["product"].(map[string]any)["commit"] = strings.Repeat("c3", 20)
	if records, err := b.run(t.Context()); err == nil || !strings.Contains(err.Error(), "of another product") || len(records) != 0 {
		t.Errorf("records of another product are kept: %q, %v", ids(records), err)
	}
}

// A case may be whole only once a later one is healed, as the jobs of the report are that another case broke.
func TestAnEstateIsHealedAsAWhole(t *testing.T) {
	b := newBench(t)
	b.script("front-is-away", "healed.sh", "until test ! -e "+b.estate+"/fault-worker; do sleep 0.1; done\n")
	for _, id := range []string{"front-is-away", "worker-has-rest"} {
		said, err := os.ReadFile(filepath.Join(b.lab, "eval/cases", id, "case.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		b.script(id, "case.yaml", strings.Replace(string(said), "healed.sh, timeout: 9s", "healed.sh, timeout: 2s", 1))
	}
	put(b, filepath.Join(b.estate, "fault-worker"), "", 0o644)
	if records, err := b.run(t.Context(), "try", "default", "front-is-away", "worker-has-rest"); err != nil || len(records) != 2 {
		t.Fatalf("%q, %v\n%s", ids(records), err, &b.log)
	}
}

func TestWhatAnEstateLacksIsSkipped(t *testing.T) {
	b := newBench(t)
	name := filepath.Join(b.lab, "eval/cases/front-is-away/case.yaml")
	put(t, name, strings.NewReplacer("target: workload", "target: host", "needs: [cluster]", "needs: [host]", "path: app", "path: host").Replace(read1(t, name)), 0o644)
	records, err := b.run(t.Context(), "try", "default", "front-is-away", "worker-has-rest")
	if want := []string{"default front-is-away 1 no host", "default worker-has-rest 1"}; err != nil || !slices.Equal(ids(records), want) {
		t.Errorf("%q, %v; want %q", ids(records), err, want)
	}
}

// Two estates make one reading between them.
func TestAPartOfAReading(t *testing.T) {
	var all []string
	for n := 1; n <= 2; n++ {
		b := newBench(t)
		b.set["part"] = map[string]int{"n": n, "of": 2}
		records, err := b.run(t.Context())
		if err != nil || len(records) != 6 {
			t.Fatalf("part %d: %q, %v", n, ids(records), err)
		}
		all = append(all, ids(records)...)
	}
	slices.Sort(all)
	if len(slices.Compact(all)) != 12 {
		t.Errorf("the two parts have %q", all)
	}
}

// A row names the weights that answered and a site that was shut off, or there is none.
func TestNothingIsClaimedThatWasNotSeen(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*bench)
		args   []string
		want   string
	}{
		"other weights are served":  {func(b *bench) { b.arm(0)["model"].(map[string]string)["revision"] = strings.Repeat("d4", 20) }, nil, "and no one/a-27b@d4d4"},
		"another server":            {func(b *bench) { b.version = "0.34.0" }, nil, "the server is of the version 0.34.0, and the arm says 0.35.0"},
		"the site does not take it": {func(b *bench) { put(t, b.dir+"/bind-one/a-27b-fails", "", 0o644) }, nil, "the site does not take the model"},
		"a way out":                 {func(b *bench) { put(t, b.dir+"/egress-probe-fails", "", 0o644) }, []string{"try", "open", "front-is-away"}, "the site is not shut off"},
		"a way out that stays open": {func(b *bench) { put(t, b.dir+"/egress-deny-fails", "", 0o644) }, []string{"try", "open", "front-is-away"}, "the way out does not close"},
	} {
		b := newBench(t)
		c.change(b)
		if records, err := b.run(t.Context(), c.args...); err == nil || !strings.Contains(err.Error(), c.want) || len(records) != 0 {
			t.Errorf("%s: %q, %v; want an error with %q", name, ids(records), err, c.want)
		}
	}
}

// A model that nobody pinned is tried, and its server is not asked for what it serves. No reading takes it, and it
// says so before anything of the site or the estate is touched.
func TestAnUnpinnedArmIsInNoReading(t *testing.T) {
	b := newBench(t)
	b.arm(1)["model"] = map[string]any{"unpinned": true, "repository": "example/model-a", "server": "hosted", "thinking": "off", "contextTokens": 32768, "answerTokens": 4096, "answerFormat": "json_schema", "extraFields": true}
	b.arm(1)["server"] = "http://127.0.0.1:1/v1" // nobody answers there
	if records, err := b.run(t.Context()); err == nil || !strings.Contains(err.Error(), "the arm open is unpinned: a reading has pinned weights alone, and try takes it") || len(records) != 0 {
		t.Errorf("a reading: %q, %v", ids(records), err)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "calls")); err == nil {
		t.Errorf("a reading that is refused ran %q", b.calls())
	}
	records, err := b.run(t.Context(), "try", "open", "front-is-away")
	if err != nil || len(records) != 1 || records[0].Model != (eval.Model{Unpinned: true, Repository: "example/model-a", Server: "hosted", Thinking: "off", ContextTokens: 32768, AnswerTokens: 4096, AnswerFormat: "json_schema", ExtraFields: true}) {
		t.Fatalf("a try: %+v, %v\n%s", records, err, &b.log)
	}
	if !strings.Contains(b.log.String(), "the arm open: example/model-a not pinned\n") {
		t.Errorf("the runner says %s", &b.log)
	}
	// An investigation that still waits when the runner gives it up has no budget or no server, and the next case
	// would have none either. The record is kept.
	b.set["waits"].(map[string]string)["run"] = "1s"
	k, err := entity.Parse("workload:shop-east/shop/Deployment/other")
	if err != nil {
		t.Fatal(err)
	}
	b.stores.also = &incidents.Record{Incident: incidents.Incident{ID: "i-waits", Key: k}, State: incidents.Open, Title: "waits", Policy: "automatic", Runs: []incidents.Run{{ID: "run-waits", State: incidents.RunWaiting}}, Opened: time.Now().Add(time.Hour)}
	if records, err := b.run(t.Context(), "try", "open", "front-is-away", "worker-has-rest"); err == nil || !strings.Contains(err.Error(), "case front-is-away, run 1: the budget of the day is spent") || len(records) != 1 || !records[0].Spent() {
		t.Errorf("with no budget: %q, %v", ids(records), err)
	}
}

func (b *bench) arm(i int) map[string]any { return b.set["arms"].([]any)[i].(map[string]any) }

// A store that is away for a moment does not end a reading of two days.
func TestAServerThatIsAwayIsAskedAgain(t *testing.T) {
	b := newBench(t)
	b.away = 1
	if records, err := b.run(t.Context(), "try", "default", "front-is-away"); err != nil || len(records) != 1 {
		t.Errorf("%q, %v", ids(records), err)
	}
}

func TestTheFileOfTheSettings(t *testing.T) {
	good := func() config { return newSettings(t, t.TempDir(), newStores(t)) }
	for name, c := range map[string]struct {
		change func(config)
		want   string
	}{
		"another key":              {func(c config) { c["judge"] = 1 }, "judge"},
		"another version":          {func(c config) { c["version"] = 2 }, "version is not 1"},
		"no estate":                {func(c config) { delete(c, "cluster") }, "neither a cluster nor a host"},
		"a commit that is cut off": {func(c config) { c["product"].(map[string]any)["commit"] = "a1a1a1a" }, "product.commit"},
		"weights with no licence":  {func(c config) { c["arms"].([]any)[1].(map[string]any)["model"].(map[string]string)["licence"] = "" }, "the arm open: no valid model.licence"},
		"another model server":     {func(c config) { c["arms"].([]any)[1].(map[string]any)["model"].(map[string]string)["server"] = "x" }, "the arm open is not on vLLM"},
		"two arms of one name":     {func(c config) { c["arms"].([]any)[1].(map[string]any)["name"] = "default" }, "no name of its own"},
		"an arm that is half pinned": {func(c config) {
			c["arms"].([]any)[0].(map[string]any)["model"] = map[string]any{"unpinned": true, "repository": "example/model-a", "server": "hosted", "revision": revision, "contextTokens": 32768, "answerTokens": 4096, "answerFormat": "json_schema"}
		}, "the arm default: no valid model: an unpinned one has no revision"},
		"an unpinned arm of nobody": {func(c config) {
			c["arms"].([]any)[0].(map[string]any)["model"] = map[string]any{"unpinned": true, "repository": "example/model-a", "server": "vLLM"}
		}, "the arm default: no valid model.server, hosted or own"},
		"no way to shut it off": {func(c config) { delete(c, "egress") }, "egress names no program"},
		"a fifth part of four":  {func(c config) { c["part"] = map[string]int{"n": 5, "of": 4} }, "part is n of of"},
		"a wait below zero":     {func(c config) { c["waits"].(map[string]string)["run"] = "-1s" }, "a wait is above zero"},
	} {
		set := good()
		c.change(set)
		if _, err := read(set.write(t, t.TempDir())); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error with %q", name, err, c.want)
		}
	}
	free := good()
	mine := free["arms"].([]any)[0].(map[string]any)
	mine["model"] = map[string]any{"unpinned": true, "repository": "example/model-a", "server": "own", "quantisation": "w4a16", "thinking": "on", "contextTokens": 32768, "answerTokens": 4096, "answerFormat": "json_schema"}
	delete(mine, "server")
	if got, err := read(free.write(t, t.TempDir())); err != nil || got.Arms[0].weights() != (eval.Model{Unpinned: true, Repository: "example/model-a", Server: "own", Quantisation: "w4a16", Thinking: "on", ContextTokens: 32768, AnswerTokens: 4096, AnswerFormat: "json_schema"}) {
		t.Errorf("an unpinned arm with no server: %+v, %v", got, err)
	}
	// The example is refused as it is, for the weights that nobody chose, and has every key right.
	text := read1(t, "example.yaml")
	dir := t.TempDir()
	if _, err := read(put1(t, dir, "a.yaml", text)); err == nil || !strings.Contains(err.Error(), "model.repository") {
		t.Errorf("the example: %v", err)
	}
	filled := strings.NewReplacer("<owner>/<name>", "one/a-27b", "<commit>", revision, "<Apache-2.0 or MIT>", "MIT", "# waits", "waits", "}   these are the defaults", "}", "# part", "part", "}        the first of four estates, each on a machine of its own", "}", "# keep", "keep").Replace(text)
	set, err := read(put1(t, dir, "b.yaml", filled))
	if err != nil {
		t.Fatal(err)
	}
	if set.Host.Session[0] != filepath.Clean(dir+"/../../host/machine.sh") || set.Waits.Alert != 70*time.Minute || set.Part.Of != 4 || set.Arms[0].NoEgress || !set.Arms[1].NoEgress {
		t.Errorf("the example gives %+v", set)
	}
}

// An incident of a control has no alert and may never end, so it neither holds a reading up nor is one of a
// case. An alert that nobody made does, and the reading says which.
func TestWhatIsOpenBeforeACase(t *testing.T) {
	b := newBench(t)
	open := func(key string) {
		k, err := entity.Parse(key)
		if err != nil {
			t.Fatal(err)
		}
		b.stores.mu.Lock()
		defer b.stores.mu.Unlock()
		b.incidents = append(b.incidents, &incidents.Record{Incident: incidents.Incident{ID: "i-own", Key: k}, State: incidents.Open, Title: "kept", Policy: "on-demand", Opened: time.Now().Add(time.Hour)})
	}
	open("control:AC-2")
	if records, err := b.run(t.Context(), "try", "default", "front-is-away"); err != nil || len(records) != 1 || len(records[0].More) != 0 || len(records[0].Alerts) != 1 {
		t.Errorf("beside a control that fails: %+v, %v", records, err)
	}
	b = newBench(t)
	b.set["waits"].(map[string]string)["quiet"] = "100ms"
	open("host:k8s/shop-east/shop-east-control-plane")
	records, err := b.run(t.Context(), "try", "default", "front-is-away")
	if err == nil || len(records) != tries || !strings.Contains(records[0].Void, `heal: these are still open after 100ms: ["host:k8s/shop-east/shop-east-control-plane"]`) {
		t.Errorf("beside an alert of the node: %+v, %v", records, err)
	}
}

// An investigation that did not end, or that never began, has no transcript. The record says so, or nobody
// would hear that the case-run did not end well.
func TestAnInvestigationWithNoTranscript(t *testing.T) {
	for want, runs := range map[string][]incidents.Run{"running": {{ID: "run-other-1", State: incidents.RunRunning}}, "not-started": nil} {
		b := newBench(t)
		b.set["waits"].(map[string]string)["run"] = "200ms"
		k, err := entity.Parse("workload:shop-east/shop/Deployment/other")
		if err != nil {
			t.Fatal(err)
		}
		b.stores.also = &incidents.Record{Incident: incidents.Incident{ID: "i-other", Key: k}, State: incidents.Open, Title: "kept", Policy: "automatic", Runs: runs, Opened: time.Now().Add(time.Hour)}
		records, err := b.run(t.Context(), "try", "default", "front-is-away")
		if err != nil || len(records) != 1 || len(records[0].More) != 1 {
			t.Fatalf("beside an investigation that is %s: %+v, %v", want, records, err)
		}
		if raw, _ := json.Marshal(records[0]); strings.Count(string(raw), `"ended":"`+want+`"`) != 1 {
			t.Errorf("an investigation that is %s is in no record: %s", want, raw)
		}
	}
}
