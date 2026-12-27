// SPDX-License-Identifier: Apache-2.0

// Package enrol gives a cluster its client, and keeps it in a Secret (ADR-005 decision 3; ADR-001
// decisions 3 and 5). The gateway is asked at POST /v1/enrol and POST /oauth2/token, as by the
// installer of a host. No secret is in an argument, in a log line or in an error.
package enrol

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// Spec is the command agent cluster enrol.
func Spec() commands.Spec {
	text := func(name, value, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Usage: usage}
	}
	with := func(f commands.Flag, standard string) commands.Flag { f.Default = standard; return f }
	required := func(f commands.Flag) commands.Flag { f.Required = true; return f }
	return commands.Spec{Path: []string{"agent", "cluster", "enrol"}, Summary: "Enrol the cluster that this runs in, or keep or rotate the client that it has.",
		Flags: []commands.Flag{
			required(text("edge-url", "<url>", "where agents reach the gateway, an https address")),
			required(text("cluster", "<name>", "the name of the cluster, which is the label cluster of what it sends")),
			with(text("pods", "<n>", "how many collector pods the cluster runs"), "1"),
			text("token-file", "<file>", "the bootstrap token, read when the cluster has no client"),
			text("rotation", "<text>", "a value that differs from the last one asks for a new secret of the same client"),
			{Name: "replace", Kind: commands.Bool, Usage: "enrol again with the bootstrap token when the client of the cluster is refused"},
			with(text("secret", "<name>", "the Secret that holds the client"), "aiops-agent-client"),
		}}
}

// Job is where the command runs.
type Job struct {
	Dialer          dialer.Dialer
	APIURL, Account string // of the cluster that the job is in
	CAFile          string // the authorities of the gateway, "" for those of the system
}

// The keys of the Secret, each a file in the pods of the collectors or a variable of theirs.
const (
	clientID     = "client_id"
	clientSecret = "client_secret"
	edgeAddress  = "edge_url"
	rotation     = "rotation" // the value of the last rotation
)

const (
	oneCall = 60 * time.Second // the bound of the installer
	largest = 1 << 20          // of an answer, as of what the API server keeps of a Secret
)

var errRefused = errors.New("the client is refused")

//kernelcheck:allow-var a compiled pattern, which nothing writes
var object = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type run struct {
	inv           commands.Invocation
	edge, cluster string
	pods          int
	gateway       *http.Client
	secrets       secrets
}

// Run is the command. What it does with the client that it finds is the table of ADR-005 decision 3.
func (j Job) Run(ctx context.Context, inv commands.Invocation) error {
	x, err := j.begin(inv)
	if err != nil {
		return err
	}
	defer x.gateway.CloseIdleConnections()
	defer x.secrets.client.CloseIdleConnections()
	have, version, err := x.secrets.read(ctx)
	if err != nil {
		return err
	}
	id, asked := have[clientID], inv.Value("rotation")
	if version == "" {
		return x.enrol(ctx, "", asked)
	}
	if id == "" || have[clientSecret] == "" {
		err = fmt.Errorf("%w: the Secret %s holds no client", errRefused, x.secrets.name)
	} else if asked != "" && asked != have[rotation] {
		var made enrolment
		if made, err = x.ask(ctx, id, have[clientSecret], ""); err == nil {
			if err := x.keep(ctx, version, made, asked); err != nil {
				return err
			}
			return x.say("the client %s of the cluster %s has a new secret, and the one before retires when nothing uses it", id, x.cluster)
		}
	} else if err = x.token(ctx, id, have[clientSecret]); err == nil {
		return x.say("the cluster %s is enrolled as %s, and its client gets a token", x.cluster, id)
	}
	switch {
	case !errors.Is(err, errRefused):
		return err
	case !inv.Bool("replace"):
		return fmt.Errorf("the client %s of the cluster %s is revoked, or was removed: nothing is changed; to enrol the cluster anew give a bootstrap token and enrol.replace: true: %w", id, x.cluster, err)
	}
	return x.enrol(ctx, version, asked)
}

func (j Job) begin(inv commands.Invocation) (x *run, err error) {
	usage := func(format string, a ...any) (*run, error) {
		return nil, fmt.Errorf("%w: "+format, append([]any{commands.ErrUsage}, a...)...)
	}
	x = &run{inv: inv, edge: strings.TrimSuffix(inv.Value("edge-url"), "/"), cluster: inv.Value("cluster"), secrets: secrets{name: inv.Value("secret"), account: j.Account}}
	if u, err := url.Parse(x.edge); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return usage("--edge-url %q is no https address", x.edge)
	}
	if x.pods, err = strconv.Atoi(inv.Value("pods")); err != nil || x.pods < 1 {
		return usage("--pods %q is no number from 1", inv.Value("pods"))
	}
	if !object.MatchString(x.secrets.name) {
		return usage("--secret %q is no name of a Secret", x.secrets.name)
	}
	namespace, err := os.ReadFile(filepath.Join(j.Account, "namespace"))
	if err != nil {
		return nil, fmt.Errorf("the job runs in no pod with a service account: %w", err)
	}
	x.secrets.namespace, x.secrets.server = strings.TrimSpace(string(namespace)), strings.TrimSuffix(j.APIURL, "/")
	if x.secrets.client, err = j.trusting(filepath.Join(j.Account, "ca.crt")); err != nil {
		return nil, err
	}
	x.gateway, err = j.trusting(j.CAFile)
	return x, err
}

// trusting returns a client that takes the authorities of the file ca, or those of the system.
func (j Job) trusting(ca string) (*http.Client, error) {
	c := dialer.Client(j.Dialer, oneCall)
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

func (x *run) say(format string, a ...any) error {
	_, err := fmt.Fprintf(x.inv.Out, format+"\n", a...)
	return err
}

// enrol makes the client of a cluster that has none, or that is to have another one, with the
// bootstrap token.
func (x *run) enrol(ctx context.Context, version, asked string) error {
	file := x.inv.Value("token-file")
	if file == "" {
		return errors.New("the cluster has no client and the job no bootstrap token: name the Secret that holds one in enrol.tokenSecret")
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(x.inv.Dir, file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("the bootstrap token: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" || strings.ContainsAny(token, " \r\n\t") {
		return errors.New("the bootstrap token is empty or malformed")
	}
	made, err := x.ask(ctx, "", "", token)
	if errors.Is(err, errRefused) {
		return errors.New("the gateway refuses the bootstrap token: it was revoked, or its time is over")
	}
	if err != nil {
		return err
	}
	if err := x.keep(ctx, version, made, asked); err != nil {
		return fmt.Errorf("the cluster was enrolled as %s and its client is lost, so revoke that agent: %w", made.AgentID, err)
	}
	return x.say("the cluster %s is enrolled as %s", x.cluster, made.AgentID)
}

// enrolment is the answer of the gateway.
type enrolment struct {
	AgentID      string `json:"agentId"`
	ClientSecret string `json:"clientSecret"`
	EdgeURL      string `json:"edgeUrl"`
}

// ask enrols with the bootstrap token, or for the next secret of the client id.
func (x *run) ask(ctx context.Context, id, secret, token string) (made enrolment, err error) {
	facts, err := json.Marshal(map[string]any{"kind": "cluster", "clusterName": x.cluster, "podCount": x.pods})
	if err != nil {
		return made, err
	}
	b, status, err := x.post(ctx, "/v1/enrol", "application/json", string(facts), func(r *http.Request) {
		if id != "" {
			r.SetBasicAuth(id, secret)
		} else {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	})
	switch {
	case err != nil:
		return made, err
	case status == http.StatusConflict && id != "":
		return made, errors.New("a rotation of this cluster is under way: both of its secrets are in use, so nothing is changed; try again when the older one is not")
	case status == http.StatusConflict:
		return made, errors.New("the bootstrap token has no use left")
	case status == http.StatusForbidden:
		return made, errors.New("the bootstrap token may not be used from this address")
	case status != http.StatusOK:
		return made, fmt.Errorf("the gateway answers %d to the enrolment: %.200q", status, b)
	}
	if err := json.Unmarshal(b, &made); err != nil || made.AgentID == "" || made.ClientSecret == "" || made.EdgeURL == "" || id != "" && made.AgentID != id {
		return made, errors.New("the gateway answers no enrolment that this command reads")
	}
	return made, nil
}

// token asks whether the client gets a token. The gateway gives none that is for nothing, so it is one of the
// writes that the collectors ask for.
func (x *run) token(ctx context.Context, id, secret string) error {
	_, status, err := x.post(ctx, "/oauth2/token", "application/x-www-form-urlencoded", "grant_type=client_credentials&scope=metrics:write", func(r *http.Request) { r.SetBasicAuth(id, secret) })
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("the gateway answers %d to the client", status)
	}
	return err
}

// post makes one call of the gateway. A 401 is errRefused.
func (x *run) post(ctx context.Context, path, kind, body string, as func(*http.Request)) ([]byte, int, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, x.edge+path, strings.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	r.Header.Set("Content-Type", kind)
	as(r)
	b, status, err := call(x.gateway, r)
	if err == nil && status == http.StatusUnauthorized {
		err = errRefused
	}
	return b, status, err
}

// keep writes the client into the Secret of the version, "" for one that is not there.
func (x *run) keep(ctx context.Context, version string, made enrolment, asked string) error {
	if made.EdgeURL != x.edge {
		fmt.Fprintf(x.inv.Err, "the gateway says that agents reach it at %s, which the collectors use from now on; the token address of the values has to be there too\n", made.EdgeURL)
	}
	return x.secrets.write(ctx, version, map[string]string{clientID: made.AgentID, clientSecret: made.ClientSecret, edgeAddress: cmp.Or(made.EdgeURL, x.edge), rotation: asked})
}

func call(c *http.Client, r *http.Request) ([]byte, int, error) {
	resp, err := c.Do(r)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, largest))
	return b, resp.StatusCode, err
}
