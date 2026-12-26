// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The load of ADR-002: 50,000 hosts with five token clients each ask for 278 tokens a second.
const (
	loadRate = 300 // requests a second
	loadFor  = 5 * time.Minute
	// loadAgents keeps each agent at the ten tokens that its budget lets through at once.
	loadAgents = loadRate * int(loadFor/time.Second) / 10
)

// figure is what token-load writes down. It has no threshold (ADR-002).
type figure struct {
	Date          string         `json:"date"`
	Requests      int            `json:"requests"`
	RatePerSecond float64        `json:"ratePerSecond"` // from the first request to the last
	Agents        int            `json:"agents"`
	Answers       map[string]int `json:"answers"` // a status, or that there was none
	SuccessRate   float64        `json:"successRate"`
	Milliseconds  struct {
		P50  float64 `json:"p50"`
		P90  float64 `json:"p90"`
		P99  float64 `json:"p99"`
		P999 float64 `json:"p999"`
		Max  float64 `json:"max"`
	} `json:"milliseconds"` // from the time at which a request was due
	Most int `json:"mostAtOnce"`
	Host struct {
		CPUs       int    `json:"cpus"`
		GOMAXPROCS int    `json:"gomaxprocs"` // of the kernel process too
		MemoryGiB  int    `json:"memoryGiB"`
		Kernel     string `json:"kernel"`
		LoadBefore string `json:"loadBefore"`
		LoadAfter  string `json:"loadAfter"`
	} `json:"host"`
}

// TestTokenLoad (X5) asks the token endpoint of a site for 300 tokens a second during five minutes:
// the release behind the pinned proxy, over PostgreSQL, all on one host with what makes the load. A
// request is made when it is due, whatever became of those before it, on a connection of its own,
// as an agent whose token ends makes it.
func TestTokenLoad(t *testing.T) {
	s := newSite(t, "", 0)
	s.until(firstTenant, "the first tenant", saga, "default done")
	bootstrap := s.ctl(t, "agent", "token", "create", "--uses", fmt.Sprint(loadAgents))
	agents := make([]enrolment, loadAgents)
	began := time.Now()
	var made sync.WaitGroup
	next := make(chan int)
	for range 32 {
		made.Go(func() {
			for i := range next {
				var err error
				for range 10 { // the flood guard may have a say
					if agents[i], err = s.enrols(bootstrap, fmt.Sprintf("host-%d", i)); err == nil {
						break
					}
					time.Sleep(time.Second)
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	for i := range agents {
		next <- i
	}
	close(next)
	if made.Wait(); t.Failed() {
		return
	}
	t.Logf("%d hosts are enrolled in %s", loadAgents, time.Since(began).Round(time.Second))

	s.client.Transport.(*http.Transport).DisableKeepAlives = true
	var f figure
	f.Date, f.Agents, f.Answers = time.Now().UTC().Format(time.DateOnly), loadAgents, map[string]int{}
	f.Host.LoadBefore = first("/proc/loadavg")
	total := loadRate * int(loadFor/time.Second)
	took := make([]time.Duration, total)
	codes := make([]string, total)
	var under sync.WaitGroup
	var mu sync.Mutex
	now, start := 0, time.Now()
	for i := range total {
		due := start.Add(time.Duration(i) * time.Second / loadRate)
		time.Sleep(time.Until(due))
		mu.Lock()
		now++
		f.Most = max(f.Most, now)
		mu.Unlock()
		under.Go(func() {
			agent := agents[i%len(agents)]
			token, code, err := s.token(agent.AgentID, agent.ClientSecret, "metrics:write")
			took[i], codes[i] = time.Since(due), fmt.Sprint(code)
			if err != nil {
				codes[i] = "none"
			} else if code == http.StatusOK && strings.Count(token, ".") != 2 {
				codes[i] = "200 with no token"
			}
			mu.Lock()
			now--
			mu.Unlock()
		})
	}
	sent := time.Since(start)
	under.Wait()
	for _, c := range codes {
		f.Answers[c]++
	}
	slices.Sort(took)
	at := func(q float64) float64 { return float64(took[int(q*float64(total-1))].Microseconds()) / 1000 }
	f.Requests, f.RatePerSecond, f.SuccessRate = total, float64(total)/sent.Seconds(), float64(f.Answers["200"])/float64(total)
	f.Milliseconds.P50, f.Milliseconds.P90, f.Milliseconds.P99, f.Milliseconds.P999, f.Milliseconds.Max = at(.5), at(.9), at(.99), at(.999), at(1)
	f.Host.CPUs, f.Host.GOMAXPROCS, f.Host.Kernel, f.Host.LoadAfter = runtime.NumCPU(), runtime.GOMAXPROCS(0), first("/proc/sys/kernel/osrelease"), first("/proc/loadavg")
	_, _ = fmt.Sscanf(first("/proc/meminfo"), "MemTotal: %d", &f.Host.MemoryGiB)
	f.Host.MemoryGiB >>= 20
	b, err := json.MarshalIndent(f, "", "  ")
	s.must(err)
	t.Logf("the figure of token-load:\n%s", b)
	if dir := os.Getenv("AIOPS_EXIT_LOGS"); dir != "" {
		s.must(os.WriteFile(filepath.Join(dir, "token-load.json"), append(b, '\n'), 0o644))
	}
	if f.Answers["200"] == 0 || f.RatePerSecond < loadRate*0.99 {
		t.Errorf("no figure: %.1f requests a second were made, and %d were answered with a token", f.RatePerSecond, f.Answers["200"])
	}
}

// first is the first line of a file.
func first(name string) string {
	b, _ := os.ReadFile(name)
	line, _, _ := strings.Cut(string(b), "\n")
	return line
}
