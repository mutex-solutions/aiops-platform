// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/run/collect"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// tenant is the one of a self-host.
const tenant = "default"

// maxAnswer bounds an answer, which is held whole.
const maxAnswer = 64 << 20

// server is a remote as it is asked.
type server struct {
	remote
	client *http.Client
}

func (r remote) open() (*server, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if r.CA != "" {
		b, err := os.ReadFile(r.CA)
		if err != nil {
			return nil, err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(b) {
			return nil, fmt.Errorf("%s holds no certificate", r.CA)
		}
		t.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &server{r, &http.Client{Transport: t, Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// patiently calls ask up to four times over some 40 s, while it says that another time may fare better: a
// reading takes days, and whoever is asked may be away for a moment.
func patiently(ctx context.Context, ask func() (again bool, err error)) error {
	for _, pause := range []time.Duration{time.Second, 10 * time.Second, 30 * time.Second, 0} {
		again, err := ask()
		if err == nil || !again || pause == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	return nil
}

// get reads path into out, unless that is nil.
func (s *server) get(ctx context.Context, path string, query url.Values, out any) (b []byte, err error) {
	err = patiently(ctx, func() (again bool, err error) { b, again, err = s.once(ctx, path, query); return again, err })
	if err != nil || out == nil {
		return b, err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return nil, fmt.Errorf("the answer to %s: %w", path, err)
	}
	return b, nil
}

// once makes one request with the token, which is read each time since a site may renew it, and says
// whether another one may fare better.
func (s *server) once(ctx context.Context, path string, query url.Values) (b []byte, again bool, err error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.URL, "/")+path, nil)
	if err != nil {
		return nil, false, err
	}
	r.URL.RawQuery = query.Encode()
	if s.Token != "" {
		token, err := os.ReadFile(s.Token)
		if err != nil {
			return nil, false, err
		}
		r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	}
	res, err := s.client.Do(r)
	if err != nil {
		return nil, true, err
	}
	defer res.Body.Close()
	b, err = io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	switch {
	case err != nil:
		return nil, true, err
	case len(b) > maxAnswer:
		return nil, false, fmt.Errorf("the answer to %s is larger than %d bytes", path, maxAnswer)
	case res.StatusCode != http.StatusOK:
		return nil, res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests, fmt.Errorf("%s is answered %s: %.300s", path, res.Status, b)
	}
	return b, false, nil
}

// site is the product, as a person with the role viewer and as its read tools see it.
type site struct {
	api, stores, cluster *server
	metrics              string // the prefix of the route
	database             string // the file with the address
}

func (s *settings) site() (*site, error) {
	out := &site{metrics: s.Stores.Metrics, database: s.Database}
	var err error
	if out.api, err = s.API.open(); err != nil {
		return nil, err
	}
	if out.stores, err = s.Stores.open(); err != nil {
		return nil, err
	}
	if s.Cluster != nil {
		out.cluster, err = s.Cluster.open()
	}
	return out, err
}

// ofAlerts reads incidents, the newest first, without those of a control of the compliance pillar. A control
// that fails has no alert and may stay open for good, and no fault of the lab joins it.
func (s *site) ofAlerts(ctx context.Context, query url.Values) ([]incidents.Record, error) {
	var page struct{ Incidents []incidents.Record }
	_, err := s.api.get(ctx, "/v1/incidents", query, &page)
	return slices.DeleteFunc(page.Incidents, func(r incidents.Record) bool { return r.Key.Kind() == entity.Control }), err
}

// open are the incidents that have not ended.
func (s *site) open(ctx context.Context) ([]incidents.Record, error) {
	return s.ofAlerts(ctx, url.Values{"open": {"true"}, "limit": {"200"}})
}

// since are the incidents that opened at from or later, whole, the oldest first.
func (s *site) since(ctx context.Context, from time.Time) ([]incidents.Record, error) {
	page, err := s.ofAlerts(ctx, url.Values{"limit": {"200"}})
	if err != nil {
		return nil, err
	}
	var out []incidents.Record
	for _, r := range slices.Backward(page) {
		if r.Opened.Before(from) {
			continue
		}
		var whole incidents.Record
		if _, err := s.api.get(ctx, "/v1/incidents/"+url.PathEscape(r.ID), nil, &whole); err != nil {
			return nil, err
		}
		out = append(out, whole)
	}
	return out, nil
}

// errNoTranscript reports a run that agent-runs does not have, or that did not end there.
var errNoTranscript = errors.New("there is no transcript")

// transcript reads a run where agent-runs keeps it (plugins/agent-runs, the schema agent_runs), since no
// route serves the steps of an investigation. It writes nothing.
func (s *site) transcript(ctx context.Context, id string) (rec *harnesses.Record, steps []*harnesses.Written, err error) {
	b, err := os.ReadFile(s.database)
	if err != nil {
		return nil, nil, err
	}
	err = patiently(ctx, func() (bool, error) {
		c, err := pgx.Connect(ctx, strings.TrimSpace(string(b)))
		if err != nil {
			return true, errors.New("the database of the site does not answer") // the error may hold its address
		}
		defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
		err = pgx.BeginTxFunc(ctx, c, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
			rec, steps, err = kept(ctx, tx, id)
			return err
		})
		return !errors.Is(err, errNoTranscript), err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("the run %s: %w", id, err)
	}
	return rec, steps, nil
}

func kept(ctx context.Context, tx pgx.Tx, id string) (*harnesses.Record, []*harnesses.Written, error) {
	rec, state, harness, version, first, result := &harnesses.Record{}, "", "", "", "", ""
	err := tx.QueryRow(ctx, "SELECT state, attempt, harness, harness_version, first_message, result, asked_at, started_at, closed_at FROM agent_runs.run WHERE tenant_id = $1 AND id = $2", tenant, id).
		Scan(&state, &rec.Attempt, &harness, &version, &first, &result, &rec.Asked, &rec.Started, &rec.Closed)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && state != "ended" {
		return nil, nil, errNoTranscript
	}
	if err != nil {
		return nil, nil, err
	}
	if err := errors.Join(json.Unmarshal([]byte(first), &rec.First), json.Unmarshal([]byte(result), &rec.Result)); err != nil {
		return nil, nil, err
	}
	rec.Result.Run, rec.Result.Harness, rec.Result.Version = id, harness, version
	rows, err := tx.Query(ctx, "SELECT seq, attempt, written_at, step FROM agent_runs.run_step WHERE tenant_id = $1 AND run_id = $2 ORDER BY seq", tenant, id)
	if err != nil {
		return nil, nil, err
	}
	steps, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*harnesses.Written, error) {
		w, step := &harnesses.Written{}, ""
		if err := r.Scan(&w.Seq, &w.Attempt, &w.At, &step); err != nil {
			return nil, err
		}
		return w, json.Unmarshal([]byte(step), &w.Step)
	})
	return rec, steps, err
}

// investigated is what the product made of an incident: its alerts, by the seconds after took, and the
// answer of its last investigation. Its harness is the one that ran, the zero value for none.
func (s *site) investigated(ctx context.Context, r incidents.Record, took time.Time) (eval.Investigated, eval.Harness, error) {
	var x eval.Record
	for _, a := range slices.Backward(r.Members) {
		x.Alerts = append(x.Alerts, eval.Alert{Rule: a.RuleID, After: a.Joined.Sub(took).Seconds()})
	}
	if len(r.Runs) > 0 && r.Runs[0].Over() {
		rec, steps, err := s.transcript(ctx, r.Runs[0].ID)
		if errors.Is(err, errNoTranscript) && r.Runs[0].State != incidents.RunComplete && r.Runs[0].State != incidents.RunIncomplete {
			x.Ended = string(r.Runs[0].State)              // it never came to a harness, and has no answer
			if r.Runs[0].State == incidents.RunCancelled { // the incident ended first, so none was due
				x.Ended = ""
			}
			return eval.Investigated{Alerts: x.Alerts, Ended: x.Ended}, eval.Harness{}, nil
		}
		if err != nil {
			return eval.Investigated{}, eval.Harness{}, err
		}
		about := r.Entities
		for _, a := range r.Members {
			about = append(about, a.Entities...)
		}
		if err := (collect.Run{Record: rec, Steps: steps, Tools: collect.Offered(), Harness: "aiops/" + rec.Result.Harness, Alerting: about}).Into(&x); err != nil {
			return eval.Investigated{}, eval.Harness{}, err
		}
	}
	switch {
	case len(r.Runs) > 0 && !r.Runs[0].Over():
		x.Ended = string(r.Runs[0].State)
	case len(r.Runs) == 0 && r.Policy == automatic && !r.State.Ended():
		x.Ended = "not-started"
	}
	return eval.Investigated{Alerts: x.Alerts, Answer: x.Answer, Transcript: x.Transcript, Usage: x.Usage, Ended: x.Ended}, x.Harness, nil
}

// listed are the kinds that tool-kubernetes-read reads (ADR-053 decision 12), but the events.
var listed = []string{"/api/v1/pods", "/api/v1/nodes", "/api/v1/namespaces", "/api/v1/services", "/api/v1/configmaps", "/api/v1/persistentvolumeclaims", "/api/v1/persistentvolumes",
	"/api/v1/resourcequotas", "/api/v1/limitranges", "/apis/discovery.k8s.io/v1/endpointslices", "/apis/storage.k8s.io/v1/storageclasses", "/apis/apps/v1/deployments", "/apis/apps/v1/replicasets",
	"/apis/apps/v1/statefulsets", "/apis/apps/v1/daemonsets", "/apis/batch/v1/jobs", "/apis/batch/v1/cronjobs", "/apis/autoscaling/v2/horizontalpodautoscalers", "/apis/policy/v1/poddisruptionbudgets",
	"/apis/networking.k8s.io/v1/ingresses", "/apis/networking.k8s.io/v1/networkpolicies"}

// data are the fields that a line has beside its text and its labels (host-logs), where a name may stand.
var data = []string{"unit", "identifier", "actor", "target"}

// look reads what the product could have read from from to to, by the routes and with the credentials of its
// read tools: every label, every line that m or one of the words matches, the events and the objects. It
// returns the signals that are there too.
func (s *site) look(ctx context.Context, from, to time.Time, m eval.Matcher, words ...string) (seen eval.Seen, signals []string, err error) {
	var text strings.Builder
	during := func(start, end string) url.Values { return url.Values{"start": {start}, "end": {end}} }
	stamp := func(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }
	seconds := func(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

	// The metrics have their labels alone, since a value is a number.
	at := s.metrics + "/api/v1/"
	names, err := s.labels(ctx, at, during(seconds(from), seconds(to)), &text)
	if err != nil {
		return seen, nil, fmt.Errorf("the labels of the metrics: %w", err)
	}
	if seen.Labels = text.String(); len(names) > 0 {
		signals = append(signals, string(tools.Metrics))
	}

	text.Reset()
	at = "/loki/api/v1/"
	if names, err = s.labels(ctx, at, during(stamp(from), stamp(to)), &text); err != nil {
		return seen, nil, fmt.Errorf("the labels of the logs: %w", err)
	}
	pattern := m.Pattern()
	for _, w := range words {
		pattern += "|" + w
	}
	var beside []string
	for _, field := range data {
		beside = append(beside, field+" =~ "+strconv.Quote("(?s).*(?:"+pattern+").*"))
	}
	for _, name := range names { // a query names a label, and each stream has one of them
		for _, f := range []string{" |~ " + strconv.Quote(pattern), " | " + strings.Join(beside, " or ")} {
			q := url.Values{"query": {"{" + name + `=~".+"}` + f}, "start": {stamp(from)}, "end": {stamp(to)}, "limit": {"1000"}}
			b, err := s.stores.get(ctx, at+"query_range", q, nil)
			if err != nil {
				return seen, nil, fmt.Errorf("the lines of the logs: %w", err)
			}
			if err := lines(b, &text); err != nil {
				return seen, nil, err
			}
		}
	}
	if seen.Logs = text.String(); len(names) > 0 {
		signals = append(signals, string(tools.Logs))
	}

	var traces struct{ Traces []json.RawMessage }
	if _, err := s.stores.get(ctx, "/api/search", url.Values{"start": {seconds(from)}, "end": {seconds(to)}, "limit": {"1"}}, &traces); err != nil {
		return seen, nil, fmt.Errorf("the traces: %w", err)
	}
	if len(traces.Traces) > 0 {
		signals = append(signals, string(tools.Traces))
	}
	if s.cluster == nil {
		return seen, signals, nil
	}
	seen.Cluster = true
	b, err := s.cluster.get(ctx, "/api/v1/events", nil, nil)
	if err != nil {
		return seen, nil, fmt.Errorf("the events: %w", err)
	}
	seen.Events = string(b)
	text.Reset()
	for _, path := range listed {
		if b, err = s.cluster.get(ctx, path, nil, nil); err != nil {
			return seen, nil, fmt.Errorf("the objects: %w", err)
		}
		text.Write(b)
	}
	seen.Objects = text.String()
	return seen, append(signals, string(tools.Platform)), nil
}

// labels writes the name and the values of each label into text, and returns the names.
func (s *site) labels(ctx context.Context, at string, during url.Values, text *strings.Builder) ([]string, error) {
	var names, values struct{ Data []string }
	if _, err := s.stores.get(ctx, at+"labels", during, &names); err != nil {
		return nil, err
	}
	for _, name := range names.Data {
		values.Data = nil
		if _, err := s.stores.get(ctx, at+"label/"+url.PathEscape(name)+"/values", during, &values); err != nil {
			return nil, err
		}
		fmt.Fprintf(text, "%s\n%s\n", name, strings.Join(values.Data, "\n"))
	}
	return names.Data, nil
}

// lines writes the labels and the lines of an answer into text.
func lines(b []byte, text *strings.Builder) error {
	var in struct {
		Data struct {
			Result []struct {
				Stream map[string]string
				Values [][]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return fmt.Errorf("the lines of the logs: %w", err)
	}
	for _, r := range in.Data.Result {
		for k, v := range r.Stream {
			fmt.Fprintf(text, "%s=%s\n", k, v)
		}
		for _, v := range r.Values {
			var line string
			if len(v) < 2 || json.Unmarshal(v[1], &line) != nil {
				return errors.New("the lines of the logs: an entry has no text")
			}
			text.WriteString(line + "\n")
		}
	}
	return nil
}
