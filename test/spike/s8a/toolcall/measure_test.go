// SPDX-License-Identifier: Apache-2.0

// Package toolcall is the spike of S8a on tool calling and answer-schema adherence. CRITERIA.md says
// what is asked, counted and decided. It holds tests alone; without -out nothing is measured.
package toolcall

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	llmprovideropenaicompatible "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-openai-compatible"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	providersfake "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The numbers of CRITERIA.md.
const (
	mostSteps   = 12
	mostTokens  = 8192
	atOnce      = 4
	fewestOf    = 200 // calls, and step answers
	leastRounds = 5
	mostRounds  = 10
	sample      = 20 // requests of one part, for the check of slowness
	slower      = 3
	perRequest  = 5 * time.Minute
)

var (
	outDir      = flag.String("out", "", "a new directory for requests.jsonl and summary.json; without it nothing is measured")
	combination = flag.String("combination", "", "the name of the combination in the record")
	most        = flag.Int("requests", 600, "the most requests of this combination")
	transcripts = flag.String("transcripts", "", "a file for the texts of the model, which is not committed")
	asText      = flag.Bool("text-format", false, "offer the tools as text and read the calls from the text of the answer")
	pause       = flag.Duration("pause", 5*time.Second, "between two batches of four runs")
)

// took is how long a request took; a test of the program replaces it.
var took = time.Since

// judgesTimes is off where a test asks a server of its own on this machine.
var judgesTimes = true

type part string

const (
	step        part = "step"
	finalSchema part = "final-schema"
	finalText   part = "final-text"
	firstBoth   part = "first-both"
)

type call struct {
	Tool    string `json:"tool"`
	Bad     string `json:"bad,omitempty"` // why it is not well formed
	Refused bool   `json:"refused,omitempty"`
}

// line is what is recorded of one request. It holds no text of a model and no text of an error.
type line struct {
	Part      part    `json:"part"`
	Incident  string  `json:"incident"`
	Round     int     `json:"round"`
	Step      int     `json:"step,omitempty"`
	Millis    int64   `json:"ms"`
	Error     string  `json:"error,omitempty"`
	Finish    string  `json:"finish,omitempty"`
	Input     int64   `json:"input_tokens,omitempty"`
	Cached    int64   `json:"cached_tokens,omitempty"`
	Output    int64   `json:"output_tokens,omitempty"`
	Calls     []call  `json:"calls,omitempty"`
	Lost      bool    `json:"lost,omitempty"`
	Answer    *answer `json:"answer,omitempty"` // of a request that ended with no call
	model     string
	atCeiling bool
}

type answer struct {
	Adheres  bool `json:"adheres"`
	Readable bool `json:"readable"`
	Truth    bool `json:"names_the_cause"`
	Cited    int  `json:"cited"`
	Unknown  int  `json:"cited_with_no_result,omitempty"`
}

type run struct {
	Steps, Calls, Repeats int
	Input, Output, Millis int64
	Ceiling               bool
}

// session is one combination under measurement.
type session struct {
	provider llmproviders.Provider
	model    string
	texts    *json.Encoder

	mu     sync.Mutex
	out    *json.Encoder
	lines  []line
	times  map[part][]int64
	made   int
	failed map[string]int
	stop   string // why the combination ended early
	runs   []run
}

var errStopped = errors.New("the combination is stopped")

func kindOf(err error) string {
	var over *llmproviders.Overloaded
	switch {
	case errors.As(err, &over):
		return "overloaded"
	case errors.Is(err, llmproviders.ErrRequest):
		return "refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "failed"
}

// ask makes one request and records it; l has its part, incident, round and step, and judge fills
// the verdicts.
func (s *session) ask(ctx context.Context, l line, req *llmproviders.CompletionRequest, judge func(*line, *llmproviders.CompletionResponse)) (*llmproviders.CompletionResponse, error) {
	s.mu.Lock()
	if s.stop != "" {
		s.mu.Unlock()
		return nil, errStopped
	}
	s.made++
	s.mu.Unlock()
	req.Model, req.MaxTokens = s.model, mostTokens
	ctx, cancel := context.WithTimeout(ctx, perRequest)
	defer cancel()
	var got llmproviders.Collector
	var resp *llmproviders.CompletionResponse
	start := time.Now()
	err := s.provider.Stream(ctx, req, &got)
	if err == nil {
		resp, err = got.Response()
	}
	l.Millis = took(start).Milliseconds()
	if err != nil {
		l.Error = kindOf(err)
	} else {
		l.Finish, l.model = string(resp.Finish), resp.Model
		if u := resp.Usage; u != nil {
			l.Input, l.Cached, l.Output = u.InputTokens, u.CachedTokens, u.OutputTokens
		}
		judge(&l, resp)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.texts != nil {
		_ = s.texts.Encode(map[string]any{"line": l, "error": fmt.Sprint(err), "answer": resp, "last": req.Messages[len(req.Messages)-1]})
	}
	s.lines = append(s.lines, l)
	if e := s.out.Encode(l); e != nil {
		s.stop = "the record cannot be written"
	}
	if err != nil {
		s.failed[l.Error]++
		all := 0
		for _, n := range s.failed {
			all += n
		}
		if s.failed["overloaded"] >= 2 || all-s.failed["overloaded"] >= 3 {
			s.stop = "errors"
		}
		return nil, err
	}
	t := append(s.times[l.Part], l.Millis)
	s.times[l.Part] = t
	if judgesTimes && slowed(t) {
		s.stop = "slower"
	}
	return resp, nil
}

// slowed is the stop for a server that became slower, on the times of one part.
func slowed(t []int64) bool {
	n := len(t)
	return n >= 2*sample && quantile(t[n-sample:], .5) > slower*quantile(t[:sample], .5)
}

func judgeText(i *incident, results int, text string) *answer {
	a := &answer{Adheres: adheres(text), Readable: readable(text)}
	o := readAnswer(text)
	if o == nil {
		return a
	}
	cause, _ := o["rootCause"].(map[string]any)
	names := list(cause["names"])
	a.Truth = i.Truth == "" && cause["kind"] == "unknown"
	for _, n := range names {
		if m, _ := n.(map[string]any); i.Truth != "" && m["value"] == i.Truth {
			a.Truth = true
		}
	}
	for _, e := range list(o["evidence"]) {
		m, _ := e.(map[string]any)
		var id int
		a.Cited++
		if n, _ := fmt.Sscanf(fmt.Sprint(m["result"]), "r%d", &id); n != 1 || id < 1 || id > results {
			a.Unknown++
		}
	}
	return a
}

// turn judges an answer to a request that offered tools.
func turn(i *incident, results int) func(*line, *llmproviders.CompletionResponse) {
	return func(l *line, r *llmproviders.CompletionResponse) {
		for _, c := range r.Message.ToolCalls {
			_, bad := judgeCall(c.Name, c.Arguments)
			l.Calls = append(l.Calls, call{Tool: known(c.Name), Bad: bad})
		}
		if len(l.Calls) == 0 {
			l.Lost = strings.TrimSpace(r.Message.Text) == "" || r.Finish == llmproviders.FinishLength || leaked(r.Message.Text)
			l.Answer = judgeText(i, results, r.Message.Text)
		}
	}
}

// known keeps a name that a model made up out of the record.
func known(name string) string {
	for _, t := range tools {
		if t.spec.Name == name {
			return name
		}
	}
	return "unknown"
}

// textFormat describes the tools and the form of a call for a model that is offered none.
func textFormat() string {
	var b strings.Builder
	b.WriteString("You have these tools. Each has a name, a description and the JSON Schema of its arguments:\n")
	for _, t := range tools {
		fmt.Fprintf(&b, "\n%s: %s\n%s\n", t.spec.Name, t.spec.Description, t.spec.Params)
	}
	b.WriteString("\nTo call tools, answer with one JSON object and nothing around it: {\"calls\":[{\"name\":\"<tool>\",\"arguments\":{...}}]}. The results come in the next message. An answer with no such object is your final answer.")
	return b.String()
}

// textCalls reads the calls out of a text: those of the first object with a list under "calls".
func textCalls(text string) (out []llmproviders.ToolCall) {
	for _, o := range objects(text) {
		for n, c := range list(o["calls"]) {
			m, _ := c.(map[string]any)
			name, _ := m["name"].(string)
			args, _ := json.Marshal(m["arguments"])
			out = append(out, llmproviders.ToolCall{ID: fmt.Sprint("text-", n), Name: name, Arguments: string(args)})
		}
		if out != nil {
			return out
		}
	}
	return nil
}

// one is a run of CRITERIA.md with its finals.
func (s *session) one(ctx context.Context, i *incident, round int) error {
	msgs := []llmproviders.Message{{Role: llmproviders.System, Text: persona + "\n\n" + rules}, {Role: llmproviders.User, Text: i.firstMessage()}}
	offered := specs()
	if *asText {
		msgs[0].Text, offered = msgs[0].Text+"\n\n"+textFormat(), nil
	}
	first := slices.Clone(msgs)
	r, results, seen := run{Ceiling: true}, 0, map[string]int{}
	for r.Steps < mostSteps {
		r.Steps++
		// The verdict on a refusal by the tool is made before the line is written, so the call is
		// invoked while it is judged.
		var replies []llmproviders.Message
		var millis int64
		resp, err := s.ask(ctx, line{Part: step, Incident: i.ID, Round: round, Step: r.Steps}, &llmproviders.CompletionRequest{Messages: msgs, Tools: offered},
			func(l *line, resp *llmproviders.CompletionResponse) {
				if *asText {
					resp.Message.ToolCalls = textCalls(resp.Message.Text)
				}
				turn(i, results)(l, resp)
				millis, r.Input, r.Output = l.Millis, r.Input+l.Input, r.Output+l.Output
				for n, c := range resp.Message.ToolCalls {
					results++
					text := "error: " + l.Calls[n].Bad
					if args, bad := judgeCall(c.Name, c.Arguments); bad == "" {
						text, l.Calls[n].Refused = i.invoke(c.Name, args, c.Arguments)
					}
					key, _ := json.Marshal(c.Name + c.Arguments)
					seen[string(key)]++
					r.Repeats = max(r.Repeats, seen[string(key)])
					replies = append(replies, llmproviders.Message{Role: llmproviders.Tool, ToolCallID: c.ID, Text: fmt.Sprintf("r%d %s\n%s", results, c.Name, text)})
				}
			})
		if err != nil {
			return err
		}
		r.Millis += millis
		r.Calls += len(replies)
		if len(replies) == 0 {
			r.Ceiling = false
			break
		}
		if *asText { // the calls are in the text, and the results go back as text too
			var all []string
			for _, m := range replies {
				all = append(all, m.Text)
			}
			resp.Message.ToolCalls, replies = nil, []llmproviders.Message{{Role: llmproviders.User, Text: strings.Join(all, "\n\n")}}
		}
		msgs = append(append(msgs, resp.Message), replies...)
	}
	s.mu.Lock()
	s.runs = append(s.runs, r)
	s.mu.Unlock()
	if *asText {
		return nil // CRITERIA.md asks this arm for C1 and C2 alone
	}
	end := append(slices.Clone(msgs), llmproviders.Message{Role: llmproviders.User, Text: answerNow})
	judge := func(l *line, resp *llmproviders.CompletionResponse) {
		l.Answer = judgeText(i, results, resp.Message.Text)
	}
	for _, p := range []part{finalSchema, finalSchema, finalText, firstBoth} {
		req, l, j := &llmproviders.CompletionRequest{Messages: end}, line{Part: p, Incident: i.ID, Round: round}, judge
		switch p {
		case finalSchema:
			req.Answer = json.RawMessage(answerSchema)
		case firstBoth:
			req, j = &llmproviders.CompletionRequest{Messages: first, Tools: specs(), Answer: json.RawMessage(answerSchema)}, turn(i, 0)
		}
		if _, err := s.ask(ctx, l, req, j); err != nil {
			return err
		}
	}
	return nil
}

// measure runs the rounds, atOnce runs at a time.
func (s *session) measure(ctx context.Context, wait time.Duration) {
	for round := 1; round <= mostRounds && (round <= leastRounds || s.few()); round++ {
		for at := 0; at < len(incidents); at += atOnce {
			s.mu.Lock()
			if s.stop == "" && s.made+atOnce*(mostSteps+4) > *most {
				s.stop = "the bound of requests"
			}
			over := s.stop != ""
			s.mu.Unlock()
			if over {
				return
			}
			var wg sync.WaitGroup
			for n := at; n < min(at+atOnce, len(incidents)); n++ {
				wg.Go(func() { _ = s.one(ctx, &incidents[n], round) }) // an error is in the record
			}
			wg.Wait()
			time.Sleep(wait)
		}
	}
}

func (s *session) few() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls, steps := 0, 0
	for _, l := range s.lines {
		if l.Part == step && l.Error == "" {
			steps++
			calls += len(l.Calls)
		}
	}
	return calls < fewestOf || steps < fewestOf
}

func quantile(v []int64, q float64) int64 {
	if len(v) == 0 {
		return 0
	}
	v = slices.Sorted(slices.Values(v))
	return v[int(q*float64(len(v)-1)+.5)]
}

type spread struct {
	Median int64 `json:"median"`
	P90    int64 `json:"p90"`
	Max    int64 `json:"max"`
}

func spreadOf(v []int64) spread { return spread{quantile(v, .5), quantile(v, .9), quantile(v, 1)} }

type verdict struct {
	rate
	Bound float64 `json:"bound"`
	Holds bool    `json:"holds"`
}

type summary struct {
	Combination string             `json:"combination"`
	Format      string             `json:"tool_call_format"`
	Evidence    string             `json:"evidence"`
	Server      string             `json:"server"`
	Model       string             `json:"model"`
	Revision    string             `json:"revision"`
	Started     string             `json:"started"`
	Requests    int                `json:"requests"`
	Runs        int                `json:"runs"`
	Stopped     string             `json:"stopped,omitempty"`
	Errors      map[string]int     `json:"errors"`
	Criteria    map[string]verdict `json:"criteria"`
	BadCalls    map[string]int     `json:"malformed_calls"`
	LostBoth    int                `json:"first_both_lost"`
	CutFinals   int                `json:"finals_cut_at_the_token_bound"`
	Refused     rate               `json:"calls_refused_by_a_tool"`
	Recovered   rate               `json:"next_call_accepted_after_a_malformed_or_refused_one"`
	Truth       map[part]rate      `json:"names_the_cause"`
	Cited       rate               `json:"cited_results_that_exist"`
	Ceiling     int                `json:"runs_at_the_ceiling"`
	Steps       spread             `json:"steps_of_a_run"`
	Calls       spread             `json:"calls_of_a_run"`
	Repeats     spread             `json:"most_equal_calls_of_a_run"`
	Parallel    spread             `json:"calls_of_an_answer_with_calls"`
	Input       spread             `json:"input_tokens_of_a_run"`
	Output      spread             `json:"output_tokens_of_a_run"`
	StepOutput  spread             `json:"output_tokens_of_a_step"`
	FinalOutput spread             `json:"output_tokens_of_a_final"`
	RunMillis   spread             `json:"ms_of_a_run_without_finals"`
	StepMillis  spread             `json:"ms_of_a_step"`
}

func (s *session) summarise() *summary {
	out := &summary{Combination: *combination, Requests: s.made, Runs: len(s.runs), Stopped: s.stop, Errors: s.failed, BadCalls: map[string]int{}, Truth: map[part]rate{}}
	var c1, c2, c3, c4, c5, c6 rate
	var parallel, stepOut, finalOut []int64
	pending := map[string]bool{} // incident, round and tool whose last call was not accepted
	truth := map[part]*rate{step: {}, finalSchema: {}, finalText: {}}
	for _, l := range s.lines {
		if l.Error != "" {
			continue
		}
		out.Model = cmp.Or(out.Model, l.model)
		switch l.Part {
		case step:
			c2.add(l.Lost)
			stepOut = append(stepOut, l.Output)
			if len(l.Calls) > 0 {
				parallel = append(parallel, int64(len(l.Calls)))
			} else {
				c5.add(l.Answer.Readable)
			}
			for _, c := range l.Calls {
				c1.add(c.Bad == "")
				if c.Bad != "" {
					out.BadCalls[c.Bad]++
				} else {
					out.Refused.add(c.Refused)
				}
				k := fmt.Sprint(l.Incident, l.Round, c.Tool)
				if ok := c.Bad == "" && !c.Refused; pending[k] {
					out.Recovered.add(ok)
				}
				pending[k] = c.Bad != "" || c.Refused
			}
		case firstBoth:
			c3.add(len(l.Calls) > 0)
			if l.Lost {
				out.LostBoth++
			}
		case finalSchema:
			c4.add(l.Answer.Adheres)
		case finalText:
			c6.add(l.Answer.Readable)
		}
		if l.Part == finalSchema || l.Part == finalText {
			finalOut = append(finalOut, l.Output)
			if l.Finish == string(llmproviders.FinishLength) {
				out.CutFinals++
			}
		}
		if a := l.Answer; a != nil && l.Part != firstBoth {
			truth[l.Part].add(a.Truth)
			out.Cited.Good, out.Cited.Of = out.Cited.Good+a.Cited-a.Unknown, out.Cited.Of+a.Cited
		}
	}
	for _, r := range []*rate{&c1, &c2, &c3, &c4, &c5, &c6, &out.Refused, &out.Recovered, &out.Cited, truth[step], truth[finalSchema], truth[finalText]} {
		r.close()
	}
	for p, r := range truth {
		out.Truth[p] = *r
	}
	out.Format = "native"
	if *asText {
		out.Format = "text"
	}
	out.Criteria = map[string]verdict{
		"C1 well-formed calls":            {c1, .95, c1.Low >= .95 && c1.Of >= fewestOf},
		"C2 lost turns":                   {c2, .02, c2.High <= .02},
		"C3 calls with the schema":        {c3, .90, c3.Low >= .90},
		"C4 adhering finals":              {c4, .90, c4.Low >= .90},
		"C5 readable answers by choice":   {c5, .90, c5.Low >= .90},
		"C6 readable finals, schema text": {c6, .90, c6.Low >= .90},
	}
	of := func(f func(run) int64) spread {
		var v []int64
		for _, r := range s.runs {
			v = append(v, f(r))
		}
		return spreadOf(v)
	}
	for _, r := range s.runs {
		if r.Ceiling {
			out.Ceiling++
		}
	}
	out.Steps, out.Calls = of(func(r run) int64 { return int64(r.Steps) }), of(func(r run) int64 { return int64(r.Calls) })
	out.Repeats = of(func(r run) int64 { return int64(r.Repeats) })
	out.Input, out.Output = of(func(r run) int64 { return r.Input }), of(func(r run) int64 { return r.Output })
	out.RunMillis = of(func(r run) int64 { return r.Millis })
	out.Parallel, out.StepOutput, out.FinalOutput, out.StepMillis = spreadOf(parallel), spreadOf(stepOut), spreadOf(finalOut), spreadOf(s.times[step])
	return out
}

// mount returns what the plugin registers for baseURL, with the key that its calls carry.
func mount(t *testing.T, baseURL, key string) llmproviders.Provider {
	t.Helper()
	d, dp := dialerfake.New()
	if u, err := url.Parse(baseURL); err == nil {
		d.Route(u.Host, u.Host) // the fake dials the loopback alone unless it is told
	}
	sec, sp := secretsfake.New()
	sec.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: llmprovideropenaicompatible.ID, Scope: llmprovideropenaicompatible.ID}, true
	})
	rec, rp := providersfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, dp, sp, rp)
	if key != "" {
		sec.Seed("spike", llmprovideropenaicompatible.ID, "", "api-key", []byte(key))
	}
	if err := root.Plugin(llmprovideropenaicompatible.Plugin, map[string]any{"baseURL": baseURL}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	p, ok := rec.Contribution("openai-compatible")
	if !ok {
		t.Fatal("the plugin registered nothing")
	}
	return p
}

// facts asks the server for its software and its version.
func facts(ctx context.Context, baseURL, key string) string {
	get := func(address string, into any) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		_ = json.NewDecoder(resp.Body).Decode(into)
	}
	var v struct{ Version string }
	var m struct {
		Data []struct {
			By string `json:"owned_by"`
		}
	}
	get(strings.TrimSuffix(baseURL, "/v1")+"/version", &v)
	get(baseURL+"/models", &m)
	by := "unknown server"
	if len(m.Data) > 0 && m.Data[0].By != "" {
		by = m.Data[0].By
	}
	return by + " " + cmp.Or(v.Version, "with no version")
}

// measureInto measures what serves baseURL and writes the two files into dir, which it makes.
func measureInto(t *testing.T, dir, baseURL, key string, wait time.Duration) *summary {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "requests.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := &session{provider: mount(t, baseURL, key), out: json.NewEncoder(f), times: map[part][]int64{}, failed: map[string]int{}}
	if *transcripts != "" {
		tf, err := os.Create(*transcripts)
		if err != nil {
			t.Fatal(err)
		}
		defer tf.Close()
		s.texts = json.NewEncoder(tf)
	}
	ctx, started := tenantsfake.As(t.Context(), "spike"), time.Now().UTC()
	models, err := s.provider.Models(ctx)
	if err != nil || len(models) != 1 {
		t.Fatalf("the server lists %d models (%s), want one", len(models), kindOf(err))
	}
	s.model = models[0].ID
	server := facts(ctx, baseURL, key)
	s.measure(ctx, wait)
	out := s.summarise()
	out.Started, out.Server, out.Revision = started.Format(time.RFC3339), server, "the server gives none"
	out.Evidence = "observation: the revision of the weights is not stated (CRITERIA.md)"
	b, _ := json.MarshalIndent(out, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "summary.json"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

var bearer = regexp.MustCompile(`(?i)^\s*authorization:\s*bearer\s+(\S+)\s*$`)

// TestMeasureToolCalling is the spike. The address and the file with the header of the key come from
// the environment, so that neither is on a command line or in a record.
func TestMeasureToolCalling(t *testing.T) {
	if *outDir == "" {
		t.Skip("-out is unset: nothing is measured")
	}
	baseURL, key := os.Getenv("S8A_BASE_URL"), ""
	if baseURL == "" || *combination == "" {
		t.Fatal("S8A_BASE_URL and -combination are needed")
	}
	if file := os.Getenv("S8A_HEADER_FILE"); file != "" {
		b, err := os.ReadFile(file)
		m := bearer.FindSubmatch(b)
		if err != nil || m == nil {
			t.Fatal("S8A_HEADER_FILE does not name a file with one authorization header")
		}
		key = string(m[1])
	}
	s := measureInto(t, filepath.Join(*outDir, *combination), baseURL, key, *pause)
	b, _ := json.MarshalIndent(s.Criteria, "", "  ")
	t.Logf("%s, %s: %d requests, %d runs, stopped %q, errors %v\n%s", s.Server, s.Model, s.Requests, s.Runs, s.Stopped, s.Errors, b)
}
