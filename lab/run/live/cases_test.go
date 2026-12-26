// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
	"k8s.io/client-go/util/jsonpath"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// standIn names, in the environment, the directory of an estate that stands for the shop and its host. This
// test binary is then the programs that the scripts of the cases call: no cluster, no Git and no machine is
// there, and the scripts run as they are.
const standIn = "LAB_STAND_IN"

func standsIn(args []string, out, bad io.Writer) int {
	at := os.Getenv(standIn)
	err := map[string]func(string, []string, io.Writer) error{"kubectl": kubectl, "git": git}[args[0]]
	if err == nil {
		err = func(at string, args []string, out io.Writer) error { return onHost(at, args, out) }
		args = append([]string{""}, args...)
	}
	if err := err(at, args[1:], out); err != nil {
		fmt.Fprintf(bad, "%s: %v\n", args[0], err)
		return 1
	}
	return 0
}

// kubectl answers from the file objects.json: an object by "<kind>/<name>", and the lists of the pods and the jobs.
func kubectl(at string, args []string, out io.Writer) error {
	if len(args) < 3 || args[0] != "-n" || args[1] != "shop" {
		return fmt.Errorf("not in the namespace shop: %q", args)
	}
	b, err := os.ReadFile(filepath.Join(at, "objects.json"))
	if err != nil {
		return err
	}
	var objects map[string]any
	if err := json.Unmarshal(b, &objects); err != nil {
		return err
	}
	fine := objects["fine"] == true
	switch args = args[2:]; args[0] {
	case "rollout":
		if !fine || objects[args[2]] == nil {
			return fmt.Errorf("%s does not roll out", args[2])
		}
		return nil
	case "delete":
		return note(at, "calls", strings.Join(args, " "))
	case "exec":
		i := slices.Index(args, "--")
		target, container, cmd := args[1], strings.TrimPrefix(strings.Join(args[2:i], " "), "-c "), args[i+1:]
		if cmd[0] == "true" {
			if !fine {
				return fmt.Errorf("the container does not run")
			}
			return nil
		}
		role := strings.TrimPrefix(target, "deployment/")
		if name, ok := strings.CutPrefix(target, "pod/"); ok {
			role = name[:strings.LastIndex(name, "-")]
		} else if target == "shop-db-0" {
			role = container
		}
		return shopSwitch(at, role, cmd, out)
	case "get":
	default:
		return fmt.Errorf("no command %q", args[0])
	}
	var of any
	form := ""
	for i, a := range args[1:] {
		switch {
		case a == "-o":
			form = args[i+2]
		case a == "-l":
			var items []any
			for _, p := range objects["pods"].([]any) {
				if "app="+p.(map[string]any)["metadata"].(map[string]any)["labels"].(map[string]any)["app"].(string) == args[i+2] {
					items = append(items, p)
				}
			}
			of = map[string]any{"items": items}
		case a == "jobs" && slices.Contains(args, "--sort-by=.metadata.creationTimestamp"):
			of = map[string]any{"items": objects["jobs"]}
		case strings.Contains(a, "/") && !strings.HasPrefix(a, "jsonpath="):
			of = objects[a]
		}
	}
	if of == nil {
		return fmt.Errorf("nothing is found of %q", args)
	}
	if form == "name" {
		for _, p := range of.(map[string]any)["items"].([]any) {
			fmt.Fprintf(out, "pod/%s\n", p.(map[string]any)["metadata"].(map[string]any)["name"])
		}
		return nil
	}
	expr, ok := strings.CutPrefix(form, "jsonpath=")
	if !ok {
		return fmt.Errorf("no form %q", form)
	}
	p := jsonpath.New("a").AllowMissingKeys(true) // as kubectl reads it
	if err := p.Parse(expr); err != nil {
		return err
	}
	return p.Execute(out, of)
}

// shopSwitch is the shop in a pod. It has the switches that the program gives the role.
func shopSwitch(at, role string, cmd []string, out io.Writer) error {
	b, err := os.ReadFile(os.Getenv("LAB_SHOP"))
	if err != nil {
		return err
	}
	_, of, ok := strings.Cut(string(b), "\nfunc (s *shop) "+role+"(")
	if !ok || cmd[0] != "/shop" || cmd[1] != "switch" {
		return fmt.Errorf("no role %q, or no switch: %q", role, cmd)
	}
	of, _, _ = strings.Cut(of, "\n}\n")
	var names []string
	for _, m := range regexp.MustCompile(`s\.can\("([a-z-]+)"`).FindAllStringSubmatch(of, -1) {
		names = append(names, m[1])
	}
	state := func(name string) string { return filepath.Join(at, "switch-"+name) }
	if len(cmd) == 2 {
		slices.Sort(names)
		for _, n := range names {
			_, err := os.Stat(state(n))
			fmt.Fprintf(out, "%s %s\n", n, map[bool]string{true: "on", false: "off"}[err == nil])
		}
		return nil
	}
	if !slices.Contains(names, cmd[2]) || cmd[3] != "on" && cmd[3] != "off" {
		return fmt.Errorf("%s has no switch %q", role, cmd[2:])
	}
	if cmd[3] == "on" {
		return os.WriteFile(state(cmd[2]), nil, 0o644)
	}
	if err := os.Remove(state(cmd[2])); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// git is the clone in the working directory of a script: installed has what as-installed names, and pushed
// what the server has.
func git(at string, args []string, _ io.Writer) error {
	replace := func(to, from string) error {
		if err := os.RemoveAll(to); err != nil {
			return err
		}
		return os.CopyFS(to, os.DirFS(from))
	}
	pushed := filepath.Join(at, "pushed")
	switch line := strings.Join(args, " "); {
	case strings.HasPrefix(line, "commit -qam ") || strings.HasPrefix(line, "commit -qm "):
		return note(at, "commits", args[2])
	case line == "push -q":
		return replace(pushed, "apps")
	case line == "checkout -q as-installed -- apps":
		return replace("apps", filepath.Join(at, "installed"))
	case line == "diff --cached --quiet":
		return exec.Command("diff", "-r", "apps", pushed).Run()
	}
	return fmt.Errorf("no command %q", args)
}

func note(at, name, text string) error {
	f, err := os.OpenFile(filepath.Join(at, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, text)
	return err
}

// The host has a root of its own below the directory of the estate, 20,000 MB with 4,000 MB more at /srv.
func onHost(at string, args []string, out io.Writer) error {
	state := func(name string) string { return filepath.Join(at, "is-"+name) }
	set := func(name string) error { return os.WriteFile(state(name), nil, 0o644) }
	unset := func(name string) error { _ = os.Remove(state(name)); return nil }
	is := func(name string) bool { _, err := os.Stat(state(name)); return err == nil }
	memory := func(free int) error {
		return os.WriteFile(filepath.Join(at, "root/proc/meminfo"), fmt.Appendf(nil, "MemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable: %d kB\n", free), 0o644)
	}
	line := strings.Join(args, " ")
	switch args[0] {
	case "logger":
		if len(args) != 4 || args[1] != "-t" || strings.HasPrefix(args[3], "-") {
			return fmt.Errorf("%q", args)
		}
		return note(at, "journal", args[2]+": "+args[3])
	case "df":
		total, root, srv := int64(20000), filepath.Join(at, "root"), filepath.Join(at, "root/srv")
		of := args[len(args)-1]
		if of == srv {
			total, root, srv = 4000, srv, ""
		} else if of != "/" {
			return fmt.Errorf("the host has no volume %s", of)
		}
		used := int64(1000)
		if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || p == srv {
				return errOr(err, fs.SkipDir)
			}
			if i, err := d.Info(); err == nil && d.Type().IsRegular() {
				used += i.Size() >> 20
			}
			return nil
		}); err != nil {
			return err
		}
		if slices.Contains(args, "--output=avail") && slices.Contains(args, "-B1M") {
			fmt.Fprintf(out, "Avail\n%d\n", total-used)
		} else if slices.Contains(args, "--output=pcent") {
			fmt.Fprintf(out, "Use%%\n %d%%\n", used*100/total)
		}
		return nil
	case "fallocate":
		m, err := strconv.ParseInt(strings.TrimSuffix(args[2], "M"), 10, 64)
		if err != nil || args[1] != "-l" || !strings.HasSuffix(args[2], "M") {
			return fmt.Errorf("%q", args)
		}
		f, err := os.Create(args[3])
		if err != nil {
			return err
		}
		defer f.Close()
		return f.Truncate(m << 20) // with holes, so it takes no room here
	case "systemd-run":
		for i, a := range args {
			if a == "-c" { // the program is not run, and has to be one
				check := []string{"sh", "-n", "-c", args[i+1]}
				if args[i-1] == "python3" {
					check = []string{"python3", "-I", "-c", "import sys; compile(sys.argv[1], 'a', 'exec')", args[i+1]}
				}
				if b, err := exec.Command(check[0], check[1:]...).CombinedOutput(); err != nil {
					return fmt.Errorf("%s: %s", args[i-1], b)
				}
			}
			if unit, ok := strings.CutPrefix(a, "--unit="); ok {
				if err := set(unit); err != nil {
					return err
				}
			}
		}
		return memory(50)
	case "systemctl":
		unit := strings.TrimSuffix(args[2], ".service")
		if line == "systemctl restart chronyd.service" {
			b, err := os.ReadFile(filepath.Join(at, "root/etc/chrony.conf"))
			if err != nil || strings.Contains(string(b), "refclock PHC /dev/ptp0") {
				return errOr(err, unset("adrift"))
			}
			return set("adrift")
		}
		if args[1] != "stop" || !is(unit) {
			return fmt.Errorf("%s is not loaded", unit)
		}
		_ = unset(unit)
		return memory(600)
	case "date":
		if args[1] == "-s" {
			return nil
		}
		b, err := exec.Command("/bin/date", args[1:]...).Output()
		_, _ = out.Write(b)
		return err
	case "chronyc":
		if args[1] == "tracking" {
			fmt.Fprintf(out, "Leap status     : %s\n", map[bool]string{true: "Not synchronised", false: "Normal"}[is("adrift")])
		} else if is("adrift") {
			return fmt.Errorf("the clock is not synchronised")
		}
		return nil
	}
	srv := filepath.Join(at, "root/srv")
	switch line {
	case "mount -o remount,ro " + srv:
		return set("frozen")
	case "mount -o remount,rw " + srv:
		return unset("frozen")
	case "findmnt -no OPTIONS " + srv:
		fmt.Fprintln(out, map[bool]string{true: "ro,relatime,seclabel", false: "rw,relatime,seclabel"}[is("frozen")])
		return nil
	case "nmcli device disconnect site0":
		return set("unlinked")
	case "nmcli device connect site0":
		return unset("unlinked")
	case "ip -4 addr show dev site0":
		if !is("unlinked") {
			fmt.Fprintln(out, "    inet 192.0.2.15/24 scope global site0")
		}
		return nil
	case "nft add table inet site_out", "nft add chain inet site_out leaves { type filter hook output priority 0; policy accept; }":
		return nil
	case "nft add rule inet site_out leaves tcp dport 9443 drop":
		return set("shut")
	case "nft list table inet site_out", "nft delete table inet site_out":
		if !is("shut") {
			return fmt.Errorf("no such table")
		}
		if args[1] == "delete" {
			return unset("shut")
		}
		fmt.Fprintln(out, "tcp dport 9443 drop")
		return nil
	}
	return fmt.Errorf("no command %q", args)
}

func errOr(err, or error) error {
	if err != nil {
		return err
	}
	return or
}

// play is an estate of stand-ins for one case.
type play struct {
	*testing.T
	eval.Case
	at  string // the directory of the estate
	env []string
}

func newPlay(t *testing.T, c eval.Case) *play {
	p := &play{T: t, Case: c, at: t.TempDir()}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kubectl", "git", "logger", "df", "fallocate", "systemd-run", "systemctl", "date", "chronyc", "mount", "findmnt", "nmcli", "ip", "nft"} {
		put(t, filepath.Join(p.at, "bin", name), "#!/bin/sh\nexec '"+self+"' "+name+" \"$@\"\n", 0o755)
	}
	put(t, filepath.Join(p.at, "bin/sleep"), "#!/bin/sh\nexec /bin/sleep 0.02\n", 0o755)
	shop, err := filepath.Abs("../../app/roles.go")
	if err != nil {
		t.Fatal(err)
	}
	p.env = append(os.Environ(), standIn+"="+p.at, "LAB_SHOP="+shop, "PATH="+filepath.Join(p.at, "bin")+":"+os.Getenv("PATH"))
	apps := os.DirFS("../../estate/apps")
	for _, dir := range []string{"installed", "pushed", "work/apps"} {
		if err := os.CopyFS(filepath.Join(p.at, dir), apps); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(p.at, "root/etc/chrony.conf"), "refclock PHC /dev/ptp0 poll 2\n", 0o644)
	put(t, filepath.Join(p.at, "root/etc/aiops-agent/agent.env"), "AIOPS_AGENT_ID=default.1\nAIOPS_EDGE_URL=https://edge.shop.example:9443\n", 0o644)
	put(t, filepath.Join(p.at, "root/proc/meminfo"), "MemTotal: 1000 kB\nMemAvailable: 600 kB\n", 0o644)
	put(t, filepath.Join(p.at, "root/srv/www/index.html"), "catalogue\n", 0o644)
	if err := os.MkdirAll(filepath.Join(p.at, "root/var/log"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// ofHost are the paths of the host that a script names.
var ofHost = regexp.MustCompile(`(^|[\s"'=(])(/(?:srv|etc|var|proc)\b)`)

// ends runs a script and says whether it ended well within its time.
func (p *play) ends(s eval.Script, within time.Duration) (bool, string) {
	p.Helper()
	text := read1(p, filepath.Join("../../eval/cases", p.ID, s.Run))
	if p.Path == "host" {
		text = ofHost.ReplaceAllString(text, "${1}"+p.at+"/root${2}")
	}
	ctx, cancel := context.WithTimeout(p.Context(), within)
	defer cancel()
	c := exec.CommandContext(ctx, "sh", "-s")
	c.Dir, c.Env = filepath.Join(p.at, "work"), p.env
	var said bytes.Buffer
	err := command(ctx, c, text, &said)
	return err == nil, said.String()
}

func (p *play) must(what string, s eval.Script) {
	p.Helper()
	if ok, said := p.ends(s, time.Minute); !ok {
		p.Fatalf("%s: %s does not end well: %s", what, s.Run, said)
	}
}

func (p *play) mustNot(what string, s eval.Script) {
	p.Helper()
	if ok, _ := p.ends(s, 400*time.Millisecond); ok {
		p.Fatalf("%s: %s ends well", what, s.Run)
	}
}

type object = map[string]any

// manifests are the objects of a tree, by "<kind>/<name>" as a script spells it.
func manifests(t testing.TB, tree string) object {
	t.Helper()
	out := object{}
	files, _ := filepath.Glob(filepath.Join(tree, "shop/*.yaml"))
	for _, f := range files {
		d := yaml.NewDecoder(strings.NewReader(read1(t, f)))
		for {
			var o object
			if err := d.Decode(&o); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			if m, ok := o["metadata"].(object); ok {
				out[strings.ToLower(o["kind"].(string))+"/"+m["name"].(string)] = o
			}
		}
	}
	return out
}

// cluster writes what the API server has once the tree is applied: every copy at work, and the last job
// done; or what is broken by the case.
func (p *play) cluster(broken bool) {
	p.Helper()
	all := manifests(p, filepath.Join(p.at, "pushed"))
	var pods []any
	for name, o := range maps.Clone(all) {
		kind, app, _ := strings.Cut(name, "/")
		if kind != "deployment" && kind != "statefulset" {
			continue
		}
		n := o.(object)["spec"].(object)["replicas"].(int)
		o.(object)["status"] = object{"readyReplicas": n, "updatedReplicas": n}
		for i := range n {
			pod := object{"metadata": object{"name": fmt.Sprintf("%s-%d", app, i), "labels": object{"app": app}}, "status": object{
				"conditions": []any{object{"type": "PodScheduled", "status": "True"}}, "containerStatuses": []any{object{"state": object{"running": object{}}}}}}
			pods = append(pods, pod)
		}
	}
	job := func(how string) any {
		return object{"metadata": object{}, "status": object{"conditions": []any{object{"type": map[string]string{"Failed": "FailureTarget", "Complete": "SuccessCriteriaMet"}[how], "status": "True"}, object{"type": how, "status": "True"}}}}
	}
	jobs := []any{job("Failed"), job("Complete")}
	all["pods"], all["fine"] = pods, !broken
	if broken && p.Path != "host" {
		breaks(p, all, func() { jobs = append(jobs, job("Failed")) })
	}
	all["jobs"] = jobs
	b, err := json.Marshal(all)
	if err != nil {
		p.Fatal(err)
	}
	put(p, filepath.Join(p.at, "objects.json"), string(b), 0o644)
}

// breaks is what a cluster has of each case once its fault took hold, by the documentation of Kubernetes.
func breaks(p *play, all object, jobFails func()) {
	pod := func(app string) object {
		for _, x := range all["pods"].([]any) {
			if m := x.(object); m["metadata"].(object)["labels"].(object)["app"] == app {
				return m["status"].(object)
			}
		}
		panic(app)
	}
	waits := func(app, reason string) {
		pod(app)["containerStatuses"] = []any{object{"state": object{"waiting": object{"reason": reason}}}}
	}
	status := func(name string) object { return all[name].(object)["status"].(object) }
	switch p.ID {
	case "checkout-bad-image":
		waits("checkout", "ImagePullBackOff")
	case "orders-wrong-database", "orders-small-memory", "orders-early-liveness":
		waits("orders", "CrashLoopBackOff")
	case "worker-unknown-flag":
		waits("worker", "CrashLoopBackOff")
	case "database-bad-setting":
		waits("shop-db", "CrashLoopBackOff")
	case "orders-readiness-path":
		all["deployment/orders"].(object)["status"] = object{"readyReplicas": 2, "updatedReplicas": 1, "unavailableReplicas": 1}
	case "checkout-no-room":
		pod("checkout")["conditions"] = []any{object{"type": "PodScheduled", "status": "False", "reason": "Unschedulable"}}
	case "report-old-table", "report-shop-closed", "orders-hold-connections":
		jobFails()
	case "database-volume-full":
		delete(status("statefulset/shop-db"), "readyReplicas")
	case "worker-stands-still", "worker-stock-take":
		delete(status("deployment/worker"), "readyReplicas")
	default:
		p.Fatalf("nobody wrote what the cluster has of %s", p.ID)
	}
}

// TestEachCaseBreaksAndHeals: the scripts of each of the 24 cases run against stand-ins of the programs that
// they call. The fault is not there before it, takes hold, and is gone after it, and each script says so.
// What a commit changes is the workload that the truth names. Whether the fault makes its alert is for the
// first run on the estate to show.
func TestEachCaseBreaksAndHeals(t *testing.T) {
	set, err := eval.Load(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for id, c := range set.Cases {
		n[c.Target]++
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			p := newPlay(t, c)
			p.cluster(false)
			p.must("before the case", c.Healed)
			p.mustNot("before the case", c.TookHold)

			p.must("the case", c.Inject)
			if c.Path == "git" {
				was, now := manifests(t, filepath.Join(p.at, "installed")), manifests(t, filepath.Join(p.at, "pushed"))
				var changed []string
				for name := range was {
					if !reflect.DeepEqual(was[name], now[name]) {
						changed = append(changed, name)
					}
				}
				parts := strings.Split(set.Truth[id].RootCause, "/")
				if want := strings.ToLower(parts[2]) + "/" + parts[3]; !slices.Equal(changed, []string{want}) || len(was) != len(now) {
					t.Errorf("the commit changes %q, and the truth names %s", changed, want)
				}
			}
			p.cluster(true)
			p.must("with the fault", c.TookHold)
			p.mustNot("with the fault", c.Healed)

			if id == "database-bad-setting" { // it waits for the controller, which has read the tree by then
				put(t, filepath.Join(p.at, "objects.json"), strings.ReplaceAll(read1(t, filepath.Join(p.at, "objects.json")), "2TB", "32MB"), 0o644)
			}
			p.must("the end of the case", c.Heal)
			p.cluster(false)
			p.must("after the case", c.Healed)
			p.mustNot("after the case", c.TookHold)
			p.must("a second time", c.Heal) // as a reading does that finds an estate half healed
			if d := exec.Command("diff", "-r", filepath.Join(p.at, "installed"), filepath.Join(p.at, "pushed")); d.Run() != nil {
				t.Error("the tree is not what was installed")
			}
			if id == "database-bad-setting" && !strings.Contains(read1(t, filepath.Join(p.at, "calls")), "delete pod shop-db-0") {
				t.Error("the pod that never became ready is left")
			}
			// Where nothing is broken, the estate says itself that it was planned.
			if c.Target == "none" && c.Path == "host" && !strings.Contains(read1(t, filepath.Join(p.at, "journal")), "as announced") {
				t.Error("nothing says that it was planned")
			}
		})
	}
	if want := map[string]int{"workload": 12, "host": 8, "none": 4}; !maps.Equal(n, want) {
		t.Errorf("the cases have the targets %v, want %v", n, want)
	}
}

// Each rule of a truth is one that ships, on the kind of thing that the case breaks, and the window begins
// no earlier than the time for which the rule holds its condition.
func TestEachTruthNamesAShippedRule(t *testing.T) {
	type rule struct {
		For    time.Duration `yaml:"for"`
		Labels map[string]string
	}
	rules := map[string]time.Duration{}
	files, _ := filepath.Glob("../../../dist/bundles/aiops-stack/rules/*.yaml")
	for _, f := range files {
		var in struct{ Groups []struct{ Rules []rule } }
		if err := yaml.Unmarshal([]byte(read1(t, f)), &in); err != nil {
			t.Fatal(err)
		}
		for _, g := range in.Groups {
			for _, r := range g.Rules {
				rules[r.Labels["rule_id"]] = r.For
			}
		}
	}
	if len(rules) != 15 {
		t.Fatalf("%d rules ship: %v", len(rules), rules)
	}
	set, err := eval.Load(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for id, truth := range set.Truth {
		holds, ok := rules[truth.Rule]
		c := set.Cases[id]
		on := map[bool]string{true: "host-", false: "workload-"}[c.Path == "host"]
		if !ok || !strings.HasPrefix(truth.Rule, on) {
			t.Errorf("%s: the rule %s does not ship, or is not of its target", id, truth.Rule)
		}
		// A crash loop or a container that fails is seen after some of the time went by.
		if slack := 4 * time.Minute; truth.FirstAlert.From < holds-slack || truth.FirstAlert.From > holds+5*time.Minute || truth.FirstAlert.To < holds+3*time.Minute {
			t.Errorf("%s: the window %v of a rule that holds for %s", id, truth.FirstAlert, holds)
		}
		if truth.FirstAlert.To > 70*time.Minute {
			t.Errorf("%s: the runner waits 70 minutes for an alert, and the window ends after %s", id, truth.FirstAlert.To)
		}
		used[truth.Rule] = true
	}
	if len(used) < 8 {
		t.Errorf("the cases use the rules %v alone", used)
	}
}
