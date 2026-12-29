// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The files of a directory of transcripts: what they share, and of each <case>-<run> what the estate
// said to a query and what the model did.
const (
	sharedFile = "pillar.yaml"
	runFile    = "run.yaml"
	tapeFile   = "model" + llmproviders.CassetteSuffix
)

// shared is pillar.yaml: the bundles whose pillar and content the runs have, and what answered.
type shared struct {
	Version int `yaml:"version"`
	// Bundles is the directory of the bundles, from where the runner is.
	Bundles string `yaml:"bundles"`
	// Upstream is that of the header of each cassette, "" for transcripts that were written by hand,
	// and Model the weights that a recording is of.
	Upstream string `yaml:"upstream"`
	Model    model  `yaml:"model"`

	carried []launch.Carried
	rows    map[string]map[string]any // the config of each row of the bundles, by its id
}

// The two bundles that a run has the content of, and the group of the pillar.
var carrying = []string{"aiops-datasources", "aiops-pillars-mvp"}

// read takes the rows and the content of the bundles out of the checkout.
func (p *shared) read() error {
	p.rows = map[string]map[string]any{}
	for _, name := range carrying {
		dir := os.DirFS(filepath.Join(p.Bundles, name))
		x := launch.Carried{Owner: name, Files: map[string][]byte{}}
		if err := fs.WalkDir(dir, ".", func(at string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			x.Files[at], err = fs.ReadFile(dir, at)
			return err
		}); err != nil {
			return fmt.Errorf("the bundle %s: %w", name, err)
		}
		var items []struct {
			Insert []struct {
				ID     string `yaml:"id"`
				Config any    `yaml:"config"`
			} `yaml:"insert"`
		}
		if err := yaml.Unmarshal(x.Files["bundle.yaml"], &items); err != nil {
			return fmt.Errorf("the bundle %s: %w", name, err)
		}
		for _, item := range items {
			for _, r := range item.Insert {
				p.rows[r.ID], _ = r.Config.(map[string]any)
			}
		}
		delete(x.Files, "bundle.yaml")
		p.carried = append(p.carried, x)
	}
	if p.rows[harnesses.PillarRow(pillar)] == nil {
		return fmt.Errorf("no bundle has the pillar %s with a config", pillar)
	}
	return nil
}

type model struct {
	Repository    string `yaml:"repository"`
	Revision      string `yaml:"revision"`
	Licence       string `yaml:"licence"`
	Quantisation  string `yaml:"quantisation"`
	Server        string `yaml:"server"`
	ServerVersion string `yaml:"serverVersion"`
}

// transcript is run.yaml, one run of a case.
type transcript struct {
	Version int    `yaml:"version"`
	Case    string `yaml:"case"`
	Run     int    `yaml:"run"`
	// Alerts are those of the incident, with their canonical labels, and after how long each fired.
	Alerts  []alert           `yaml:"alerts"`
	Changes []change          `yaml:"changes"` // the candidates that the ledger has for the incident
	Agents  map[string]string `yaml:"agents"`
	Signals []string          `yaml:"signals"`
	// Metrics and Logs are what the two stores say to a query. The tools of the product read them.
	Metrics []said         `yaml:"metrics"`
	Logs    []said         `yaml:"logs"`
	Tier    llm.Tier       `yaml:"tier"`   // of each request, standard where it is left out
	Budget  budget         `yaml:"budget"` // each field that is left out has its initial value
	Model   limits         `yaml:"model"`
	Loop    map[string]any `yaml:"loop"` // what the run sets of the loop of the pillar

	dir    string
	pillar *shared
}

type alert struct {
	Rule  string        `yaml:"rule"`
	After time.Duration `yaml:"after"`
	Start time.Time     `yaml:"start"`
	// Summary is the text of the rule for a reader.
	Summary string            `yaml:"summary"`
	Labels  map[string]string `yaml:"labels"`
}

type change struct {
	ID      string        `yaml:"id"`
	Match   changes.Match `yaml:"match"`
	Source  string        `yaml:"source"`
	At      time.Time     `yaml:"at"`
	Targets []string      `yaml:"targets"`
	Summary string        `yaml:"summary"`
}

// said is what a store says to a query. One that comes again takes the next one that is like it,
// and the last of them answers every one after it.
type said struct {
	Query string `yaml:"query"`
	// Away has the store not answer.
	Away    bool     `yaml:"away"`
	Series  []series `yaml:"series"`  // of the metrics store, each with its value at the time that is asked for
	Streams []stream `yaml:"streams"` // of the logs store, the newest line first

	used bool
}

type series struct {
	Labels map[string]string `yaml:"labels"`
	Value  float64           `yaml:"value"`
}

type stream struct {
	Labels map[string]string `yaml:"labels"`
	Lines  []struct {
		At   time.Time `yaml:"at"`
		Text string    `yaml:"text"`
	} `yaml:"lines"`
}

type budget struct {
	Steps        int           `yaml:"steps"`
	ToolCalls    int           `yaml:"toolCalls"`
	InputTokens  int64         `yaml:"inputTokens"`
	OutputTokens int64         `yaml:"outputTokens"`
	Deadline     time.Duration `yaml:"deadline"`
	WrapUp       time.Duration `yaml:"wrapUp"`
}

func (b budget) caps() tenants.RunBudget { return tenants.RunBudget(b) }

type limits struct {
	ContextTokens int64 `yaml:"contextTokens"`
	OutputTokens  int64 `yaml:"outputTokens"`
}

func (l limits) limits() llm.Limits {
	return llm.Limits{Alias: tape, ContextTokens: cmp.Or(l.ContextTokens, 128_000), OutputTokens: cmp.Or(l.OutputTokens, 8192)}
}

// load reads the transcripts below dir, in the order of their names.
func load(dir string) (*shared, []*transcript, error) {
	p := &shared{}
	if err := decode(filepath.Join(dir, sharedFile), p); err != nil {
		return nil, nil, err
	}
	if p.Version != 1 {
		return nil, nil, fmt.Errorf("%s: version %d, want 1", sharedFile, p.Version)
	}
	if err := p.read(); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", sharedFile, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var out []*transcript
	var bad []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t := &transcript{dir: filepath.Join(dir, e.Name()), pillar: p}
		if err := decode(filepath.Join(t.dir, runFile), t); err != nil {
			bad = append(bad, err)
			continue
		}
		if t.Version != 1 || e.Name() != fmt.Sprintf("%s-%d", t.Case, t.Run) || len(t.alerting()) == 0 || slices.ContainsFunc(t.Alerts, func(a alert) bool { return a.Start.IsZero() }) {
			bad = append(bad, fmt.Errorf("%s: it needs the version 1, alerts that name an entity, each with its start, and the case and the run that its directory names", e.Name()))
		}
		for _, r := range t.Metrics {
			if r.Query == "" || len(r.Streams) > 0 {
				bad = append(bad, fmt.Errorf("%s: a reading of metrics has a query and series", e.Name()))
			}
		}
		for _, r := range t.Logs {
			if r.Query == "" || len(r.Series) > 0 {
				bad = append(bad, fmt.Errorf("%s: a reading of logs has a query and streams", e.Name()))
			}
		}
		out = append(out, t)
	}
	if len(out)+len(bad) == 0 {
		bad = append(bad, fmt.Errorf("%s holds no transcript", dir))
	}
	return p, out, errors.Join(bad...)
}

// decode reads the one YAML document of a file and refuses a key that v does not have.
func decode(name string, v any) error {
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := d.Decode(new(yaml.Node)); err != io.EOF {
		return fmt.Errorf("%s: more than one YAML document", name)
	}
	return nil
}

// tape reads the cassette of the transcript.
func (t *transcript) tape() (*llmproviders.Cassette, error) {
	f, err := os.Open(filepath.Join(t.dir, tapeFile))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c, err := llmproviders.ReadCassette(f)
	if err == nil && c.Header.Upstream != t.pillar.Upstream {
		err = fmt.Errorf("its upstream is %q, and that of %s is %q", c.Header.Upstream, sharedFile, t.pillar.Upstream)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", tapeFile, err)
	}
	return c, nil
}

// config is the pillar as the dispatcher reads it, with what a run sets of its loop.
func (p *shared) config(ctx context.Context, from content.Content, over map[string]any) (*harnesses.Pillar, error) {
	b, err := json.Marshal(p.rows[harnesses.PillarRow(pillar)])
	if err != nil {
		return nil, err
	}
	out := &harnesses.Pillar{}
	if err := json.Unmarshal(b, out); err != nil {
		return nil, err
	}
	if len(over) > 0 {
		loop := map[string]any{}
		if err := json.Unmarshal(out.Loop, &loop); err != nil {
			return nil, err
		}
		for k, v := range over {
			loop[k] = v
		}
		if out.Loop, err = json.Marshal(loop); err != nil {
			return nil, err
		}
	}
	return out, out.Load(ctx, from)
}

func (m model) weights() eval.Model { // a recording is of pinned weights
	return eval.Model{Repository: m.Repository, Revision: m.Revision, Licence: m.Licence, Quantisation: m.Quantisation, Server: m.Server, ServerVersion: m.ServerVersion}
}
