// SPDX-License-Identifier: Apache-2.0

package push

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

// clusterScope is the scope of the objects that have no namespace.
const clusterScope = "_cluster"

// payload is findings/1 (ADR-018 decision 3).
type payload struct {
	Schema   string            `json:"schema"`
	Cluster  string            `json:"cluster"`
	Scanner  string            `json:"scanner"`
	Scope    string            `json:"scope"`
	Complete bool              `json:"complete"`
	TakenAt  time.Time         `json:"takenAt"`
	Format   string            `json:"format"`
	Items    []json.RawMessage `json:"items"`
}

// listing is what a scanner has of one scope at one time.
type listing struct {
	scope string
	at    time.Time
	whole bool // nothing of the scope is missing, as far as the listing knows
	items []json.RawMessage
}

// raw is v in JSON without the escapes of HTML, which would make a message larger than it is.
func raw(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // of what was read from JSON
	return bytes.TrimSpace(b.Bytes())
}

// size is how long the payload p is with items in it.
func size(p payload, items []json.RawMessage) int {
	p.Items = []json.RawMessage{}
	n := len(raw(p))
	for _, i := range items {
		n += len(i) + 1
	}
	return n
}

// split makes the payloads of l, each under the limit of the body. A scope that does not fit is one of
// each kind of resource. A kind that does not fit is sent in pieces that say they are incomplete, so
// they open and fix findings and close none by absence; cut says that there are such, and lost how
// many results fit into no payload at all (ADR-018 decision 3).
func split(p payload, l listing) (out []payload, cut bool, lost int) {
	p.Scope, p.TakenAt, p.Complete, p.Items = l.scope, l.at, l.whole, append([]json.RawMessage{}, l.items...)
	if size(p, p.Items) <= signals.MaxBody {
		return []payload{p}, false, 0
	}
	byKind := map[string][]part{}
	for _, i := range l.items {
		for _, x := range parts(p.Format, i) {
			byKind[x.kind] = append(byKind[x.kind], x)
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(byKind)) {
		p.Scope = l.scope + "/" + kind
		var pieces [][]json.RawMessage
		room := signals.MaxBody - size(p, nil)
		left, none := room, 0
		for todo := byKind[kind]; len(todo) > 0; {
			x := todo[0]
			todo = todo[1:]
			i := x.item()
			if len(i)+1 > room {
				a, b, ok := x.halves()
				if !ok {
					none++
					continue
				}
				todo = append([]part{a, b}, todo...)
				continue
			}
			if len(pieces) == 0 || len(i)+1 > left {
				pieces, left = append(pieces, nil), room
			}
			pieces[len(pieces)-1] = append(pieces[len(pieces)-1], i)
			left -= len(i) + 1
		}
		if len(pieces) == 0 { // the scope is there, or its findings would close as gone
			pieces = [][]json.RawMessage{{}}
		}
		for _, items := range pieces {
			q := p
			q.Items, q.Complete = items, l.whole && len(pieces) == 1 && none == 0
			out = append(out, q)
		}
		cut, lost = cut || len(pieces) > 1, lost+none
	}
	return out, cut, lost
}

// part is an object of a scanner with those of its results that are on resources of one kind.
type part struct {
	kind  string
	head  map[string]json.RawMessage // its other fields
	field string                     // the name of the list
	list  []json.RawMessage
}

func (p part) item() json.RawMessage {
	m := maps.Clone(p.head)
	m[p.field] = raw(p.list)
	return raw(m)
}

// halves cuts the list in two, or the resources of the one result in it.
func (p part) halves() (a, b part, ok bool) {
	a, b = p, p
	if n := len(p.list); n > 1 {
		a.list, b.list = p.list[:n/2], p.list[n/2:]
		return a, b, true
	}
	r := result{}
	if p.field != "results" || r.read(p.list[0]) != nil || len(r.on) < 2 {
		return a, b, false
	}
	n := len(r.on) / 2
	a.list, b.list = []json.RawMessage{r.with(r.on[:n])}, []json.RawMessage{r.with(r.on[n:])}
	return a, b, true
}

// target is a resource that a result is on, with the list of the result that names it: resources in
// the reports of wgpolicyk8s.io, and subjects in those of openreports.io.
type target struct {
	field, kind string
	raw         json.RawMessage
}

// result is one result of a report.
type result struct {
	fields map[string]json.RawMessage
	on     []target
	source string
}

func (r *result) read(b json.RawMessage) error {
	if err := json.Unmarshal(b, &r.fields); err != nil {
		return err
	}
	_ = json.Unmarshal(r.fields["source"], &r.source)
	for _, field := range []string{"resources", "subjects"} {
		var list []json.RawMessage
		if b := r.fields[field]; b != nil {
			if err := json.Unmarshal(b, &list); err != nil {
				return err
			}
		}
		for _, x := range list {
			r.on = append(r.on, target{field, kindOf(x), x})
		}
	}
	return nil
}

// with is the result on some of its resources alone.
func (r result) with(on []target) json.RawMessage {
	m := maps.Clone(r.fields)
	delete(m, "resources")
	delete(m, "subjects")
	lists := map[string][]json.RawMessage{}
	for _, t := range on {
		lists[t.field] = append(lists[t.field], t.raw)
	}
	for field, list := range lists {
		m[field] = raw(list)
	}
	return raw(m)
}

func kindOf(object json.RawMessage) string {
	var o struct{ Kind string }
	_ = json.Unmarshal(object, &o)
	return o.Kind
}

// parts divides an item by the kind of the resource, which for a result that names none is that of the
// scope of its report.
func parts(format string, item json.RawMessage) (out []part) {
	var head map[string]json.RawMessage
	if json.Unmarshal(item, &head) != nil {
		return nil
	}
	if format == "kubescape" {
		var id string
		var list []json.RawMessage
		_, _ = json.Unmarshal(head["resourceID"], &id), json.Unmarshal(head["controls"], &list)
		_, kind := resource(id)
		return []part{{cmp.Or(kind, "_"), head, "controls", list}}
	}
	var list []json.RawMessage
	_ = json.Unmarshal(head["results"], &list)
	at := map[string]int{}
	add := func(kind string, r json.RawMessage) {
		kind = cmp.Or(kind, "_")
		i, there := at[kind]
		if !there {
			i = len(out)
			at[kind] = i
			out = append(out, part{kind, head, "results", nil})
		}
		out[i].list = append(out[i].list, r)
	}
	for _, b := range list {
		var r result
		if r.read(b) != nil {
			continue
		}
		if len(r.on) == 0 {
			add(kindOf(head["scope"]), b)
			continue
		}
		of := map[string][]target{}
		for _, t := range r.on {
			of[t.kind] = append(of[t.kind], t)
		}
		for _, kind := range slices.Sorted(maps.Keys(of)) {
			add(kind, r.with(of[kind]))
		}
	}
	return out
}

// left counts the results of a report that are no findings of the scanner, and those by which it says
// that it does not know.
type left struct {
	others   int // of another scanner that reports in the same kinds
	nameless int // on no resource
	errors   int // sent as they are
}

// tidy takes from a report what no finding needs: the managed fields, the annotations and the labels
// of the object, its summary, and the results that are not of the scanner. A result is of the scanner
// that its source names, such as KyvernoValidatingPolicy for kyverno, or that the label managed-by of
// the report names. One of a report that names nobody is of whoever is asked for. It returns nil for a
// report with no result left.
func tidy(item json.RawMessage, scanner string, n *left) (json.RawMessage, error) {
	var head, meta map[string]json.RawMessage
	if err := json.Unmarshal(item, &head); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(head["metadata"], &meta)
	var labels map[string]string
	var from string
	_, _ = json.Unmarshal(meta["labels"], &labels), json.Unmarshal(head["source"], &from)
	by := labels["app.kubernetes.io/managed-by"]
	for _, field := range []string{"managedFields", "annotations", "labels"} {
		delete(meta, field)
	}
	delete(head, "summary")
	head["metadata"] = raw(meta)
	var list, kept []json.RawMessage
	if b := head["results"]; b != nil {
		if err := json.Unmarshal(b, &list); err != nil {
			return nil, err
		}
	}
	for _, b := range list {
		var r result
		if err := r.read(b); err != nil {
			return nil, err
		}
		source := cmp.Or(r.source, from)
		switch {
		case (source != "" || by != "") && !strings.EqualFold(by, scanner) && !strings.Contains(strings.ToLower(source), strings.ToLower(scanner)):
			n.others++
		case len(r.on) == 0 && kindOf(head["scope"]) == "":
			n.nameless++
		default:
			if string(r.fields["result"]) == `"error"` {
				n.errors++
			}
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	head["results"] = raw(kept)
	return raw(head), nil
}
