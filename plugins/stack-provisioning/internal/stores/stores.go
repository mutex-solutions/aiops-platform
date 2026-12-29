// SPDX-License-Identifier: Apache-2.0

// Package stores is what stack-provisioning asks of the four stores of the stack, through the
// admin routes of the internal listener of the gateway (04-c3-agent-fleet-gateway.md section
// 4.1). The gateway writes the tenant of the token into the header that the stores read, so no
// call names a tenant itself.
package stores

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// The names of the external namespaces, one for each store: the tenant that it holds.
const (
	Logs     = "logs-store"
	Metrics  = "metrics-store"
	Profiles = "profiles-store"
	Traces   = "traces-store"
)

// Names returns the names of the stores, sorted.
func Names() []string { return []string{Logs, Metrics, Profiles, Traces} }

var (
	// ErrGateway is a failure of the gateway and of no store: it is away, it refuses the token,
	// or it has no such route.
	ErrGateway = errors.New("the gateway does not pass the call on")
	// ErrWaits is a store that was asked to delete and still holds something.
	ErrWaits = errors.New("the store has not deleted everything yet")
	// ErrNoCall is a store that has no call that deletes a tenant. What it holds leaves with its
	// retention, and nothing tells the platform when it has: an operator looks and records it.
	ErrNoCall = errors.New("the store has no call that deletes a tenant: once its retention has taken what it holds, remove the plugin and record the store with plugin purge --external-cleared")
)

const (
	maxAnswer = 4 << 20 // of an answer that is read
	quote     = 200     // bytes of an answer in an error

	overrides    = "/admin/traces/api/overrides"
	profiles     = "/admin/profiles/runtime_config"
	logsDelete   = "/admin/logs/loki/api/v1/delete"
	metricsAdmin = "/admin/metrics"
	deleted      = metricsAdmin + "/compactor/delete_tenant_status"

	// everyStream selects each stream of the logs store. The store gives one with no service name
	// the name unknown_service, unless its discover_service_name is an empty list, and refuses a
	// selector that a stream with no label fits.
	everyStream = `{service_name=~".+"}`
	epoch       = "1970-01-01T00:00:00Z"
)

// Admin calls the stores.
type Admin struct {
	client *http.Client
	base   string
}

// New returns an Admin over client on the internal listener at base, a URL with no slash at its
// end. It follows no redirect, which would carry the token to where no config points.
func New(client *http.Client, base string) Admin {
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return Admin{client, base}
}

// Certificate returns the one that the gateway shows on both of its listeners, which the client has checked. The
// route takes no token, and what it answers does not matter here.
func (a Admin) Certificate(ctx context.Context) (*x509.Certificate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/ready", nil)
	if err != nil {
		return nil, err
	}
	req.Close = true // a connection that stays has the certificate of its beginning
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGateway, err)
	}
	_ = resp.Body.Close()
	return resp.TLS.PeerCertificates[0], nil
}

// Probe returns nil when the store name answers the gateway.
func (a Admin) Probe(ctx context.Context, token, name string) error {
	var err error
	switch name {
	case Logs:
		_, _, err = a.call(ctx, token, http.MethodGet, logsDelete, "")
	case Metrics:
		_, _, err = a.call(ctx, token, http.MethodGet, deleted, "")
	// The one route of each of these answers 404 where the store has no overrides of its own, or
	// no file of them. The gateway answers a store that is away with 503.
	case Profiles:
		_, _, err = a.call(ctx, token, http.MethodGet, profiles, "", http.StatusNotFound)
	case Traces:
		_, _, err = a.call(ctx, token, http.MethodGet, overrides, "", http.StatusNotFound)
	default:
		err = fmt.Errorf("no store %q", name)
	}
	return err
}

// Purge has the store name delete what it holds of the tenant of token, and returns nil once it
// says that nothing is left. It can be repeated, which is how its end is found out
// (docs/research/gap-tenant-gateway-and-agent-enrolment.md section 5.3). before are the Deletions of
// the logs store that were there when the purge began: each reaches as far as the time it was asked
// for, so none of them says anything of what the tenant wrote since.
func (a Admin) Purge(ctx context.Context, token, name string, before []string) error {
	switch name {
	case Metrics:
		return a.purgeMetrics(ctx, token)
	case Logs:
		return a.purgeLogs(ctx, token, before)
	case Traces:
		if err := a.dropOverrides(ctx, token); err != nil {
			return err
		}
	}
	return ErrNoCall
}

// purgeMetrics drops the rules and the routing of the tenant and asks for the deletion of its
// blocks. Each answers 200 also where there was nothing.
func (a Admin) purgeMetrics(ctx context.Context, token string) error {
	if err := a.Unwatch(ctx, token); err != nil {
		return err
	}
	if _, _, err := a.call(ctx, token, http.MethodPost, metricsAdmin+"/compactor/delete_tenant", ""); err != nil {
		return err
	}
	body, _, err := a.call(ctx, token, http.MethodGet, deleted, "")
	if err != nil {
		return err
	}
	var status struct {
		Deleted bool `json:"blocks_deleted"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return fmt.Errorf("the status of the deletion: %w", err)
	}
	if !status.Deleted {
		return fmt.Errorf("%w: blocks are left", ErrWaits)
	}
	return nil
}

// Watch gives the tenant the rule group of the beat, in its namespace of the ruler, and the configuration
// of its alert router, each in place of the one before.
func (a Admin) Watch(ctx context.Context, token, namespace, rule, router string) error {
	if _, _, err := a.send(ctx, token, http.MethodPost, metricsAdmin+"/prometheus/config/v1/rules/"+namespace, "", rule); err != nil {
		return err
	}
	in, err := json.Marshal(map[string]string{"alertmanager_config": router}) // which is YAML too
	if err != nil {
		return err
	}
	_, _, err = a.send(ctx, token, http.MethodPost, metricsAdmin+"/api/v1/alerts", "", string(in))
	return err
}

// Unwatch takes both back. Each answers 200 also where there was nothing.
func (a Admin) Unwatch(ctx context.Context, token string) error {
	for _, path := range []string{"/ruler/delete_tenant_config", "/multitenant_alertmanager/delete_tenant_config"} {
		if _, _, err := a.call(ctx, token, http.MethodPost, metricsAdmin+path, ""); err != nil {
			return err
		}
	}
	return nil
}

// deletion is one that the logs store was asked for.
type deletion struct {
	ID     string `json:"request_id"`
	Query  string `json:"query"`
	Status string `json:"status"`
}

// deletions are those of every stream of the tenant.
func (a Admin) deletions(ctx context.Context, token string) ([]deletion, error) {
	body, _, err := a.call(ctx, token, http.MethodGet, logsDelete, "")
	if err != nil {
		return nil, err
	}
	var asked []deletion
	if err := json.Unmarshal(body, &asked); err != nil {
		return nil, fmt.Errorf("the deletions of the store: %w", err)
	}
	return slices.DeleteFunc(asked, func(d deletion) bool { return d.Query != everyStream }), nil
}

// Deletions returns the ids of the deletions of every stream that the logs store was asked for, of
// which one may have several entries.
func (a Admin) Deletions(ctx context.Context, token string) ([]string, error) {
	asked, err := a.deletions(ctx, token)
	ids := []string{}
	for _, d := range asked {
		ids = append(ids, d.ID)
	}
	return ids, err
}

// purgeLogs asks for the deletion of every stream, once beside those of before, and reads how far
// that is. The store waits a day by default before it begins.
func (a Admin) purgeLogs(ctx context.Context, token string, before []string) error {
	asked, err := a.deletions(ctx, token)
	if err != nil {
		return err
	}
	left, ours := 0, 0
	for _, d := range asked {
		if !slices.Contains(before, d.ID) {
			ours++
			if d.Status != "processed" {
				left++
			}
		}
	}
	switch {
	case ours == 0:
		q := url.Values{"query": {everyStream}, "start": {epoch}}
		if _, _, err := a.call(ctx, token, http.MethodPost, logsDelete+"?"+q.Encode(), ""); err != nil {
			return err
		}
		return fmt.Errorf("%w: it was asked now", ErrWaits)
	case left != 0:
		return fmt.Errorf("%w: %d of %d deletions are not processed", ErrWaits, left, ours)
	}
	return nil
}

// dropOverrides deletes the overrides that the tenant set itself, which the store keeps apart
// from its blocks. A store that has the feature switched off answers as for a tenant with none.
func (a Admin) dropOverrides(ctx context.Context, token string) error {
	_, version, err := a.call(ctx, token, http.MethodGet, overrides, "", http.StatusNotFound)
	if err != nil || version == "" {
		return err
	}
	_, _, err = a.call(ctx, token, http.MethodDelete, overrides, version, http.StatusNotFound)
	return err
}

// call makes one call and returns the answer with its version, which is "" for a status of also.
// An answer that is neither of 2xx nor of also is an error. match is the version that the call
// is for.
func (a Admin) call(ctx context.Context, token, method, path, match string, also ...int) (body []byte, version string, err error) {
	return a.send(ctx, token, method, path, match, "", also...)
}

// send is call with a body in YAML.
func (a Admin) send(ctx context.Context, token, method, path, match, in string, also ...int) (body []byte, version string, err error) {
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, strings.NewReader(in))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if match != "" {
		req.Header.Set("If-Match", match)
	}
	if in != "" {
		req.Header.Set("Content-Type", "application/yaml")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrGateway, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	what, _, _ := strings.Cut(path, "?")
	switch code := resp.StatusCode; {
	case err != nil:
		return nil, "", fmt.Errorf("%s %s: %w", method, what, err)
	case slices.Contains(also, code):
		return body, "", nil
	case code/100 == 2:
		return body, resp.Header.Get("Etag"), nil
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusNotFound:
		err = ErrGateway
	default:
		err = errors.New("the store does not do what it is asked")
	}
	return nil, "", fmt.Errorf("%w: %s %s is %s: %.*q", err, method, what, resp.Status, quote, body)
}
