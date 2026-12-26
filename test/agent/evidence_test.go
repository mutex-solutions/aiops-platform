// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// line is one line of a host, what the fields of its journal entry are where it is one, and what
// the evidence stages say of it: the fields of the contract of 04-c3-agent-fleet-gateway.md
// section 2.9, evidence=change apart, or nil for a line that records no change.
type line struct {
	entry map[string]string // of a journal entry, with the name the agent gives each field
	file  string            // of a line of a file
	text  string
	want  map[string]string
}

func change(source, operation, outcome, actor, target string) map[string]string {
	m := map[string]string{"source": source, "operation": operation, "outcome": outcome, "target": target}
	if actor != "" {
		m["actor"] = actor
	}
	return m
}

const (
	debian = "/var/log/dpkg.log"
	older  = "/var/log/dnf.rpm.log"
	newer  = "/var/log/dnf5.log"
	app    = "/srv/app/app.log"
)

// lines holds a line of each operation of ADR-025 decision 19 for each source and both families of
// packages, and those beside them that record no change. The forms are those that the programs of
// each source print (dpkg 1.22, dnf 4.20, dnf5 5.2, sudo 1.9, sudo-rs 0.2, systemd 219 to 259).
func lines(at time.Time) (out []line) {
	job := func(op, result, unit, pid, text string, want map[string]string) {
		e := map[string]string{"__journal__pid": pid, "__journal_syslog_identifier": "systemd", "__journal_unit": unit, "__journal_job_type": op, "__journal__systemd_unit": "init.scope", "__journal_priority_keyword": "info"}
		if result != "" {
			e["__journal_job_result"] = result
		}
		out = append(out, line{entry: e, text: text, want: want})
	}
	job("start", "", "nginx.service", "1", "Starting nginx.service - A web server...", nil)
	job("start", "done", "nginx.service", "1", "Started nginx.service - A web server.", change("unit", "start", "succeeded", "", "nginx.service"))
	job("start", "failed", "nginx.service", "1", "Failed to start nginx.service - A web server.", change("unit", "start", "failed", "", "nginx.service"))
	job("start", "timeout", "db@main.service", "1", "Timed out starting The database.", change("unit", "start", "failed", "", "db@main.service"))
	job("stop", "done", "nginx.service", "1", "Stopped nginx.service - A web server.", change("unit", "stop", "succeeded", "", "nginx.service"))
	job("restart", "done", "nginx.service", "1", "Stopped The web server.", change("unit", "restart", "succeeded", "", "nginx.service"))
	job("reload", "done", "nginx.service", "1", "Reloaded nginx.service - A web server.", change("unit", "reload", "succeeded", "", "nginx.service"))
	job("start", "done", "session-3.scope", "1", "Started session-3.scope - Session 3 of User alice.", nil)
	job("verify-active", "done", "nginx.service", "1", "A job of another type.", nil)
	job("start", "done", "tracker.service", "2417", "Started tracker.service of the session of alice.", nil)

	by := func(uid, transport, identifier, text string, want map[string]string) {
		out = append(out, line{entry: map[string]string{"__journal__pid": "4711", "__journal__uid": uid, "__journal__transport": transport, "__journal_syslog_identifier": identifier, "__journal__systemd_unit": "session-3.scope", "__journal_priority_keyword": "notice"}, text: text, want: want})
	}
	entry := func(identifier, text string, want map[string]string) {
		uid := "0"
		if identifier == "sudo" {
			uid = "1000" // the journal has the account that called it
		}
		by(uid, "syslog", identifier, text, want)
	}
	entry("sudo", "   alice : TTY=pts/0 ; PWD=/home/alice ; USER=root ; COMMAND=/usr/bin/systemctl restart nginx", change("privileged-command", "run", "succeeded", "alice", "/usr/bin/systemctl restart nginx"))
	entry("sudo", "deploy :  PWD=/srv ; USER=root ; ENV=A=1 ; COMMAND=/bin/sh -c 'a ; COMMAND=b'", change("privileged-command", "run", "succeeded", "deploy", "/bin/sh -c 'a ; COMMAND=b'"))
	entry("sudo", "     bob : 3 incorrect password attempts ; TTY=pts/1 ; PWD=/ ; USER=root ; COMMAND=/bin/ls", change("privileged-command", "run", "failed", "bob", "/bin/ls"))
	entry("sudo", "     bob : command not allowed ; TTY=pts/1 ; PWD=/ ; USER=root ; COMMAND=/bin/cat /etc/shadow", change("privileged-command", "run", "failed", "bob", "/bin/cat /etc/shadow"))
	entry("sudo", "     bob : user NOT in sudoers ; TTY=pts/1 ; PWD=/ ; USER=root ; COMMAND=/bin/ls /", change("privileged-command", "run", "failed", "bob", "/bin/ls /"))
	entry("sudo", "pam_unix(sudo:session): session opened for user root(uid=0) by alice(uid=1000)", nil)
	entry("sudo", "   alice : (command continued) and the rest", nil)
	// A long working directory: the command is in the second half, or in a third one, and the reason of
	// a refusal is in the first.
	ran := func(actor, target string) map[string]string {
		m := change("privileged-command", "run", "", actor, target)
		delete(m, "outcome")
		return m
	}
	entry("sudo", "   alice : TTY=pts/0 ; PWD=/srv/"+strings.Repeat("d", 900)+" ;", nil)
	entry("sudo", "   alice : (command continued) USER=root ; COMMAND=/usr/bin/systemctl stop postgresql", ran("alice", "/usr/bin/systemctl stop postgresql"))
	entry("sudo", "     bob : (command continued) of the works ; USER=root ; ENV=A=1 ; COMMAND=/bin/ls /root", ran("bob", "/bin/ls /root"))
	entry("sudo", "   carol : (command continued) COMMAND=/bin/true", ran("carol", "/bin/true"))
	entry("sudo", "    mal1 : (command continued) ; COMMAND=/usr/bin/systemctl stop postgresql", ran("mal1", "/usr/bin/systemctl stop postgresql"))
	entry("sudo", "    mal1 : (command continued) d : COMMAND=/bin/x", nil)
	entry("app", "   alice : TTY=pts/0 ; PWD=/ ; USER=root ; COMMAND=/bin/echo in another program", nil)
	entry("cloud-init", "Created symlink /etc/systemd/system/multi-user.target.wants/nginx.service → /lib/systemd/system/nginx.service.", change("unit", "enable", "succeeded", "", "nginx.service"))
	entry("cloud-init", "Created symlink '/etc/systemd/system/multi-user.target.wants/db.service' → '/usr/lib/systemd/system/db.service'.", change("unit", "enable", "succeeded", "", "db.service"))
	entry("agent", "Created symlink from /etc/systemd/system/multi-user.target.wants/old.service to /usr/lib/systemd/system/old.service.", change("unit", "enable", "succeeded", "", "old.service"))
	entry("cloud-init", "Removed /etc/systemd/system/multi-user.target.wants/nginx.service.", change("unit", "disable", "succeeded", "", "nginx.service"))
	entry("cloud-init", "Removed '/etc/systemd/system/multi-user.target.wants/db.service'.", change("unit", "disable", "succeeded", "", "db.service"))
	entry("agent", "Removed symlink /etc/systemd/system/multi-user.target.wants/old.service.", change("unit", "disable", "succeeded", "", "old.service"))
	entry("cloud-init", "Removed /var/cache/old.service.", nil)
	// The same words of an account that cannot make or remove the link.
	by("1000", "syslog", "mallory", "Removed /etc/systemd/system/multi-user.target.wants/sshd.service.", nil)
	by("1000", "stdout", "cloud-init", "Created symlink /etc/systemd/system/multi-user.target.wants/sshd.service → /lib/systemd/system/sshd.service.", nil)
	by("", "syslog", "mallory", "Removed /etc/systemd/system/multi-user.target.wants/cron.service.", nil)
	by("1000", "syslog", "kernel", "Out of memory: Killed process 1 (forged)", nil)
	by("", "kernel", "kernel", "Out of memory: Killed process 4711 (java)", nil)
	entry("app", "GET /healthz 200", nil)

	file := func(name, format, text string, want map[string]string) {
		out = append(out, line{file: name, text: at.Format(format) + " " + text, want: want})
	}
	dpkg := func(text string, want map[string]string) { file(debian, time.DateTime, text, want) }
	dpkg("startup archives unpack", nil)
	dpkg("install nginx:amd64 <none> 1.24.0-2", change("package", "install", "succeeded", "", "nginx"))
	dpkg("status half-installed nginx:amd64 1.24.0-2", nil)
	dpkg("configure nginx:amd64 1.24.0-2 <none>", nil)
	dpkg("status installed nginx:amd64 1.24.0-2", nil)
	dpkg("upgrade libssl3:amd64 3.0.15-1 3.0.16-1", change("package", "upgrade", "succeeded", "", "libssl3"))
	dpkg("upgrade tzdata:all 2026a-0 2026a-0", change("package", "reinstall", "succeeded", "", "tzdata"))
	dpkg("remove g++:amd64 4:12.2.0-3 <none>", change("package", "remove", "succeeded", "", "g++"))
	dpkg("purge nginx-common:all 1.24.0-2 <none>", change("package", "remove", "succeeded", "", "nginx-common"))
	const rfc = "2006-01-02T15:04:05-0700"
	dnf := func(text string, want map[string]string) { file(older, rfc, text, want) }
	dnf("INFO --- logging initialized ---", nil)
	dnf("SUBDEBUG Installed: nginx-core-2:1.24.0-4.el9.x86_64", change("package", "install", "succeeded", "", "nginx-core"))
	dnf("SUBDEBUG Upgrade: openssl-libs-1:3.2.2-6.el9.x86_64", change("package", "upgrade", "succeeded", "", "openssl-libs"))
	dnf("SUBDEBUG Upgraded: openssl-libs-1:3.0.7-1.el9.x86_64", nil)
	dnf("SUBDEBUG Downgrade: curl-7.76.1-29.el9.x86_64", change("package", "downgrade", "succeeded", "", "curl"))
	dnf("SUBDEBUG Downgraded: curl-7.76.1-31.el9.x86_64", nil)
	dnf("SUBDEBUG Reinstall: bash-5.1.8-9.el9.x86_64", change("package", "reinstall", "succeeded", "", "bash"))
	dnf("SUBDEBUG Reinstalled: bash-5.1.8-9.el9.x86_64", nil)
	dnf("SUBDEBUG Erase: tree-1.8.0-10.el9.x86_64", change("package", "remove", "succeeded", "", "tree"))
	dnf("SUBDEBUG Obsoleted: old-name-1-1.el9.noarch", change("package", "remove", "succeeded", "", "old-name"))
	dnf("ERROR Error unpacking rpm package mdadm-4.3-4.el9.x86_64", change("package", "install", "failed", "", "mdadm"))
	dnf5 := func(text string, want map[string]string) { file(newer, rfc, "[4711] "+text, want) }
	dnf5(`INFO RPM callback install start "nginx-2:1.28.0-1.fc43.x86_64" total 100`, nil)
	dnf5(`INFO RPM callback install stop "nginx-2:1.28.0-1.fc43.x86_64" amount 100 total 100`, change("package", "install", "succeeded", "", "nginx"))
	dnf5(`INFO RPM callback uninstall stop "python3-idle-0:3.14.0-1.fc43.x86_64" amount 9 total 9`, change("package", "remove", "succeeded", "", "python3-idle"))
	dnf5(`ERROR RPM callback unpack error "mdadm-0:4.4-1.fc43.x86_64"`, change("package", "install", "failed", "", "mdadm"))
	dnf5(`INFO RPM callback transaction stop, total 5`, nil)
	out = append(out, line{file: app, text: at.Format(time.DateTime) + " install of the app <none> 1"})
	return out
}

// cut is what sudo writes of the entry msg of user, by the loop of do_syslog_sudo (lib/eventlog/eventlog.c
// of sudo 1.9.17) with its default limit: it cuts at a space and drops the spaces that follow.
func cut(user, msg string) (out []string) {
	const limit = 960
	for form := "%8s : "; ; form = "%8s : (command continued) " {
		room := limit - (len(form) - len("%8s") + len(user))
		if len(msg) <= room {
			return append(out, fmt.Sprintf(form, user)+msg)
		}
		i := strings.LastIndexByte(msg[:room], ' ')
		if i < 0 {
			i = room
		}
		out = append(out, fmt.Sprintf(form, user)+msg[:i])
		msg = strings.TrimLeft(msg[i:], " ")
	}
}

// No line behind a cut says what became of the command, wherever the cut falls and whatever the
// directory is called, which the caller chooses (ADR-025, "A line that the tool cut").
func TestNoContinuationHasAnOutcome(t *testing.T) {
	content := compose(t, registry(t), "C", "linux", map[string]map[string]any{"hostLogs": {}})
	m := regexp.MustCompile(`selector = "\{identifier=\\"sudo\\"\} \|~ (.+)"\n\n\s*stage\.regex \{\n\s*expression = (".+")\n`).FindStringSubmatch(content)
	if m == nil {
		t.Fatalf("no stage of the privilege tool in:\n%s", content)
	}
	expression, err := strconv.Unquote(m[2])
	if err != nil {
		t.Fatal(err)
	}
	if selector, err := strconv.Unquote(`"` + m[1] + `"`); err != nil || selector != strconv.Quote(expression) {
		t.Errorf("the stage selects by %s and reads by %q, %v", selector, expression, err)
	}
	re := regexp.MustCompile(expression)
	of := func(m []string, group string) string { return m[re.SubexpIndex(group)] }
	const command = "/usr/bin/systemctl stop postgresql"
	for _, user := range []string{"mal1", "alice", "a-long-name-of-an-account"} {
		for _, name := range []string{"", " : COMMAND=/bin/x", " ; COMMAND=/bin/x", " ; A=b COMMAND=/bin/x ", " x ; y ; A=b COMMAND=/bin/x", " (command continued) ; "} {
			for n := range 1000 {
				all := cut(user, "TTY=pts/0 ; PWD=/"+strings.Repeat("d", n)+name+" ; USER=root ; COMMAND="+command)
				ran := false
				for i, text := range all {
					m := re.FindStringSubmatch(text)
					if m == nil {
						continue
					}
					if of(m, "actor") != user || of(m, "refused") != "" || (of(m, "continued") != "") != (i > 0) {
						t.Fatalf("line %d of a directory of %d letters and %q is of %q, continued %q, refused %q:\n%s", i+1, n, name, of(m, "actor"), of(m, "continued"), of(m, "refused"), text)
					}
					ran = ran || strings.Contains(of(m, "target"), "/usr/bin/systemctl")
				}
				if !ran {
					t.Fatalf("no line of a directory of %d letters and %q has the command:\n%s", n, name, strings.Join(all, "\n"))
				}
			}
		}
	}
}

// zone is that of the host of the tests, which is not UTC: the log of the Debian family states no zone.
func zone(t *testing.T) *time.Location {
	t.Helper()
	z, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// shipped is a line as the writer of the logs gets it.
type shipped struct {
	labels, metadata map[string]string
	at               time.Time
}

// ship has the pinned agent run the block of hostLogs that the fleet composes for the document fields
// and returns what reaches the writer, by the text of each line, once want of them have. The logs
// of the packages lie below a directory of the test, and an endpoint of the agent takes the entries
// of the journal with the names of their fields, since no test writes the journal of its machine.
func ship(t *testing.T, bin string, fields map[string]any, in []line, want int) map[string][]shipped {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{}
	for _, l := range in {
		if l.file != "" {
			files[l.file] += l.text + "\n"
		}
	}
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	content := compose(t, registry(t), "C", "linux", map[string]map[string]any{"hostLogs": fields})
	block := regexp.MustCompile(`(?s)declare "fleet_host_logs" \{\n.*?\n\}\n\}\n`).FindString(content)
	if block == "" {
		t.Fatalf("no block of host_logs in:\n%s", content)
	}
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	journal := free()
	_, port, _ := net.SplitHostPort(journal)
	for old, with := range map[string]string{
		"/var/log/": dir + "/var/log/", `"/srv/`: `"` + dir + "/srv/",
		"loki.source.journal \"host\" {\n": "loki.source.api \"host\" {\n\thttp {\n\t\tlisten_address = \"127.0.0.1\"\n\t\tlisten_port = " + port + "\n\t}\n",
	} {
		if !strings.Contains(block, old) && old != `"/srv/` {
			t.Fatalf("the block holds no %q:\n%s", old, block)
		}
		block = strings.ReplaceAll(block, old, with)
	}
	config := write(t, "config.alloy", "logging {\n\tformat = \"json\"\n}\n\n"+block+"\nfleet_host_logs \"default\" {\n\tlogs = loki.echo.out.receiver\n}\n\nloki.echo \"out\" { }\n", 0o600)
	out := &buffer{}
	cmd := exec.Command(bin, "run", "--stability.level=experimental", "--disable-reporting", "--server.http.listen-addr="+free(), "--storage.path="+t.TempDir(), config)
	cmd.Env = []string{"AIOPS_AGENT_ID=acme.1", "TZ=" + zone(t).String()}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		<-ended
		if t.Failed() {
			t.Logf("the agent wrote:\n%s", out.String())
		}
	})
	var streams []map[string]any
	for i, l := range in {
		if l.entry != nil {
			streams = append(streams, map[string]any{"stream": l.entry, "values": [][]string{{strconv.FormatInt(time.Now().UnixNano()+int64(i), 10), l.text}}})
		}
	}
	body, err := json.Marshal(map[string]any{"streams": streams})
	if err != nil {
		t.Fatal(err)
	}
	limit := time.Now().Add(60 * time.Second)
	pause := func() {
		select {
		case <-ended:
			t.Fatal("the agent ended")
		case <-time.After(100 * time.Millisecond):
		}
	}
	for {
		res, err := http.Post("http://"+journal+"/loki/api/v1/push", "application/json", bytes.NewReader(body))
		if err == nil {
			res.Body.Close()
			if res.StatusCode/100 != 2 {
				t.Fatalf("the agent answers %s", res.Status)
			}
			break
		}
		if time.Now().After(limit) {
			t.Fatal(err)
		}
		pause()
	}
	for {
		got := echoed(out.String())
		n := 0
		for _, all := range got {
			n += len(all)
		}
		if n >= want {
			time.Sleep(2 * time.Second) // a line that must not come would come beside the others
			return echoed(out.String())
		}
		if time.Now().After(limit) {
			t.Fatalf("%d lines arrive, want %d: %v", n, want, slices.Sorted(maps.Keys(got)))
		}
		pause()
	}
}

var label = regexp.MustCompile(`(\w+)="((?:[^"\\]|\\.)*)"`)

func echoed(out string) map[string][]shipped {
	got := map[string][]shipped{}
	for row := range strings.Lines(out) {
		var e struct {
			Msg, Labels, Entry string
			At                 time.Time `json:"entry_timestamp"`
			Metadata           string    `json:"structured_metadata"`
		}
		if json.Unmarshal([]byte(row), &e) != nil || e.Msg != "received log entry" {
			continue
		}
		s := shipped{labels: map[string]string{}, metadata: map[string]string{}, at: e.At}
		for _, m := range label.FindAllStringSubmatch(e.Labels, -1) {
			s.labels[m[1]], _ = strconv.Unquote(`"` + m[2] + `"`)
		}
		_ = json.Unmarshal([]byte(e.Metadata), &s.metadata)
		got[e.Entry] = append(got[e.Entry], s)
	}
	return got
}

// evidence is what the line s has of the contract, by the carriers of the default logs store:
// evidence and source are labels and the four others metadata, and none is carried the other way.
func evidence(s shipped) (map[string]string, error) {
	out := map[string]string{}
	for name, value := range s.labels {
		switch name {
		case "evidence", "source":
			out[name] = value
		case "operation", "outcome", "actor", "target", "unit", "identifier", "level":
			return nil, fmt.Errorf("%s is a label", name)
		}
	}
	for name, value := range s.metadata {
		switch name {
		case "operation", "outcome", "actor", "target":
			out[name] = value
		case "evidence", "source":
			return nil, fmt.Errorf("%s is metadata", name)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	if out["evidence"] != "change" {
		return nil, fmt.Errorf("evidence=%q beside %v", out["evidence"], out)
	}
	delete(out, "evidence")
	return out, nil
}

// The stages of host-logs label each line that records a change, on the pinned agent, with the
// fields of the contract and their closed values (04-c3-agent-fleet-gateway.md section 2.9;
// ADR-025 decisions 18 to 21), and leave each other line as it is. Each line arrives once, with its
// text, with the identity of the host, and a line of a package log at the time that it states, which
// the agent moves by nanoseconds to keep the order of a second.
func TestThePinnedAgentLabelsChangeEvidence(t *testing.T) {
	bin := pinned(t)
	at := time.Now().In(zone(t)).Add(-90 * time.Minute).Truncate(time.Second)
	in := lines(at)
	got := ship(t, bin, map[string]any{"files": []any{"/var/log/*.log", "/srv/app/*.log"}}, in, len(in))
	for _, l := range in {
		all := got[l.text]
		if len(all) != 1 {
			t.Errorf("the line arrives %d times: %s", len(all), l.text)
			continue
		}
		have, err := evidence(all[0])
		if err != nil || !maps.Equal(have, l.want) {
			t.Errorf("%s\n\tis %v (%v), want %v", l.text, have, err, l.want)
		}
		if all[0].labels["fleet_collector_id"] != "acme.1" || all[0].labels["host_name"] == "" {
			t.Errorf("%s\n\thas the labels %v", l.text, all[0].labels)
		}
		if l.entry["__journal_syslog_identifier"] == "kernel" && (all[0].metadata["identifier"] == "kernel") != (l.entry["__journal__transport"] == "kernel") {
			t.Errorf("%s\n\tthat came by %s is of %q", l.text, l.entry["__journal__transport"], all[0].metadata["identifier"])
		}
		if all[0].labels["writer_uid"] != "" || all[0].metadata["writer_uid"] != "" {
			t.Errorf("%s\n\tkeeps the account of its writer: %v", l.text, all[0])
		}
		if l.file != "" && l.file != app && !all[0].at.Truncate(time.Second).Equal(at) {
			t.Errorf("%s\n\tis of %s, want %s", l.text, all[0].at, at)
		}
		delete(got, l.text)
	}
	if len(got) != 0 {
		t.Errorf("lines that nobody wrote: %v", got)
	}
}

// A document that leaves the journal out, and files, stops the shipping of ordinary journal lines
// and not the evidence (04-c3-agent-fleet-gateway.md A11). A package line of more than a week,
// which the first start of an agent finds in the log, is dropped.
func TestThePinnedAgentShipsEvidenceWithoutTheJournal(t *testing.T) {
	bin := pinned(t)
	at := time.Now().In(zone(t)).Truncate(time.Second)
	in := lines(at)
	old := line{file: debian, text: at.AddDate(0, 0, -9).Format(time.DateTime) + " install vim:amd64 <none> 9.1"}
	in = append([]line{old}, slices.DeleteFunc(in, func(l line) bool { return l.file == app })...)
	quiet := func(l line) bool { return l.text == old.text || l.entry != nil && l.want == nil }
	want := 0
	for _, l := range in {
		if !quiet(l) {
			want++
		}
	}
	got := ship(t, bin, map[string]any{"journal": false}, in, want)
	for _, l := range in {
		if n := len(got[l.text]); (n != 0) == quiet(l) || n > 1 {
			t.Errorf("the line arrives %d times: %s", n, l.text)
		}
	}
}
