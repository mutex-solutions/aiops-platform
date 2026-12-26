// SPDX-License-Identifier: Apache-2.0

// Package push takes what a scanner found in a cluster to the ingest route of a tenant (ADR-018
// decisions 1 to 5): push.go holds the command, cluster.go the listing of the reports, scan.go the
// file of a scan, payload.go what one payload holds and send.go how it gets there.
package push

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

// TokenVariable holds the signal-ingest token where no file is named. It is in no flag, since the
// arguments of a process are for every user of the host to read.
const TokenVariable = "AIOPS_INGEST_TOKEN"

// Spec is the command findings push.
func Spec() commands.Spec {
	text := func(name, value, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Usage: usage}
	}
	required := func(f commands.Flag) commands.Flag { f.Required = true; return f }
	return commands.Spec{Path: []string{"findings", "push"}, Summary: "Send what a policy or posture scanner found in a cluster to the ingest route of the tenant.",
		Flags: []commands.Flag{
			required(text("url", "<url>", "the ingest route of the tenant for findings, such as https://aiops.example.com/v1/ingest/pillar-compliance:signal-ingest-policyreport")),
			required(text("cluster", "<name>", "the name of the cluster, the same at each push")),
			required(text("scanner", "<name>", "the scanner whose results are sent: the control catalogue knows kyverno and kubescape")),
			required(text("format", "<format>", "wgpolicy or openreports for the reports in this cluster, or kubescape for the file of a scan")),
			text("file", "<file>", "the scan, from kubescape scan --format json; - is stdin"),
			text("token-file", "<file>", "the signal-ingest token (default: "+TokenVariable+")"),
			{Name: "timeout", Kind: commands.String, Value: "<duration>", Default: "9m", Usage: "how long the push may take, with the time that it waits while the site is busy"},
		}}
}

// Job is where the command runs.
type Job struct {
	Dialer          dialer.Dialer
	APIURL, Account string // of the cluster that the job is in
	CAFile          string // the authorities of the site, "" for those of the system
	TokenFile       string // of the token that no flag and no variable gives
}

const oneCall = 60 * time.Second

// Run is the command. It sends each scope, and then the index with the names of them all. What does
// not get there, or not whole, is said on stderr and ends the job as failed, and the rest is sent all
// the same.
func (j Job) Run(ctx context.Context, inv commands.Invocation) error {
	s, format, within, err := j.begin(inv)
	if err != nil {
		return err
	}
	defer s.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	began := time.Now().UTC()
	run := &run{to: s, format: payload{Schema: "findings/1", Cluster: inv.Value("cluster"), Scanner: inv.Value("scanner"), Format: format}, err: inv.Err, index: []string{}, whole: true}
	if format == "kubescape" {
		in, done, err := open(inv)
		if err != nil {
			return err
		}
		scan, err := readScan(in, began)
		if err := errors.Join(err, done()); err != nil {
			return err
		}
		run.left, run.index, run.whole, began = scan.left, append(run.index, scan.index...), scan.whole, scan.at
		if len(scan.gaps) > 0 {
			run.say("the scan did not look at everything, so it closes nothing by absence there: %s", strings.Join(scan.gaps[:min(len(scan.gaps), 20)], "; "))
		}
		for _, l := range scan.scopes {
			if err := run.scope(ctx, l); err != nil {
				return err
			}
		}
	} else if err := j.reports(ctx, run, format); err != nil {
		return err
	}
	return run.end(ctx, inv.Out, began)
}

// reports lists the reports of the cluster, a namespace at a time, so that a large cluster needs the
// memory of its largest namespace.
func (j Job) reports(ctx context.Context, run *run, format string) error {
	client, err := trusting(j.Dialer, filepath.Join(j.Account, "ca.crt"))
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	c := cluster{client, strings.TrimSuffix(j.APIURL, "/"), j.Account}
	names, err := c.scopes(ctx)
	if err != nil {
		return err
	}
	group, namespaced, cluster, _ := kinds(format)
	for _, name := range append([]string{clusterScope}, names...) {
		path := "/apis/" + group + "/" + cluster
		if name != clusterScope {
			path = "/apis/" + group + "/namespaces/" + url.PathEscape(name) + "/" + namespaced
		}
		at := time.Now().UTC()
		items, whole, err := c.list(ctx, path)
		var a answered
		switch {
		case err == nil:
		case name == clusterScope && errors.As(err, &a) && a.code == http.StatusNotFound:
			return fmt.Errorf("the cluster has no reports of %s: is the scanner there, and does it write the format %s: %w", group, format, err)
		case errors.As(err, &a) && a.code == http.StatusForbidden:
			return err
		default:
			run.fail("the listing of %s: %v", name, err)
			if run.whole = false; len(items) == 0 {
				continue
			}
		}
		l, before := listing{scope: name, at: at, whole: whole}, run.left.errors
		for _, i := range items {
			i, err := tidy(i, run.format.Scanner, &run.left)
			if err != nil {
				run.fail("a report of %s does not read: %v", name, err)
				l.whole = false
			} else if i != nil {
				l.items = append(l.items, i)
			}
		}
		if n := run.left.errors - before; n > 0 {
			run.say("%d results of %s are errors of the scanner, so the scope closes nothing by absence", n, name)
			l.whole = false
		}
		if err := run.scope(ctx, l); err != nil {
			return err
		}
	}
	return nil
}

func (j Job) begin(inv commands.Invocation) (s *sender, format string, within time.Duration, err error) {
	usage := func(format string, a ...any) (*sender, string, time.Duration, error) {
		return nil, "", 0, fmt.Errorf("%w: "+format, append([]any{commands.ErrUsage}, a...)...)
	}
	to, err := Address(inv.Value("url"))
	if err != nil {
		return usage("--url: %v", err)
	}
	if within, err = time.ParseDuration(inv.Value("timeout")); err != nil || within <= 0 {
		return usage("--timeout %q is no duration, such as 9m", inv.Value("timeout"))
	}
	format, file := inv.Value("format"), inv.Value("file")
	_, _, _, listed := kinds(format)
	switch {
	case inv.Value("cluster") == "" || inv.Value("scanner") == "":
		return usage("--cluster and --scanner name the cluster and the scanner")
	case !listed && format != "kubescape":
		return usage("--format %q is none of wgpolicy, openreports and kubescape", format)
	case listed && file != "":
		return usage("--file is for the format kubescape: the reports of %s are read from the cluster", format)
	case !listed && file == "":
		return usage("the format kubescape needs --file, the scan")
	}
	token, set := inv.Env(TokenVariable)
	name := inv.Value("token-file")
	if name == "" && !set {
		name = j.TokenFile
	}
	if name != "" {
		b, err := os.ReadFile(at(inv, name))
		if err != nil {
			return nil, "", 0, fmt.Errorf("the signal-ingest token: %w", err)
		}
		token = string(b)
	}
	if token = strings.TrimSpace(token); token == "" {
		return nil, "", 0, fmt.Errorf("no signal-ingest token: name its file with --token-file, or set %s; aiopsctl ingest-token create makes one", TokenVariable)
	}
	if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, "", 0, errors.New("the signal-ingest token is no token: it holds a space or a character that is not ASCII")
	}
	client, err := trusting(j.Dialer, j.CAFile)
	if err != nil {
		return nil, "", 0, err
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // it could take the token elsewhere
	return &sender{client, to, token}, format, within, nil
}

// Address reads the ingest route. The token goes over TLS, or stays on this host.
func Address(text string) (*url.URL, error) {
	u, err := url.Parse(text)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, errors.New("it is no address of an ingest route")
	case u.Scheme == "https":
		return u, nil
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback()) {
		return u, nil
	}
	return nil, errors.New("it is not https, and the token would go over the network in clear")
}

func at(inv commands.Invocation, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(inv.Dir, name)
}

// open returns the file of the scan, or stdin for "-".
func open(inv commands.Invocation) (io.Reader, func() error, error) {
	name := inv.Value("file")
	if name == "-" {
		return inv.In, func() error { return nil }, nil
	}
	f, err := os.Open(at(inv, name))
	if err != nil {
		return nil, nil, err
	}
	return f, f.Close, nil
}

// trusting returns a client that takes the authorities of the file ca, or those of the system.
func trusting(d dialer.Dialer, ca string) (*http.Client, error) {
	c := dialer.Client(d, oneCall)
	if ca == "" {
		return c, nil
	}
	b, err := os.ReadFile(ca)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("%s holds no certificate in PEM", ca)
	}
	dialer.Trust(c, roots)
	return c, nil
}

// run is one push.
type run struct {
	to     *sender
	format payload // what every payload of the push has
	err    io.Writer
	left   left
	index  []string // the scopes that were sent
	whole  bool     // the site took each scope, and the index names all that there are
	failed int
}

func (r *run) say(format string, a ...any) { fmt.Fprintf(r.err, "findings push: "+format+"\n", a...) }

func (r *run) fail(format string, a ...any) { r.failed++; r.say(format, a...) }

// scope sends one scope. It returns an error only where no other scope could get there either.
func (r *run) scope(ctx context.Context, l listing) error {
	list, cut, lost := split(r.format, l)
	if cut {
		r.fail("%s holds more of one kind than a payload takes: it is sent in pieces, which close nothing by absence", l.scope)
	}
	if lost > 0 {
		r.fail("%d results of %s are larger than a payload and are left out", lost, l.scope)
	}
	named := ""
	for _, p := range list {
		if p.Scope != named { // the pieces of a scope have one name
			named, r.index = p.Scope, append(r.index, p.Scope)
		}
		if err := r.to.send(ctx, p); err != nil {
			r.whole = false
			if fatal := new(refusal); errors.As(err, fatal) && fatal.all || errors.Is(err, errOver) || ctx.Err() != nil {
				return fmt.Errorf("the push ends at %s, and what follows is not sent: %w", p.Scope, err)
			}
			r.fail("%s does not arrive: %v", p.Scope, err)
		}
	}
	return nil
}

// end sends the index and says what came of the push.
func (r *run) end(ctx context.Context, out io.Writer, began time.Time) error {
	if r.left.others > 0 {
		r.say("%d results are of another scanner than %s and are left out", r.left.others, r.format.Scanner)
	}
	if r.left.nameless > 0 {
		r.say("%d results are on no resource and are left out", r.left.nameless)
	}
	p := r.format
	p.Scope, p.Complete, p.TakenAt = signals.IndexScope, r.whole, began
	for _, name := range r.index {
		p.Items = append(p.Items, raw(name))
	}
	if n := size(p, p.Items); n > signals.MaxBody {
		return fmt.Errorf("the index of %d scopes has %d bytes, and a payload at most %d: findings of a scope that is gone stay open", len(r.index), n, signals.MaxBody)
	}
	if p.Items == nil {
		p.Items = []json.RawMessage{}
	}
	if err := r.to.send(ctx, p); err != nil {
		return fmt.Errorf("the index does not arrive: %w", err)
	}
	if r.failed > 0 {
		return fmt.Errorf("%d parts of the push failed, as said above", r.failed)
	}
	_, err := fmt.Fprintf(out, "%s: %d scopes of %s are sent, and the index is %s\n", p.Cluster, len(r.index), p.Scanner, cmp.Or(map[bool]string{true: "complete"}[p.Complete], "not complete"))
	return err
}
