// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	toolmcp "github.com/mutex-solutions/aiops-platform/plugins/tool-mcp"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The files of the fixture directory of a pack, fixtures/<system>-<version>/ (ADR-047 decision 84).
const (
	ScriptFile   = "scenario.yaml"
	FiringFile   = "alert-firing.json"
	ResolvedFile = "alert-resolved.json"
	ListFile     = "tool-list.json"
	CallsDir     = "calls"
	CassetteFile = "model.cassette.jsonl"
	LicenseFile  = "LICENSE" // of the server, beside its texts
)

// The instantiable plugins of a pack that the scenario puts in touch with the fixtures.
const (
	toolPlugin   = toolmcp.ID
	jsonPlugin   = "aiops/signal-ingest-generic-json"
	noticePlugin = "aiops/notifier-webhook"
)

// script is scenario.yaml.
type script struct {
	// Alert is the family of the two payloads, by which the scenario finds the route. Path names the
	// route itself, /v1/ingest/<row>, for a family that the pack's own plugin parses.
	Alert struct{ Family, Path string }
	// Entity is the correlation key that the incident has to be on, such as host:ext/db-1.
	Entity string
	// Signals are those that the footer of the first message has to list, and no others.
	Signals []string
	// Calls has the arguments of one call or more for each tool that the pack offers. The recorder makes
	// them, and the turns of the model ask for them again.
	Calls map[string][]map[string]any
}

// List is tool-list.json: the recorded list of a server under an open licence with its attribution, or
// the names alone of another one, whose tools the row then describes.
type List struct {
	Attribution string          `json:"attribution,omitempty"`
	Tools       json.RawMessage `json:"tools,omitempty"`
	Names       []string        `json:"names,omitempty"`
}

// Call is one call of calls/<tool>.json: the arguments with the result of an MCP server, or with the
// requests that a tool of the default pack makes of a store.
type Call struct {
	Arguments map[string]any  `json:"arguments"`
	Answer    json.RawMessage `json:"answer,omitempty"`
	Exchanges []Exchange      `json:"exchanges,omitempty"`
}

// Exchange is one request of a store and its answer.
type Exchange struct {
	Path   string     `json:"path"` // behind the prefix of the API
	Params url.Values `json:"params"`
	Status int        `json:"status"`
	Body   string     `json:"body"`
}

// row is one row of the bundle of a pack.
type row struct {
	ID, Plugin string
	Config     map[string]any
}

// pack is what the scenario reads.
type pack struct {
	id, name         string // "" for the default pack
	manifest, bundle []byte
	rows             []row
	dir, fixtures    string // the directory, and the one of the fixtures
	script           script
	path             string // of the alert
	firing, resolved []byte
	list             json.RawMessage // the tools that the server lists, an array, nil for none
	digest           string          // of that list where it is made of names, "" where it is the recorded one
	calls            map[string][]Call
}

// read reads the pack in dir. What it finds wrong is a failure of the scenario, one line each.
func read(dir string) (*pack, []string) {
	p := &pack{dir: dir, calls: map[string][]Call{}}
	var faults []string
	fault := func(format string, a ...any) { faults = append(faults, fmt.Sprintf(format, a...)) }
	if err := p.readRows(); err != nil {
		return p, []string{err.Error()}
	}
	found, _ := fs.Glob(os.DirFS(dir), "fixtures/*/"+ScriptFile)
	if len(found) != 1 {
		return p, []string{fmt.Sprintf("fixtures/<system>-<version>/%s: the pack has %d of them, want one: the directory of the recording that proves it (ADR-047 decision 84)", ScriptFile, len(found))}
	}
	at := path.Dir(found[0])
	p.fixtures = filepath.Join(dir, filepath.FromSlash(at))
	file := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(p.fixtures, filepath.FromSlash(name)))
		if err != nil {
			fault("%s/%s: %v", at, name, unpath(err))
		}
		return b
	}
	d := yaml.NewDecoder(bytes.NewReader(file(ScriptFile)))
	d.KnownFields(true)
	if err := d.Decode(&p.script); err != nil {
		return p, append(faults, fmt.Sprintf("%s/%s: %v", at, ScriptFile, err))
	}
	if _, err := entity.Parse(p.script.Entity); err != nil {
		fault("%s/%s: entity: %v", at, ScriptFile, err)
	}
	var err error
	if p.path, err = p.route(); err != nil {
		fault("%s/%s: alert: %v", at, ScriptFile, err)
	}
	p.firing, p.resolved = file(FiringFile), file(ResolvedFile)
	for name, b := range map[string][]byte{FiringFile: p.firing, ResolvedFile: p.resolved} {
		if b != nil && !json.Valid(b) {
			fault("%s/%s: it is not JSON", at, name)
		}
	}
	rules := rulesOf(dir, func(string, bool, string, ...any) {}) // step 3 says what is wrong with them
	if len(rules) > 0 && json.Valid(p.firing) && !slices.ContainsFunc(rules, func(r rule) bool { return proves(p.firing, r) }) {
		fault("%s/%s: it carries the rule_id and the rule_pack of no rule of content/rules/, so nothing proves the rule pack: record the alert of one of them", at, FiringFile)
	}
	file(CassetteFile)
	if p.offers() {
		if b := file(ListFile); b != nil {
			if err := p.readList(b); err != nil {
				fault("%s/%s: %v", at, ListFile, err)
			}
		}
	}
	for _, name := range p.offered() {
		if len(p.script.Calls[name]) == 0 {
			fault("%s/%s: calls has none of the tool %s, which the pack offers", at, ScriptFile, name)
			continue
		}
		b := file(CallsDir + "/" + name + ".json")
		if b == nil {
			continue
		}
		var calls []Call
		if err := json.Unmarshal(b, &calls); err != nil {
			fault("%s/%s/%s.json: %v", at, CallsDir, name, err)
		}
		p.calls[name] = calls
	}
	return p, append(faults, Credentials(dir)...)
}

// unpath is err without the path of this machine that an error of a file begins with.
func unpath(err error) error {
	if e, ok := err.(*fs.PathError); ok {
		return e.Err
	}
	return err
}

func (p *pack) readRows() error {
	var err error
	if p.manifest, err = os.ReadFile(filepath.Join(p.dir, "plugin.yaml")); os.IsNotExist(err) {
		return nil // a recording for the default pack
	}
	if err == nil {
		p.bundle, err = os.ReadFile(filepath.Join(p.dir, "bundle.yaml"))
	}
	var m struct{ ID string }
	if err == nil {
		err = yaml.Unmarshal(p.manifest, &m)
	}
	var items []struct{ Insert []row }
	if err == nil {
		err = yaml.Unmarshal(p.bundle, &items)
	}
	if err != nil {
		return fmt.Errorf("the pack does not read: %w", unpath(err))
	}
	p.id = m.ID
	_, p.name, _ = strings.Cut(m.ID, "/")
	for _, it := range items {
		p.rows = append(p.rows, it.Insert...)
	}
	return nil
}

// route is the path that the sender of the family posts to.
func (p *pack) route() (string, error) {
	const router = signals.Prefix + "signal-ingest-alert-webhook"
	switch f := p.script.Alert; {
	case f.Path != "":
		if !strings.HasPrefix(f.Path, signals.Prefix) {
			return "", fmt.Errorf("the path %q is none of a sender, %s<row>", f.Path, signals.Prefix)
		}
		return f.Path, nil
	case f.Family == "alert-router":
		return router, nil
	case f.Family == "generic-json":
		for _, r := range p.rows {
			if r.Plugin == jsonPlugin {
				return signals.Prefix + p.name + ":" + r.ID, nil
			}
		}
		return signals.Prefix + "signal-ingest-generic-json", nil
	}
	return "", fmt.Errorf("the family %q is neither alert-router nor generic-json: name the route of another one by its path", p.script.Alert.Family)
}

func (p *pack) offers() bool {
	return slices.ContainsFunc(p.rows, func(r row) bool { return r.Plugin == toolPlugin })
}

// offered are the names of the tools that the pack offers, as the harness gets them. For the default pack
// they are those that the recording has calls of: a site has no store for each of its signals.
func (p *pack) offered() (out []string) {
	if p.id == "" {
		for name := range p.script.Calls {
			out = append(out, name)
		}
	}
	for _, r := range p.rows {
		for _, name := range allowed(r) {
			out = append(out, toolmcp.NameOf(name))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// allowed are the names of allow of a row of tool-mcp.
func allowed(r row) (out []string) {
	list, _ := r.Config["allow"].([]any)
	for _, x := range list {
		if name, ok := x.(string); ok && r.Plugin == toolPlugin {
			out = append(out, name)
		}
	}
	return out
}

// runbook is the host runbook of a row of tool-mcp as a file of content/, "" for none.
func (p *pack) runbook(r row) string {
	name, _ := r.Config["runbook"].(string)
	if r.Plugin != toolPlugin {
		return ""
	}
	return strings.TrimPrefix(name, p.id+"/")
}

// readList reads tool-list.json. A list of names alone is served with what the rows say of the tools, and
// the site then takes the digest of that: what the live server says is under its own terms, and the row
// of a real site compares it.
func (p *pack) readList(b []byte) error {
	var l List
	if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	if p.list = l.Tools; l.Tools != nil {
		if l.Attribution == "" {
			return fmt.Errorf("it has the texts of the server and no attribution (ADR-047 decision 76)")
		}
		return nil
	}
	type tool struct {
		Name        string         `json:"name"`
		Description string         `json:"description,omitempty"`
		Schema      map[string]any `json:"inputSchema"`
	}
	var list []tool
	for _, name := range l.Names {
		t := tool{Name: name, Schema: map[string]any{"type": "object"}}
		for _, r := range p.rows {
			if own, ok := r.Config["describe"].(map[string]any); ok && slices.Contains(allowed(r), name) {
				t.Description, _ = own[name].(string)
			}
		}
		list = append(list, t)
	}
	var err error
	if p.list, err = json.Marshal(list); err == nil {
		var is toolmcp.Recorded
		is, err = toolmcp.Read(p.list)
		p.digest = is.Digest
	}
	return err
}

// credentials are the forms of a credential that no file of a pack holds. They are of what a service
// issues, so that no word of a query or a description is one.
var credentials = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----` +
	`|\b(?:AKIA|ASIA)[0-9A-Z]{16}\b` +
	`|\bgh[pousr]_[A-Za-z0-9]{30,}|\bgithub_pat_[A-Za-z0-9_]{30,}|\bglpat-[A-Za-z0-9_-]{20,}` +
	`|\bxox[abeprs]-[A-Za-z0-9-]{10,}|\bgls[ac]_[A-Za-z0-9_]{20,}|\bsk-[A-Za-z0-9_-]{20,}` +
	`|\baiops-in\.[a-z0-9-]+\.[A-Za-z0-9_-]{20,}` +
	`|\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*` +
	`|(?i:\b(?:bearer|basic) [A-Za-z0-9._~+/-]{20,}=*)` +
	`|[a-z][a-z0-9+.-]*://[^/\s:@"']+:[^/\s:@"'<>$]{3,}@`)

// Credentials names each file of content/ and fixtures/ of the pack in dir that holds a credential,
// and never what it holds.
func Credentials(dir string) (out []string) {
	for _, top := range []string{"content", "fixtures"} {
		_ = filepath.WalkDir(filepath.Join(dir, top), func(f string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil
			}
			b, err := os.ReadFile(f)
			rel, _ := filepath.Rel(dir, f)
			rel = filepath.ToSlash(rel)
			if err != nil {
				out = append(out, fmt.Sprintf("%s: %v", rel, unpath(err)))
			} else if at := credentials.FindIndex(b); at != nil {
				out = append(out, fmt.Sprintf("%s:%d: it holds what looks like a credential: record it again without, or write another text there", rel, 1+bytes.Count(b[:at[0]], []byte("\n"))))
			}
			return nil
		})
	}
	return out
}

// far is what the pack reaches, on one address of this host: its MCP server at /mcp, the stores of the
// default pack, and at /notices whatever takes a message.
type far struct {
	p   *pack
	url string

	mu  sync.Mutex
	not []string // what was asked for and has no recorded answer
}

func (f *far) miss(format string, a ...any) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := "tools: " + fmt.Sprintf(format, a...)
	if !slices.Contains(f.not, s) {
		f.not = append(f.not, s)
	}
	return s
}

func (f *far) missed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.not)
}

func (f *far) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/mcp":
		f.mcp(w, r)
	case r.URL.Path == "/notices":
	default:
		f.store(w, r)
	}
}

// mcp speaks as much of the protocol over Streamable HTTP as a client that lists and calls tools needs:
// each answer is one JSON object, there is no session and no stream of the server's own.
func (f *far) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "this server has no stream", http.StatusMethodNotAllowed)
		return
	}
	var q struct {
		ID     json.RawMessage
		Method string
		Params struct {
			ProtocolVersion string
			Name            string
			Arguments       map[string]any
		}
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil {
		http.Error(w, "no request of the protocol", http.StatusBadRequest)
		return
	}
	var result, fault any
	switch q.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": q.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "fixtures", "version": Version}}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": f.p.list}
	case "tools/call":
		if a := f.answer(toolmcp.NameOf(q.Params.Name), q.Params.Arguments); a != nil {
			result = a.Answer
		} else {
			fault = map[string]any{"code": -32603, "message": f.miss("the harness calls %s with %s, and no recording answers that", q.Params.Name, shown(q.Params.Arguments))}
		}
	default:
		if q.ID == nil { // a notification
			w.WriteHeader(http.StatusAccepted)
			return
		}
		http.Error(w, "no such method", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	if fault != nil {
		out["error"] = fault
	} else {
		out["result"] = result
	}
	_ = json.NewEncoder(w).Encode(out)
}

// shown is v as JSON that escapes nothing which JSON lets stand.
func shown(v any) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // what comes here came out of JSON or YAML
	return strings.TrimSuffix(b.String(), "\n")
}

// answer is the recorded call of the tool with the arguments, nil for none.
func (f *far) answer(name string, args map[string]any) *Call {
	for i, c := range f.p.calls[name] {
		if len(c.Arguments) == 0 && len(args) == 0 || reflect.DeepEqual(c.Arguments, args) {
			return &f.p.calls[name][i]
		}
	}
	return nil
}

// store answers the requests of the default pack.
func (f *far) store(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	for _, calls := range f.p.calls {
		for _, c := range calls {
			for _, x := range c.Exchanges {
				if x.Path == r.URL.Path && reflect.DeepEqual(x.Params, r.Form) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(x.Status)
					_, _ = io.WriteString(w, x.Body)
					return
				}
			}
		}
	}
	http.Error(w, f.miss("a tool asks for %s?%s, and no recording answers that", r.URL.Path, r.Form.Encode()), http.StatusNotFound)
}

// rule is an alert of content/rules/ of a pack.
type rule struct {
	file, name string
	labels     map[string]string
}

// rulesOf reads the alerts of content/rules/ of the pack in dir. It reads the form that rulers of several
// systems share, groups of rules with labels, and tells say of a file where it finds none.
func rulesOf(dir string, say func(file string, warning bool, format string, a ...any)) (out []rule) {
	_ = fs.WalkDir(os.DirFS(dir), "content/rules", func(name string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !slices.Contains([]string{".yml", ".yaml"}, path.Ext(name)) {
			return nil
		}
		var file struct {
			Groups []struct {
				Rules []struct {
					Alert  string
					Labels map[string]string
				}
			}
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err == nil {
			err = yaml.Unmarshal(b, &file)
		}
		if err != nil {
			say(name, false, "%v", unpath(err))
			return nil
		}
		n := 0
		for _, g := range file.Groups {
			n += len(g.Rules)
			for _, r := range g.Rules {
				if r.Alert != "" {
					out = append(out, rule{name, r.Alert, r.Labels})
				}
			}
		}
		if n == 0 {
			say(name, true, "it has no rule in the form that is read here, groups of rules with labels, so nothing in it is checked")
		}
		return nil
	})
	return out
}

// proves reports whether a recorded alert carries the rule_id and the rule_pack of r. They keep their names in
// the payload of every sender, since no label map gives them.
func proves(alert []byte, r rule) bool {
	var v any
	var in func(any) bool
	in = func(v any) bool {
		switch v := v.(type) {
		case map[string]any:
			if v["rule_pack"] == any(r.labels["rule_pack"]) && v["rule_id"] == any(r.labels["rule_id"]) {
				return true
			}
			return slices.ContainsFunc(slices.Collect(maps.Values(v)), in)
		case []any:
			return slices.ContainsFunc(v, in)
		}
		return false
	}
	return r.labels["rule_pack"] != "" && r.labels["rule_id"] != "" && json.Unmarshal(alert, &v) == nil && in(v)
}

// lintRules holds the rules of the pack to the labels by which the platform knows one (ADR-026 decision 3), and
// says which of them no recorded alert proves. What a rule names by its expression no reader of the file sees:
// that it is one entity is what the scenario proves, on the alert of the rule.
func lintRules(dir string, say func(file string, warning bool, format string, a ...any)) {
	var alert []byte
	if found, _ := fs.Glob(os.DirFS(dir), "fixtures/*/"+FiringFile); len(found) == 1 {
		alert, _ = os.ReadFile(filepath.Join(dir, filepath.FromSlash(found[0])))
	}
	for _, r := range rulesOf(dir, say) {
		for _, label := range []string{"rule_id", "rule_pack"} {
			if r.labels[label] == "" {
				say(r.file, false, "the rule %s has no label %s", r.name, label)
			}
		}
		if t := r.labels["signal_type"]; !slices.Contains(signals.SignalTypes(), t) {
			say(r.file, false, "the rule %s has the signal_type %q, which is none of %q", r.name, t, signals.SignalTypes())
		}
		var on []string
		for _, names := range [][]string{{"service"}, {"workload"}, {"host_id", "host_name", "node", "fleet_collector_id"}} {
			if i := slices.IndexFunc(names, func(n string) bool { return r.labels[n] != "" }); i >= 0 {
				on = append(on, names[i])
			}
		}
		if len(on) > 1 {
			say(r.file, false, "the rule %s names more than one entity, by the labels %s", r.name, strings.Join(on, " and "))
		}
		if alert != nil && !proves(alert, r) {
			say(r.file, true, "no recorded alert is of the rule %s, so nothing proves it", r.name)
		}
	}
}

// Lint is the part of step 3 of plugin check that is about a pack (07-c4-plugin-sdk.md section 8.3): a row
// of tool-mcp has the digest of the recorded tool list and offers no tool of it that says that it writes,
// the rules of a rule pack have their labels, and no file holds a credential. It runs nothing.
func Lint(dir string) (out []launch.Diagnostic) {
	tell := func(file string, warning bool, format string, a ...any) {
		out = append(out, launch.Diagnostic{Check: "3", File: file, Text: fmt.Sprintf(format, a...), Warning: warning})
	}
	say := func(file, format string, a ...any) { tell(file, false, format, a...) }
	for _, s := range Credentials(dir) {
		say("", "%s", s)
	}
	lintRules(dir, tell)
	p := &pack{dir: dir}
	if err := p.readRows(); err != nil || !p.offers() {
		return out // step 1 says what is wrong with the manifest, and the gate with the bundle
	}
	for _, r := range p.rows {
		if name := p.runbook(r); name != "" {
			if at, err := os.Stat(filepath.Join(dir, "content", filepath.FromSlash(path.Clean("/"+name)))); err != nil || !at.Mode().IsRegular() {
				say("bundle.yaml", "the row %s names the runbook %s, and content/ has no such file", r.ID, name)
			}
		}
	}
	var is toolmcp.Recorded
	open := false
	found, _ := fs.Glob(os.DirFS(dir), "fixtures/*/"+ListFile)
	for _, name := range found {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err == nil {
			err = p.readList(b)
		}
		if err == nil {
			is, err = toolmcp.Read(p.list)
		}
		if err != nil {
			say(name, "%v", unpath(err))
			return out
		}
		open = p.digest == ""
		if b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path.Dir(name)), LicenseFile)); open && len(bytes.TrimSpace(b)) == 0 {
			say(name, "it has the texts of the server, and no %s with the text of its licence is beside it: put it there (07-c4-plugin-sdk.md section 8.4)", LicenseFile)
		}
	}
	if len(found) > 1 {
		say("", "fixtures/<system>-<version>/%s: the pack has %d of them, want the one of its server (ADR-047 decision 84)", ListFile, len(found))
	}
	if len(found) != 1 { // with none, as in a fresh pack, step 5 says what is to be recorded
		return out
	}
	for _, r := range p.rows {
		if r.Plugin != toolPlugin {
			continue
		}
		switch got, _ := r.Config["toolListDigest"].(string); {
		case got == "":
			say("bundle.yaml", "the row %s has no toolListDigest, by which it knows the recorded tool list", r.ID)
		case open && got != is.Digest:
			say("bundle.yaml", "the row %s has the toolListDigest %s, and that of %s is %s", r.ID, got, found[0], is.Digest)
		}
		reads, _ := r.Config["reads"].([]any)
		for _, name := range allowed(r) {
			if is.Each[name] == "" {
				say("bundle.yaml", "the row %s allows %s, which %s does not have", r.ID, name, found[0])
			} else if why := is.Writes[name]; why != "" && !slices.Contains(reads, any(name)) {
				say("bundle.yaml", "the row %s allows %s, and %s: a pack offers tools that read (ADR-047 decision 96)", r.ID, name, why)
			}
			if own, _ := r.Config["describe"].(map[string]any); !open && own[name] == nil {
				say("bundle.yaml", "the row %s allows %s with no text in describe, and %s has none of the server, whose licence is not open", r.ID, name, found[0])
			}
		}
	}
	return out
}

// Credential is the value of every secret that a row of a pack names, while it is replayed. It has the form
// of a user with a password, which is what a scheme basic takes.
const Credential = "scenario:replayed"

// Tape is the recording of a pack for the suites of the registries that its rows feed.
type Tape struct{ p *pack }

// Row is one row of the pack with a far end of its own, which replays the recording.
type Row struct {
	Config           any    // as the pack has it, with the far end as its endpoint
	Secret           string // the name of the one that it reads, "" for none
	Calls            []tools.InvokeRequest
	Firing, Resolved []byte
	Break            func() // has the far end fail from now on

	p  *pack
	id string
}

// Read reads the recording of the pack in dir for the suite of the registry def, and says what of it is
// not as it has to be.
func Read(dir, def string) (*Tape, []string) {
	p, faults := read(dir)
	if len(faults) == 0 && def == "signals" && p.script.Alert.Family != "generic-json" {
		faults = []string{"scenario.yaml: the alert is of the family " + p.script.Alert.Family + ", and the rows of signal-ingest-generic-json take payloads of the family generic-json"}
	}
	return &Tape{p}, faults
}

// Row returns the row id.
func (x *Tape) Row(t testing.TB, id string) *Row { return (&Row{p: x.p, id: id}).Again(t) }

// Again returns the row with another far end, for another case.
func (r *Row) Again(t testing.TB) *Row {
	f := &far{p: r.p}
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if broken.Load() {
			http.Error(w, "the far end fails", http.StatusBadGateway)
			return
		}
		f.ServeHTTP(w, q)
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	out := &Row{p: r.p, id: r.id, Firing: r.p.firing, Resolved: r.p.resolved, Break: func() { broken.Store(true) }}
	for _, one := range r.p.rows {
		if one.ID != r.id {
			continue
		}
		var err error // as the launcher reads it from a layer
		if out.Config, err = boot.ParseConfig("bundle.yaml", []byte(shown(r.p.repointed(one, srv.URL)))); err != nil {
			t.Fatal(err)
		}
		auth, _ := one.Config["auth"].(map[string]any)
		out.Secret, _ = auth["secret"].(string)
		for _, name := range allowed(one) {
			for _, c := range r.p.calls[toolmcp.NameOf(name)] {
				out.Calls = append(out.Calls, tools.InvokeRequest{Name: toolmcp.NameOf(name), Args: json.RawMessage(shown(c.Arguments))})
			}
		}
	}
	return out
}

// repointed is the config of a row whose far end is at url.
func (p *pack) repointed(r row, url string) map[string]any {
	config := maps.Clone(r.Config)
	if config == nil {
		config = map[string]any{}
	}
	switch r.Plugin {
	case toolPlugin:
		config["endpoint"] = url + "/mcp"
		delete(config, "ca")
		if p.digest != "" {
			config["toolListDigest"] = p.digest
		}
	case noticePlugin:
		config["url"] = url + "/notices"
	}
	return config
}
