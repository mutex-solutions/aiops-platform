// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	logscorpus "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0/conformance"
	metricscorpus "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
)

// stores are the metrics store and the logs store of a case, with no gateway before them and no
// credential, as a site has them that runs neither the default stack nor a proxy.
type stores struct {
	metrics, logs string // the endpoints of the two query rows
	// The two servers that answer from the corpora, nil where the stores are live.
	m *metricscorpus.Store
	l *logscorpus.Store
}

func newStores(t *testing.T) *stores {
	t.Helper()
	if at := composed(t); at != nil {
		return &stores{metrics: at["metrics-store"], logs: at["logs-store"]}
	}
	s := &stores{m: &metricscorpus.Store{}, l: &logscorpus.Store{}}
	m, err := metricscorpus.ReadCorpus(metricscorpus.CorpusFile)
	if err != nil {
		t.Fatal(err)
	}
	l, err := logscorpus.ReadCorpus(logscorpus.CorpusFile)
	if err != nil {
		t.Fatal(err)
	}
	s.m.Load(m.Exchanges...)
	s.l.Load(l.Exchanges...)
	s.metrics, s.logs = s.m.Serve(t, "/api/v1/"), s.l.Serve(t, "/loki/api/v1/")
	return s
}

// refs are the files of the endpoints, which the bundle aiops-datasources names.
func (s *stores) refs() map[string]string {
	return map[string]string{"metrics-query-url": s.metrics, "logs-query-url": s.logs}
}

// asked holds the stores to n calls, half of them to each, with the credentials of the metrics store and
// of the logs store, or with none. A live store keeps no list of them.
func (s *stores) asked(t *testing.T, n int, credentials ...string) {
	t.Helper()
	if s.m == nil {
		return
	}
	m, l := s.m.Calls(), s.l.Calls()
	if len(m) != n/2 || len(l) != n/2 {
		t.Errorf("the stores were asked %d and %d times, want %d each", len(m), len(l), n/2)
	}
	credentials = append(credentials, "", "")
	for _, a := range m {
		if a.Authorization != credentials[0] {
			t.Errorf("the call of %s carries another credential than that of the metrics store", a.Path)
		}
	}
	for _, a := range l {
		if a.Authorization != credentials[1] {
			t.Errorf("the call of %s carries another credential than that of the logs store", a.Path)
		}
	}
}

// compose is the site of deploy/compose/ask-exit.yaml, which the first case that needs it starts.
var compose struct {
	sync.Once
	at    map[string]string // the address of each service
	named bool              // they are not ours to end
	err   error
}

// composeVar asks for the live stores of the compose file, and storesVar names some that run already and
// hold the seed of the metrics store, as <service>=<url> for each of services with a comma between them.
const (
	composeVar = "AIOPS_ASK_COMPOSE"
	storesVar  = "AIOPS_ASK_STORES"
)

// services are those of the compose file by the port that each serves, and the path that says it is ready.
var services = map[string][2]string{"metrics-store": {"9090", "/-/ready"}, "logs-store": {"3100", "/ready"}, "traces-store": {"3200", "/ready"}, "traces-store/write": {"4318", ""}}

func dockerCompose(args ...string) ([]byte, error) {
	file := filepath.Join(agentsite.Repo(), "deploy", "compose", "ask-exit.yaml")
	out, err := exec.Command("docker", append([]string{"compose", "-f", file}, args...)...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("docker compose %s: %w\n%s", args[0], err, out)
	}
	return out, nil
}

// composed is the address of each service of the compose file, nil where nobody asked for them.
func composed(t *testing.T) map[string]string {
	t.Helper()
	named := os.Getenv(storesVar)
	if os.Getenv(composeVar) == "" && named == "" {
		return nil
	}
	compose.Do(func() {
		if named != "" {
			at := map[string]string{}
			for one := range strings.SplitSeq(named, ",") {
				name, url, _ := strings.Cut(one, "=")
				at[name] = url
			}
			compose.named, compose.at, compose.err = true, at, seeded(at["logs-store"])
			return
		}
		if _, compose.err = dockerCompose("up", "--detach", "--quiet-pull"); compose.err != nil {
			return
		}
		compose.at = map[string]string{}
		for name, is := range services {
			service, _, _ := strings.Cut(name, "/")
			var out []byte
			if out, compose.err = dockerCompose("port", service, is[0]); compose.err != nil {
				return
			}
			compose.at[name] = "http://" + strings.TrimSpace(string(out))
			if is[1] != "" {
				compose.err = errors.Join(compose.err, answered(compose.at[name]+is[1], func([]byte) error { return nil }))
			}
		}
		if compose.err == nil {
			compose.err = seeded(compose.at["logs-store"])
		}
	})
	if compose.err != nil {
		t.Fatal(compose.err)
	}
	return compose.at
}

// down ends the compose site and keeps the logs of its services in the directory of the exit.
func down() {
	if compose.named || compose.at == nil && compose.err == nil {
		return
	}
	if dir := os.Getenv("AIOPS_EXIT_LOGS"); dir != "" {
		if out, err := dockerCompose("logs", "--no-color"); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "ask-exit.log"), out, 0o644)
		}
	}
	if _, err := dockerCompose("down", "--volumes", "--timeout", "10"); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// answered waits until a GET of url answers 200 with a body that ok takes.
func answered(url string, ok func([]byte) error) error {
	var last error
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		res, err := http.Get(url)
		if err != nil {
			last = err
			continue
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err == nil && res.StatusCode != http.StatusOK {
			err = fmt.Errorf("%d %s", res.StatusCode, b)
		}
		if last = err; err == nil {
			if last = ok(b); last == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("%s: %w", url, last)
}

func send(url, media string, body []byte) error {
	res, err := http.Post(url, media, bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); res.StatusCode >= 300 {
		return fmt.Errorf("%s: %d %s", url, res.StatusCode, b)
	}
	return nil
}

// seeded sends the logs store the seed of its corpus in one push, as it was recorded, and waits until
// the lines of the question are there. The compose file gives the metrics store its samples.
func seeded(logs string) error {
	seed, err := os.ReadFile(filepath.Join(agentsite.Repo(), "sdk", "def", "logsquery", "v0", "conformance", "corpus", "seed.json"))
	if err != nil {
		return err
	}
	if err := errors.Join(send(logs+"/loki/api/v1/push", "application/json", seed), send(logs+"/flush", "", nil)); err != nil {
		return err
	}
	return answered(logs+"/loki/api/v1/query_range?query=%7Bevidence%3D%22change%22%7D&start=1798010640000000000&end=1798010700000000000&limit=10", func(b []byte) error {
		if !bytes.Contains(b, []byte("Restarted nginx.service")) || !bytes.Contains(b, []byte("upgrade openssl")) {
			return fmt.Errorf("the lines of the seed are not there: %s", b)
		}
		return nil
	})
}

// TestTheComposeFile: every image of the file is pulled by a digest that the upstream register has, every
// port is on the loopback address, and the seed of the metrics store is that of its corpus.
func TestTheComposeFile(t *testing.T) {
	read := func(name ...string) string {
		b, err := os.ReadFile(filepath.Join(append([]string{agentsite.Repo()}, name...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	file, register := read("deploy", "compose", "ask-exit.yaml"), read("tools", "upstream-components.yaml")
	images := regexp.MustCompile(`(?m)^    image: (\S+)$`).FindAllStringSubmatch(file, -1)
	if len(images) != 3 || strings.Count(file, "image:") != 3 {
		t.Errorf("the file has the images %q, want three", images)
	}
	for _, m := range images {
		if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(m[1]) || !strings.Contains(register, `{ref: "`+m[1]+`"`) {
			t.Errorf("the register has no entry of the image %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^    ports: \[(.*)\]$`).FindAllStringSubmatch(file, -1) {
		for port := range strings.SplitSeq(m[1], ", ") {
			if !strings.HasPrefix(port, `"127.0.0.1::`) {
				t.Errorf("the port %s is not on the loopback address", port)
			}
		}
	}
	if !strings.Contains(file, "- ../../sdk/def/metricsquery/v0/conformance/corpus/seed.txt:/seed.txt:ro\n") || !strings.Contains(read("sdk", "def", "metricsquery", "v0", "conformance", "corpus", "seed.txt"), "node_load1") {
		t.Error("the metrics store does not get the seed of its corpus")
	}
}
