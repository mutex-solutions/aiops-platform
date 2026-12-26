// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// machineName is the host name of the virtual machine.
const machineName = "exit-machine"

// machineJob is what root runs in the machine: it trusts the authority of the site, as an operator
// has each host do, installs the agent, and is then a host with an application on it until the
// share holds the file stop. The network of the machine reaches the site at one address and the
// upstream release of the package.
const machineJob = `set -u
s=/mnt/share
exec > $s/job.log 2>&1
cp $s/ca.pem /etc/pki/ca-trust/source/anchors/aiops.pem && update-ca-trust
mkdir -p /var/log/app /srv/app
echo hello > /srv/app/index.html
ls -l /sys/kernel/btf/vmlinux; uname -r
date +%s > $s/install.began
sh $s/install/install.sh --edge-url https://` + toHost + `:8443 --token-file $s/token --attr env=prod > $s/install.log 2>&1
echo $? > $s/install.exit
cp /etc/aiops-agent/agent.env $s/agent.env
(cd /srv/app && exec python3 -m http.server 8000 > /dev/null 2>&1) &
n=0
while [ ! -e $s/stop ]; do
  echo "` + mark + `$n" >> /var/log/app/exit.log
  for signal in traces logs metrics; do
    sed "s/@N@/$n/g; s/@T@/$(date +%s%N)/g; s/@ID@/$(printf %016x $((n + 1)))/g" $s/$signal.json |
      curl -s -o /dev/null -H 'Content-Type: application/json' --data-binary @- http://127.0.0.1:4318/v1/$signal
  done
  curl -s -o /dev/null http://127.0.0.1:8000/
  n=$((n + 1))
  [ $n != 3 ] || { tr '\0' ' ' < /proc/$(systemctl show -p MainPID --value alloy.service)/cmdline; echo; } > $s/agent.args
  sleep 2
done
curl -s http://127.0.0.1:12345/metrics > $s/agent.metrics
systemctl status --no-pager alloy.service aiops-agent-watchdog.timer > $s/units.txt 2>&1
journalctl -b --no-pager > $s/journal.txt
`

// machine is a host of the site: a virtual machine of the pinned cloud image.
type machine struct {
	*composed
	share string
	id    string // of its agent
}

// machine starts one that installs the agent with the bootstrap token.
func (s *composed) machine(image, token string) *machine {
	dir := s.TempDir()
	m := &machine{composed: s, share: filepath.Join(dir, "share")}
	exitenv.CopyDir(s.T, repo+"/agent/install", filepath.Join(m.share, "install"))
	resource := `{"attributes": [{"key": "service.name", "value": {"stringValue": "exit-app"}}, {"key": "host.id", "value": {"stringValue": "` + sdkHost + `"}}]}`
	for name, text := range map[string]string{
		"share/job.sh": machineJob, "share/token": token, "share/ca.pem": exitenv.Read(s.T, filepath.Join(s.state, "tls", "ca.pem")),
		"share/traces.json": `{"resourceSpans": [{"resource": ` + resource + `, "scopeSpans": [{"spans": [{"traceId": "0000000000000000@ID@", "spanId": "@ID@", "name": "` + mark +
			`@N@", "kind": 1, "startTimeUnixNano": "@T@", "endTimeUnixNano": "@T@"}]}]}]}`,
		"share/logs.json": `{"resourceLogs": [{"resource": ` + resource + `, "scopeLogs": [{"logRecords": [{"timeUnixNano": "@T@", "body": {"stringValue": "` + mark + `@N@"}}]}]}]}`,
		"share/metrics.json": `{"resourceMetrics": [{"resource": ` + resource +
			`, "scopeMetrics": [{"metrics": [{"name": "aiops_exit_number", "gauge": {"dataPoints": [{"timeUnixNano": "@T@", "asDouble": @N@}]}}]}]}]}`,
		"seed/meta-data": "instance-id: aiops-s7-exit\nlocal-hostname: " + machineName + "\n",
		"seed/user-data": "#cloud-config\nruncmd:\n  - [sh, -c, 'mkdir -p /mnt/share && mount -t 9p -o trans=virtio,version=9p2000.L share /mnt/share; sh /mnt/share/job.sh; sync; poweroff']\n",
	} {
		exitenv.Write(s.T, filepath.Join(dir, name), text)
	}
	disk := filepath.Join(dir, "disk.qcow2")
	run(s.T, "qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", image, disk, "20G")
	kind := []string{"-machine", "q35,accel=tcg", "-cpu", "max"}
	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
		f.Close()
		kind = []string{"-machine", "q35,accel=kvm", "-cpu", "host"}
	}
	s.Logf("the machine runs with %v", kind)
	cmd := exec.Command("qemu-system-x86_64", append(kind, "-smp", "2", "-m", "4096", "-display", "none", "-monitor", "none", "-serial", "file:"+filepath.Join(s.logs, "console.log"),
		"-drive", "if=virtio,file="+disk,
		"-drive", "if=virtio,format=raw,readonly=on,file.driver=vvfat,file.dir="+filepath.Join(dir, "seed")+",file.label=CIDATA",
		"-virtfs", "local,path="+m.share+",mount_tag=share,security_model=none",
		"-smbios", "type=1,serial=ds=nocloud", "-netdev", "user,id=n0,net="+machineNet, "-device", "virtio-net-pci,netdev=n0,romfile=")...)
	s.must(cmd.Start())
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	s.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(m.share, "stop"), nil, 0o644)
		select {
		case <-ended:
		case <-time.After(3 * time.Minute):
			_ = cmd.Process.Kill()
			<-ended
		}
		for _, name := range []string{"job.log", "install.log", "agent.metrics", "units.txt", "journal.txt"} {
			if b, err := os.ReadFile(filepath.Join(m.share, name)); err == nil && !exitenv.PrivateHeader(b) {
				_ = os.WriteFile(filepath.Join(s.logs, "machine-"+name), b, 0o644)
			}
		}
	})
	return m
}

// file waits for a file of the share.
func (m *machine) file(t *testing.T, name string, bound time.Duration) string {
	t.Helper()
	for end := time.Now().Add(bound); time.Now().Before(end); time.Sleep(time.Second) {
		if b, err := os.ReadFile(filepath.Join(m.share, name)); err == nil && strings.HasSuffix(string(b), "\n") {
			return strings.TrimSpace(string(b))
		}
	}
	log, _ := os.ReadFile(filepath.Join(m.share, "job.log"))
	installed, _ := os.ReadFile(filepath.Join(m.share, "install.log"))
	t.Fatalf("the machine has not written %s within %s:\n%s\n%s", name, bound, log, installed)
	return ""
}

func (m *machine) install(t *testing.T) {
	m.file(t, "install.began", 10*time.Minute) // the boot of the machine
	if code := m.file(t, "install.exit", 20*time.Minute); code != "0" {
		t.Fatalf("install.sh ends with %s:\n%s", code, exitenv.Read(t, filepath.Join(m.share, "install.log")))
	}
	installed := time.Now()
	env := m.file(t, "agent.env", time.Minute)
	if f := regexp.MustCompile(`(?m)^AIOPS_AGENT_ID=(.+)$`).FindStringSubmatch(env); f != nil {
		m.id = f[1]
	}
	if want := "AIOPS_EDGE_URL=https://" + toHost + ":8443"; m.id == "" || !strings.Contains(env, want) {
		t.Fatalf("the enrolment left %q, want an id and %s", env, want)
	}
	row := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(m.id) + ` +` + machineName + ` +host +active +.*$`)
	for time.Since(installed) < 2*time.Minute {
		if listed := row.FindString(m.ctl(t, "agent", "list")); listed != "" {
			t.Logf("in agent list %s after install.sh ended: %s", time.Since(installed).Round(time.Second), listed)
			if args := m.file(t, "agent.args", 5*time.Minute); !strings.Contains(args, "alloy run --disable-reporting ") {
				t.Errorf("the agent runs as %q; want it to send no usage reports", args)
			}
			return
		}
		time.Sleep(time.Second)
	}
	t.Errorf("the agent is not active in agent list two minutes after install.sh ended:\n%s", m.ctl(t, "agent", "list"))
}

// eventually repeats look until it returns nil.
func eventually(t *testing.T, what string, look func() error) {
	t.Helper()
	var err error
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(5 * time.Second) {
		if err = look(); err == nil {
			return
		}
	}
	t.Errorf("%s: not within five minutes: %v", what, err)
}

// series reads the label sets of an instant query on the metrics store.
func (m *machine) series(t *testing.T, name, query string) (out []map[string]string, err error) {
	var a struct {
		Data struct {
			Result []struct{ Metric map[string]string }
		}
	}
	err = m.read(t, name, "/prometheus/api/v1/query", url.Values{"query": {query}}, nil, &a)
	for _, r := range a.Data.Result {
		out = append(out, r.Metric)
	}
	return out, err
}

// readBack reads what the templates of the host wrote to the four stores, holds the stamps of
// ADR-025 decision 13 on it, and keeps each answer in the logs of the exit, from which part 5 of
// that record is written.
func (m *machine) readBack(t *testing.T) {
	of := `{fleet_collector_id="` + m.id + `"}`
	now := func() (from, to time.Time) { return time.Now().Add(-time.Hour), time.Now().Add(time.Minute) }

	t.Run("metrics", func(t *testing.T) {
		for _, c := range []struct{ name, query, host string }{
			{"self-monitoring", "alloy_build_info", ""}, {"host-metrics", "node_uname_info", ""}, {"otlp-receiver", "aiops_exit_number", sdkHost},
		} {
			eventually(t, "the series "+c.query, func() error {
				got, err := m.series(t, c.name, c.query+of)
				switch {
				case err != nil:
					return err
				case len(got) != 1:
					return fmt.Errorf("%d series", len(got))
				case got[0]["host_name"] != machineName || got[0]["host_id"] != c.host:
					return fmt.Errorf("the labels are %v", got[0])
				}
				return nil
			})
		}
		eventually(t, "the series of the eBPF child", func() error {
			got, err := m.series(t, "ebpf-traces", `count by (__name__, host_id, host_name) ({__name__=~"http_server.*|traces_service_graph.*|traces_target_info|target_info",fleet_collector_id="`+m.id+`",job!="exit-app"})`)
			if err == nil && len(got) == 0 {
				err = fmt.Errorf("none")
			}
			if err == nil {
				t.Logf("the identity labels on the series of the eBPF child: %v", got)
			}
			return err
		})
		// Neither stamp is on a series without the other.
		for name, query := range map[string]string{"no-host-name": `count by (__name__) ({fleet_collector_id="` + m.id + `",host_name=""})`,
			"no-collector": `count by (__name__) ({host_name="` + machineName + `",fleet_collector_id=""})`} {
			if got, err := m.series(t, name, query); err != nil || len(got) > 0 {
				t.Errorf("%s: %v, %v; want none", query, got, err)
			}
		}
		if got, err := m.series(t, "remote-configuration", `count by (__name__) ({__name__=~".*remotecfg_.*",fleet_collector_id="`+m.id+`"})`); err != nil || len(got) == 0 {
			t.Errorf("the series of the remote configuration: %v, %v", got, err)
		} else {
			t.Logf("the series of the remote configuration: %v", got)
		}
	})

	t.Run("logs", func(t *testing.T) {
		eventually(t, "the streams", func() error {
			from, to := now()
			var a struct{ Data []map[string]string }
			if err := m.read(t, "logs-series", "/loki/api/v1/series", url.Values{"match[]": {of}, "start": {strconv.FormatInt(from.UnixNano(), 10)}, "end": {strconv.FormatInt(to.UnixNano(), 10)}}, nil, &a); err != nil {
				return err
			}
			file, app := false, false
			for _, l := range a.Data {
				if l["host_name"] != machineName {
					return fmt.Errorf("a stream has the labels %v", l)
				}
				file, app = file || strings.HasPrefix(l["filename"], "/var/log/app/"), app || l["service_name"] == "exit-app"
			}
			if !file || !app {
				return fmt.Errorf("the streams %v lack that of the file or that of the application", a.Data)
			}
			return nil
		})
		for name, line := range map[string]string{"logs-file": `{filename="/var/log/app/exit.log"} |= "` + mark + `"`, "logs-app": `{service_name="exit-app"} | host_id="` + sdkHost + `"`, "logs-journal": of + ` | unit="alloy.service"`} {
			eventually(t, "the lines "+line, func() error {
				from, to := now()
				var a struct {
					Data struct{ Result []json.RawMessage }
				}
				err := m.read(t, name, "/loki/api/v1/query_range", url.Values{"query": {line}, "limit": {"10"}, "start": {strconv.FormatInt(from.UnixNano(), 10)}, "end": {strconv.FormatInt(to.UnixNano(), 10)}}, nil, &a)
				if err == nil && len(a.Data.Result) == 0 {
					err = fmt.Errorf("none")
				}
				return err
			})
		}
	})

	t.Run("traces", func(t *testing.T) {
		for name, query := range map[string]string{
			"traces-app":  `{resource.service.name="exit-app" && resource.fleet_collector_id="` + m.id + `" && resource.host.name="` + machineName + `" && resource.host.id="` + sdkHost + `"}`,
			"traces-ebpf": `{resource.fleet_collector_id="` + m.id + `" && resource.service.name!="exit-app"} | select(resource.host.id, resource.host.name)`,
		} {
			eventually(t, "the spans "+query, func() error {
				from, to := now()
				var a struct{ Traces []json.RawMessage }
				err := m.read(t, name, "/api/search", url.Values{"q": {query}, "limit": {"5"}, "start": {strconv.FormatInt(from.Unix(), 10)}, "end": {strconv.FormatInt(to.Unix(), 10)}}, nil, &a)
				if err == nil && len(a.Traces) == 0 {
					err = fmt.Errorf("none")
				}
				if err == nil {
					t.Logf("%s: %s", name, a.Traces[0])
				}
				return err
			})
		}
	})

	t.Run("profiles", func(t *testing.T) {
		values := func(label string) (names []string, err error) {
			from, to := now()
			var a struct{ Names []string }
			err = m.read(t, "profiles-"+label, "/querier.v1.QuerierService/LabelValues", nil, map[string]any{"name": label, "matchers": []string{of}, "start": from.UnixMilli(), "end": to.UnixMilli()}, &a)
			return a.Names, err
		}
		eventually(t, "the profiles of the agent and of the programs of the machine", func() error {
			got, err := values("service_name")
			if err == nil && (!slices.Contains(got, "aiops-agent") || len(got) < 2) {
				err = fmt.Errorf("the services %v", got)
			}
			return err
		})
		if got, err := values("host_name"); err != nil || !slices.Equal(got, []string{machineName}) {
			t.Errorf("host_name on the profiles: %v, %v", got, err)
		}
	})

	if t.Failed() {
		got, _ := m.series(t, "all", `count by (__name__, fleet_collector_id, host_name) ({__name__!=""})`)
		t.Logf("the metrics store holds %d names", len(got))
		for _, l := range got[:min(len(got), 50)] {
			t.Log(slices.Sorted(maps.Values(l)))
		}
	}
}
