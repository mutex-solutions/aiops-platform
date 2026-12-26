// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// api is the path of the annotations.
const (
	api = "/api/annotations"
	// most is how many bytes of tags, as JSON, the server takes with its own configuration (tags_length).
	most = 500
)

// errRefused is the answer of the server to an annotation that it never takes.
var errRefused = errors.New("annotator: the dashboard server refuses the annotation as it is")

// fits returns the tags that the server takes, the first ones, and those that are over.
func fits(tags []string) (in, over []string) {
	for i := range tags {
		if b, _ := json.Marshal(tags[:i+1]); len(b) > most {
			return tags[:i], tags[i:]
		}
	}
	return tags, nil
}

func base(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func roots(cfg *Config) (*x509.CertPool, error) {
	if cfg.CA == "" {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !strings.HasPrefix(cfg.URL, "https:") || !pool.AppendCertsFromPEM([]byte(cfg.CA)) {
		return nil, errors.New("ca must be PEM certificates, for an https url")
	}
	return pool, nil
}

// wire is an annotation as the server takes it. It belongs to no dashboard and no panel, so every
// dashboard of the organisation that asks for its tags shows it.
type wire struct {
	Time    int64    `json:"time"` // in milliseconds
	TimeEnd int64    `json:"timeEnd"`
	Tags    []string `json:"tags"`
	Text    string   `json:"text"`
}

// write scrubs a and shows it in the caller's turn. The key is a tag, and an annotation that has it
// is written again.
//
// ponytail: one write at a time in a process, of all tenants, and two processes that write one key at the same moment for the first time leave two annotations.
// The queue runs the job of an event in one process alone, and a site has one worker before S4b; a lease of
// limiter for the key joins with the second.
func (r *row) write(ctx context.Context, a annotations.Annotation) (ref string, err error) {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return "", tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := a.Check(); err != nil {
		return "", err
	}
	// The server reads a tag a:b as the value b of the key a, and by a alone finds no annotation that has it beside
	// another tag of that key, as change and change:<id>. So the key of the annotation is a tag of a name of its own,
	// with no second colon, by which the server finds nothing.
	key := annotations.KeyTagPrefix + a.Key
	tags := append([]string{annotations.PlatformTag, key}, a.AllTags()...)
	leaves := []*string{&a.Text}
	for i := 2; i < len(tags); i++ { // the first two are ours
		leaves = append(leaves, &tags[i])
	}
	if err := pii.ScrubAll(ctx, r.pii, leaves...); err != nil {
		return "", fmt.Errorf("annotator: nothing leaves without the scrub: %w", err)
	}
	tags, over := fits(tags)
	if len(over) > 0 {
		a.Text = shorter(a.Text+"\nOn these too: "+strings.Join(over, ", "), annotations.MaxText)
	}
	token, err := r.secrets.Get(ctx, r.cfg.Auth.Secret)
	if errors.Is(err, secrets.ErrNotFound) {
		return "", annotations.ErrNowhere
	}
	if err != nil {
		return "", err
	}

	// The text is shown as HTML.
	text := html.EscapeString(a.Text)
	if a.Link != "" {
		text += "\n<a href=\"" + html.EscapeString(a.Link) + "\">" + html.EscapeString(a.Key) + "</a>"
	}
	w := wire{a.At.UnixMilli(), a.At.UnixMilli(), tags, text}
	if !a.Until.IsZero() {
		w.TimeEnd = a.Until.UnixMilli()
	}
	var had []struct {
		ID   int64    `json:"id"`
		Tags []string `json:"tags"`
	}
	if err := r.call(ctx, string(token), http.MethodGet, "?"+url.Values{"type": {"annotation"}, "limit": {"10"}, "tags": {annotations.PlatformTag, key}}.Encode(), nil, &had); err != nil {
		return "", err
	}
	for _, x := range had {
		if slices.Contains(x.Tags, key) {
			return fmt.Sprint(x.ID), r.call(ctx, string(token), http.MethodPut, "/"+fmt.Sprint(x.ID), w, nil)
		}
	}
	var made struct {
		ID int64 `json:"id"`
	}
	if err := r.call(ctx, string(token), http.MethodPost, "", w, &made); err != nil {
		return "", err
	}
	return fmt.Sprint(made.ID), nil
}

// call is one call of the API. No error holds the credential or the text of an annotation, so none
// repeats what the server wrote.
func (r *row) call(ctx context.Context, token, method, path string, body, answer any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(r.cfg.URL, "/")+api+path, bytes.NewReader(b))
	if err != nil {
		return errors.New("annotator: the url of the dashboard server is not valid")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Content-Type", "application/json")
	res, err := r.http.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err // the URL is known, and holds the tags
		}
		return fmt.Errorf("annotator: the dashboard server cannot be reached: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	switch {
	case err != nil:
		return fmt.Errorf("annotator: the answer of the dashboard server does not read: %w", err)
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return fmt.Errorf("annotator: the dashboard server refuses the token of the secret %s for a %s of an annotation (%d)", r.cfg.Auth.Secret, method, res.StatusCode)
	case res.StatusCode == http.StatusBadRequest:
		return fmt.Errorf("%w (400 to a %s)", errRefused, method)
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("annotator: the dashboard server answers %d to a %s of an annotation", res.StatusCode, method)
	case answer != nil && json.Unmarshal(b, answer) != nil:
		return errors.New("annotator: the answer of the dashboard server is not of its annotation API")
	}
	return nil
}
