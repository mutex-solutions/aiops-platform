// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
)

// ManagerRows are the lines of a bundle by which aiopsctl on the host reaches a process, in the roles
// of a list of YAML, beside the database, audit, secrets, limiter, tenants, identity and http-server
// (ADR-067 decisions 1, 9 and 10).
func ManagerRows(roles string) string {
	out := ""
	for _, id := range []string{"identity-site-operator", "admin-api", "plugin-inventory", "operations", "plugin-index", "plugin-manager"} {
		out += "    - {id: " + id + ", plugin: aiops/" + id + ", roles: " + roles + "}\n"
	}
	return out
}

// Internal is the address of the internal listener of the process on home, as run/admin.json has it,
// with a client that takes its certificate and no other, and the audience of a token for it. It
// waits for a listener that restarts.
func Internal(tb testing.TB, home string) (base string, client *http.Client, audience string) {
	tb.Helper()
	var at httpdef.Admin
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(home, "run", httpdef.AdminFile))
		if err == nil {
			err = json.Unmarshal(b, &at)
		}
		if err == nil {
			break
		}
		if time.Now().After(end) {
			tb.Fatal(err)
		}
	}
	block, _ := pem.Decode([]byte(at.Certificate))
	if block == nil {
		tb.Fatalf("run/%s has no certificate", httpdef.AdminFile)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(at.Certificate))
	return "https://127.0.0.1:" + strconv.Itoa(at.Port), &http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}}},
		wire.SiteAudience(block.Bytes)
}

// SiteKey returns the private key of the site operator of home, and makes the pair where aiopsctl has
// not.
func SiteKey(tb testing.TB, home string) []byte {
	tb.Helper()
	dir := filepath.Join(home, wire.OperatorDir)
	if key, err := os.ReadFile(filepath.Join(dir, wire.SiteKeyFile)); err == nil {
		return key
	}
	key, pub, err := wire.NewSiteKey()
	if err := errors.Join(err, os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, wire.SiteKeyFile), key, 0o600), os.WriteFile(filepath.Join(dir, wire.SitePubFile), pub, 0o600)); err != nil {
		tb.Fatal(err)
	}
	return key
}

// AskAsSite makes the request "METHOD /path" to the internal listener of the process on home with a
// token of its site operator, and returns the status and the body.
func AskAsSite(tb testing.TB, home, route, body string) (int, string) {
	tb.Helper()
	base, client, audience := Internal(tb, home)
	token, err := wire.SiteToken(SiteKey(tb, home), audience, time.Now())
	if err != nil {
		tb.Fatal(err)
	}
	return ask(tb, client, base, route, token, body)
}

func ask(tb testing.TB, client *http.Client, base, route, token, body string) (int, string) {
	tb.Helper()
	method, path, _ := strings.Cut(route, " ")
	r, err := http.NewRequestWithContext(tb.Context(), method, base+path, strings.NewReader(body))
	if err != nil {
		tb.Fatal(err)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(r)
	if err != nil {
		tb.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		tb.Fatal(err)
	}
	return resp.StatusCode, string(b)
}
