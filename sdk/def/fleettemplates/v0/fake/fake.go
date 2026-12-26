// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the fleetTemplates definition. It keeps the whole
// contract with writers that no agent runs, so a test of a template or of a consumer needs no
// parser: what it composes has the shape of a configuration, and the caller of the suite says
// how to parse it. It checks the types of no field but enabled and optIn. Its guard has fixed
// limits, per row: a call may take one second, four calls may be in flight and others wait for
// their place, and three failed calls in a row open the breaker, which lets a trial through each
// 100 ms. It knows one tenant. It imports the standard library, sdk/kernel and its definition.
package fake

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Registry is a recording fleettemplates.Registry over the current activation of its plugin.
type Registry struct {
	mu    sync.Mutex
	cur   *activation // nil before an activation
	calls []Call
}

// Call is one recorded call of a template.
type Call struct {
	Name   string
	Values fleettemplates.Values
}

type activation struct {
	f     *Registry
	c     *kernel.Context
	table map[string]*registered // guarded by f.mu
}

type registered struct {
	c    *kernel.Context
	spec fleettemplates.Spec
	t    fleettemplates.Template
	g    *guard // of the row: the names of one activation share it
}

const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

type guard struct {
	places chan struct{}
	failed int       // guarded by the registry's mu: the calls that failed in a row
	until  time.Time // the same: when an open breaker lets the next trial through
}

var (
	_ fleettemplates.Registry = (*Registry)(nil)
	_ fleettemplates.Registry = (*activation)(nil)
)

// New returns an empty registry and the plugin that provides it. Each activation starts with no
// registration and provides a value with the methods of fleettemplates.Registry only.
func New() (*Registry, kernel.Plugin) {
	f := &Registry{}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/fleettemplates-fake", Provides: []kernel.AnyKey{fleettemplates.Key},
		Apply: func(c *kernel.Context, _ any) error {
			a := &activation{f: f, c: c, table: map[string]*registered{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return fleettemplates.Key.Provide(c, a)
		}})
}

// Calls returns every call of a template so far, in order, of every activation.
func (f *Registry) Calls() []Call { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.calls) }

// Contribution returns what is registered under name with the current activation.
func (f *Registry) Contribution(name string) (fleettemplates.Spec, fleettemplates.Template, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cur == nil || f.cur.table[name] == nil {
		return fleettemplates.Spec{}, nil, false
	}
	return f.cur.table[name].spec, f.cur.table[name].t, true
}

func (f *Registry) current() *activation { f.mu.Lock(); defer f.mu.Unlock(); return f.cur }

// Register adds t with the current activation.
func (f *Registry) Register(c *kernel.Context, s fleettemplates.Spec, t fleettemplates.Template) error {
	if a := f.current(); a != nil {
		return a.Register(c, s, t)
	}
	return kernel.ErrInactive
}

// Compose composes with the current activation.
func (f *Registry) Compose(ctx context.Context, in fleettemplates.Input) (fleettemplates.Output, error) {
	if a := f.current(); a != nil {
		return a.Compose(ctx, in)
	}
	return fleettemplates.Output{}, kernel.ErrInactive
}

// Validate validates with the current activation.
func (f *Registry) Validate(ctx context.Context, doc []byte) (fleettemplates.Document, error) {
	if a := f.current(); a != nil {
		return a.Validate(ctx, doc)
	}
	return fleettemplates.Document{}, kernel.ErrInactive
}

// Version is that of the current activation.
func (f *Registry) Version(ctx context.Context) string {
	if a := f.current(); a != nil {
		return a.Version(ctx)
	}
	return ""
}

// Inventory lists the names registered with the current activation.
func (f *Registry) Inventory() []string {
	if a := f.current(); a != nil {
		return a.Inventory()
	}
	return nil
}

func (a *activation) Register(c *kernel.Context, s fleettemplates.Spec, t fleettemplates.Template) error {
	leave, ok := a.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := s.Check(); err != nil {
		return err
	}
	r := &registered{c: c, spec: s, t: t, g: &guard{places: make(chan struct{}, inFlight)}}
	return c.Effect(fleettemplates.Label(s.Name), func() (kernel.Disposer, error) {
		a.f.mu.Lock()
		defer a.f.mu.Unlock()
		for _, o := range a.table {
			if o.spec.Name == s.Name || s.Feature != "" && o.spec.Feature == s.Feature {
				return nil, fmt.Errorf("%w: %s or its feature %q is registered", fleettemplates.ErrTemplate, s.Name, s.Feature)
			}
			if o.c.Std() == c.Std() {
				r.g = o.g
			}
		}
		a.table[s.Name] = r
		return func(context.Context) error {
			a.f.mu.Lock()
			defer a.f.mu.Unlock()
			delete(a.table, s.Name)
			return nil
		}, nil
	})
}

// rows returns the registrations by name, and the version that they give.
func (a *activation) rows() ([]*registered, string) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	rows := slices.SortedFunc(maps.Values(a.table), func(x, y *registered) int { return cmp.Compare(x.spec.Name, y.spec.Name) })
	version := "fake"
	for _, r := range rows {
		b, _ := json.Marshal(r.spec)
		version += ";" + string(b)
	}
	return rows, version
}

func (a *activation) Version(context.Context) string {
	leave, ok := a.c.Enter()
	if !ok {
		return ""
	}
	defer leave()
	_, v := a.rows()
	return v
}

func (a *activation) Inventory() []string {
	leave, ok := a.c.Enter()
	if !ok {
		return nil
	}
	defer leave()
	rows, _ := a.rows()
	var names []string
	for _, r := range rows {
		names = append(names, r.spec.Name)
	}
	return names
}

func (a *activation) Validate(_ context.Context, doc []byte) (fleettemplates.Document, error) {
	leave, ok := a.c.Enter()
	if !ok {
		return fleettemplates.Document{}, kernel.ErrInactive
	}
	defer leave()
	d, err := fleettemplates.ParseDocument(doc)
	rows, _ := a.rows()
	for key, block := range d.Features {
		i := slices.IndexFunc(rows, func(r *registered) bool { return r.spec.Feature == key })
		if i >= 0 {
			d.Features[key], err = rows[i].spec.Fill(block)
		} else if len(block) != 1 || block[fleettemplates.Enabled] != false {
			err = fmt.Errorf("no template has the key %s", key)
		}
		if err != nil {
			return fleettemplates.Document{}, fmt.Errorf("%w: features.%s: %w", fleettemplates.ErrDocument, key, err)
		}
	}
	return d, err
}

func (a *activation) Compose(ctx context.Context, in fleettemplates.Input) (fleettemplates.Output, error) {
	leave, ok := a.c.Enter()
	if !ok {
		return fleettemplates.Output{}, kernel.ErrInactive
	}
	defer leave()
	rows, version := a.rows()
	if version != in.Composer {
		return fleettemplates.Output{}, fleettemplates.ErrStale
	}
	if !in.Tier.Valid() || in.OS != "linux" && in.OS != "windows" {
		return fleettemplates.Output{}, fleettemplates.ErrInput
	}
	if !slices.ContainsFunc(rows, func(r *registered) bool { return r.spec.Name == fleettemplates.SelfMonitoring }) {
		return fleettemplates.Output{}, fleettemplates.ErrSelfMonitoring
	}
	var out strings.Builder
	for _, w := range [][2]string{{"metrics", `"metrics:write"`}, {"logs", `"logs:write"`}, {"profiles", `"profiles:write"`},
		{"otlp", `"traces:write", "metrics:write", "logs:write"`}} {
		fmt.Fprintf(&out, "writer %q {\n\tclient_secret_file = \"/etc/aiops-agent/client_secret\"\n\tscopes = [%s]\n}\n", w[0], w[1])
	}
	for _, r := range rows {
		block, err := chosen(r.spec, in.Pipelines)
		if err != nil {
			return fleettemplates.Output{}, err
		}
		if !r.spec.On(block, in.Tier) {
			continue
		}
		fields, err := literals(block)
		if err != nil {
			return fleettemplates.Output{}, err
		}
		body, err := a.body(ctx, r, fleettemplates.Values{Fields: fields, OS: in.OS, Arch: in.Arch, Tier: in.Tier})
		if err != nil {
			return fleettemplates.Output{}, fmt.Errorf("the template %s: %w", r.spec.Name, err)
		}
		fmt.Fprintf(&out, "declare %q {\n%s\n}\n", r.spec.Name, body)
	}
	return fleettemplates.NewOutput(out.String()), nil
}

// Drive calls each template once under ctx, for a host of tier A, with its defaults and a text
// that names the tenant in each string and each list (sdk/testkit/twotenants).
func (f *Registry) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	rows, _ := a.rows()
	for _, r := range rows {
		block, err := r.spec.Fill(nil)
		for name, value := range block {
			switch v := value.(type) {
			case string:
				block[name] = calllog.Text(ctx)
			case []any:
				block[name] = append(slices.Clone(v), calllog.Text(ctx))
			}
		}
		fields, ferr := literals(block)
		within, cancel := calllog.Entry(ctx)
		body, called := a.body(within, r, fleettemplates.Values{Fields: fields, OS: "linux", Arch: "amd64", Tier: fleettemplates.TierA})
		cancel()
		if errors.Is(called, fleettemplates.ErrWithheld) || errors.Is(called, fleettemplates.ErrStale) {
			errs = append(errs, fmt.Errorf("the template %q was not called: %w", r.spec.Name, called))
		}
		errs = append(errs, err, ferr, calllog.Check(ctx, r.spec.Name, fmt.Sprint(body, called)))
	}
	return errors.Join(errs...)
}

// literals returns the fields of a block but for the two switches. The strings and the lists of
// JSON are literals here too.
func literals(block fleettemplates.Feature) (map[string]string, error) {
	out := map[string]string{}
	for name, value := range block {
		if name != fleettemplates.Enabled && name != fleettemplates.OptIn {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(value); err != nil {
				return nil, err
			}
			out[name] = strings.TrimSpace(b.String())
		}
	}
	return out, nil
}

// chosen returns the block of s, whole, of the document of the highest priority that states it.
func chosen(s fleettemplates.Spec, pipelines []fleettemplates.Selected) (fleettemplates.Feature, error) {
	var from *fleettemplates.Document
	for i := range pipelines {
		d := &pipelines[i].Document
		if d.Features[s.Feature] != nil && (from == nil || d.Metadata.Priority > from.Metadata.Priority) {
			from = d
		}
	}
	if from == nil {
		return s.Fill(nil)
	}
	return s.Fill(from.Features[s.Feature])
}

// body calls the template of r under the guard of its row.
func (a *activation) body(ctx context.Context, r *registered, v fleettemplates.Values) (string, error) {
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	select {
	case r.g.places <- struct{}{}:
		defer func() { <-r.g.places }()
	case <-within.Done():
		return "", fmt.Errorf("%w: %w", fleettemplates.ErrWithheld, within.Err())
	}
	a.f.mu.Lock()
	open := r.g.failed >= breakAfter && time.Now().Before(r.g.until)
	if !open {
		r.g.until = time.Now().Add(rest)
		a.f.calls = append(a.f.calls, Call{Name: r.spec.Name, Values: v})
	}
	a.f.mu.Unlock()
	if open {
		return "", fleettemplates.ErrWithheld
	}
	done, ok := r.c.Enter()
	if !ok {
		return "", fleettemplates.ErrStale
	}
	defer done()
	body, err := func() (out string, err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("it panicked: %v", p)
			}
		}()
		return r.t.Body(within, v)
	}()
	if err == nil {
		_, _, err = Scan(body)
	}
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if err == nil {
		r.g.failed = 0
	} else if ctx.Err() == nil {
		r.g.failed++
		r.g.until = time.Now().Add(rest)
	}
	return body, err
}

// Scan is the parser of the fake: it knows strings, comments and brackets. It returns text with
// the comments gone and each string as "", which is what is not a string in it, and the value of
// each string. It refuses a string that does not end or unquote, and brackets that do not match.
func Scan(text string) (code string, values []string, err error) {
	var out strings.Builder
	var open []byte
	pairs := map[byte]byte{'}': '{', ']': '[', ')': '('}
	for i := 0; i < len(text); i++ {
		switch ch := text[i]; {
		case strings.HasPrefix(text[i:], "//"):
			i += len(strings.SplitN(text[i:], "\n", 2)[0]) - 1
		case strings.HasPrefix(text[i:], "/*"):
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return "", nil, fmt.Errorf("a comment does not end")
			}
			i += end + 3
		case ch == '"' || ch == '`':
			lit, err := strconv.QuotedPrefix(text[i:])
			if err != nil {
				return "", nil, fmt.Errorf("a string at %d: %w", i, err)
			}
			v, _ := strconv.Unquote(lit)
			values = append(values, v)
			out.WriteString(`""`)
			i += len(lit) - 1
		case ch == '{' || ch == '[' || ch == '(':
			open = append(open, ch)
			out.WriteByte(ch)
		case pairs[ch] != 0:
			if len(open) == 0 || open[len(open)-1] != pairs[ch] {
				return "", nil, fmt.Errorf("the %c at %d closes nothing", ch, i)
			}
			open = open[:len(open)-1]
			out.WriteByte(ch)
		default:
			out.WriteByte(ch)
		}
	}
	if len(open) > 0 {
		return "", nil, fmt.Errorf("a %c is not closed", open[len(open)-1])
	}
	return out.String(), values, nil
}
