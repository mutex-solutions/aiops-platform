// SPDX-License-Identifier: Apache-2.0

// Package check asks once a day which version of aiops-platform is the newest
// (docs/update-check.md; ADR-069). The request carries a random id of the installation, so that
// the project can count sites, and nothing about the site.
package check

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

const (
	// endpoint is in every server. The check of a release searches the binary for it.
	endpoint   = "https://updates.mutex.solutions/v1/aiops-platform/check"
	releaseURL = "https://github.com/mutex-solutions/aiops-platform/releases/tag/v"
	maxAnswer  = 4096
	timeout    = 10 * time.Second // of the whole call

	// exampleID is that of a request which is shown and not sent. The service refuses it.
	exampleID = "00000000-0000-0000-0000-000000000000"

	resultOK    = "ok"
	unreachable = "unreachable"
)

//kernelcheck:allow-var a compiled pattern, which nothing writes
var stable = regexp.MustCompile(`^(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$`)

// Build is what a request says of the server, and what signs it. Key is called for each signature,
// so the key is not kept. With none this build never asks.
type Build struct {
	Version, Method string
	Key             func() []byte
}

// Method is how the site was installed. No other word of a site is ever sent.
func Method(said string) string {
	if said == "compose" || said == "helm" {
		return said
	}
	return "unknown"
}

func (b Build) url() string { return endpoint + "?method=" + b.Method }

// headers is every header of the request; HTTP adds Host and, on HTTP/1.1, Connection: close. What is
// sent and what is shown both come from here.
func (b Build) headers(id string, now time.Time, nonce string) map[string]string {
	at := strconv.FormatInt(now.Unix(), 10)
	token := "none: this build has no signing key and never sends the request"
	if b.Key != nil {
		m := hmac.New(sha256.New, b.Key())
		m.Write([]byte(id + ":" + at + ":" + nonce))
		token = hex.EncodeToString(m.Sum(nil))
	}
	return map[string]string{
		"X-Client-Session": id,
		"X-Client-Version": b.Version,
		"X-Request-Time":   at,
		"X-Request-Id":     nonce,
		"X-Request-Token":  token,
		"User-Agent":       "aiops-platform",
		"Accept":           "application/json",
		// Without this one net/http adds gzip.
		"Accept-Encoding": "identity",
	}
}

// Request is the request that the site with the id would send now, a line for each part. With no id it
// is an example.
func (b Build) Request(id string, now time.Time) []string {
	h := b.headers(cmp.Or(id, exampleID), now, nonce())
	lines := []string{"request: GET " + b.url()}
	for _, k := range slices.Sorted(maps.Keys(h)) {
		lines = append(lines, k+": "+h[k])
	}
	return lines
}

// ask sends one request. The result is ok, unreachable, http_<status> or bad_answer, and latest is ""
// where no version is known.
func (b Build) ask(ctx context.Context, d dialer.Dialer, id string, now time.Time) (result, latest string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.url(), nil)
	if err != nil {
		return unreachable, ""
	}
	for k, v := range b.headers(id, now, nonce()) {
		req.Header.Set(k, v)
	}
	req.Close = true // the next one is a day away
	client := dialer.Client(d, timeout)
	defer client.CloseIdleConnections()
	// A redirect would take the id to another address.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return unreachable, ""
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent: // counted, and nothing is published
		return resultOK, ""
	case http.StatusOK:
	default:
		return "http_" + strconv.Itoa(res.StatusCode), ""
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return unreachable, ""
	}
	if latest = parse(body); latest == "" {
		return "bad_answer", ""
	}
	return resultOK, latest
}

// parse returns the version of an answer, "" for all that is no stable release of this project: the
// answer is text from a stranger.
func parse(body []byte) string {
	var a struct{ Version, URL string }
	if len(body) > maxAnswer || json.Unmarshal(body, &a) != nil || !stable.MatchString(a.Version) || a.URL != releaseURL+a.Version {
		return ""
	}
	return a.Version
}

// newer reports whether latest, a plain X.Y.Z, is above current. A candidate is below its version, and
// what is no version is below nothing.
func newer(latest, current string) bool {
	current, _, _ = strings.Cut(current, "+")
	current, _, candidate := strings.Cut(current, "-")
	if !stable.MatchString(latest) || !stable.MatchString(current) {
		return false
	}
	l, c := strings.Split(latest, "."), strings.Split(current, ".")
	for i := range l { // no number has a leading zero, so the longer one is the larger
		if d := cmp.Or(cmp.Compare(len(l[i]), len(c[i])), cmp.Compare(l[i], c[i])); d != 0 {
			return d > 0
		}
	}
	return candidate
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return b
}

func nonce() string { return hex.EncodeToString(random(32)) }

// newID is a random UUID, version 4.
func newID() string {
	b := random(16)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
