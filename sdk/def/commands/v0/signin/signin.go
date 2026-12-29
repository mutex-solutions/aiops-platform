// SPDX-License-Identifier: Apache-2.0

// Package signin is which site a command of aiopsctl calls and as whom (ADR-071 decisions 13 to 20): the address
// and the token in their order, the sign-in that aiopsctl login keeps for each site, with its renewal, and the calls
// to an issuer. It is beside the definition since several commands have it, and no plugin imports another one.
package signin

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// The environment of a call. The token is in no flag, since the arguments of a process are for every
// user of the host to read.
const (
	URLVariable   = "AIOPS_API_URL"
	TokenVariable = "AIOPS_API_TOKEN"
)

var (
	// ErrNone is matched by the error for a person who has no token here.
	ErrNone = errors.New("no token")
	// errKind is an answer of an issuer without the one token that counts.
	errKind = errors.New("the issuer gave no token of the kind that the site takes: an ID token where the client is the audience, an access token elsewhere")

	code = regexp.MustCompile(`^[A-Za-z_]{1,64}$`)
	jwt  = regexp.MustCompile(`^[\w-]+\.([\w-]+)\.[\w-]*$`)
)

// Site is the site of a command and its caller. URL and TokenFile are those of the row, for what the
// environment does not say.
type Site struct {
	Dial           dialer.Dialer
	URL, TokenFile string
	Now            func() time.Time // nil for time.Now
}

// Safe reports whether a secret may go to the address raw: over TLS, or to this host.
func Safe(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || ip.IsLoopback())
}

// Address reads the base address of a site, in the one form by which its sign-in is kept: scheme and
// host in lower case, no default port and no slash at the end.
func Address(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("%q is no address of a site, such as https://aiops.example.com", raw)
	case !Safe(raw):
		return nil, fmt.Errorf("%q is not https, and a token would go over the network in clear", raw)
	}
	host, port := strings.ToLower(u.Host), u.Port()
	if port == "" || port == map[string]string{"http": "80", "https": "443"}[u.Scheme] {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return &url.URL{Scheme: u.Scheme, Host: host, Path: strings.TrimRight(u.Path, "/"), RawPath: strings.TrimRight(u.RawPath, "/")}, nil
}

// Address is that of the environment, of the row or of the last login, the first that there is.
func (s Site) Address(inv commands.Invocation) (*url.URL, error) {
	raw, _ := inv.Env(URLVariable)
	if raw = cmp.Or(raw, s.URL); raw == "" {
		if dir, err := home(inv); err == nil {
			b, _ := os.ReadFile(Last(dir))
			raw = strings.TrimSpace(string(b))
		}
	}
	if raw == "" {
		return nil, fmt.Errorf("no address of a site: set %s, or sign in with aiopsctl login <address>", URLVariable)
	}
	return Address(raw)
}

// Caller is where a call goes and the token that it carries: that of the environment, of the file of the
// row or of the sign-in to exactly this address. A command asks before each request.
func (s Site) Caller(ctx context.Context, inv commands.Invocation) (at *url.URL, token string, err error) {
	if at, err = s.Address(inv); err != nil {
		return nil, "", err
	}
	raw, ok := inv.Env(TokenVariable)
	if !ok && s.TokenFile == "" {
		k, err := s.current(ctx, inv, at)
		return at, k.Token, err
	}
	if !ok {
		b, err := os.ReadFile(s.TokenFile)
		if err != nil {
			return nil, "", fmt.Errorf("the token: %w", err)
		}
		raw = string(b)
	}
	token, err = Clean(raw)
	return at, token, err
}

// Clean is a token as it goes into a header.
func Clean(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: %s, or tokenFile of the row, is there and empty", ErrNone, TokenVariable)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the token is none: it holds a space or a character that is not ASCII")
	}
	return raw, nil
}

// Kept is a sign-in, as its file has it: what the site said at the login, and the tokens. Ends is by the
// clock of this computer.
type Kept struct {
	Issuer       string    `json:"issuer"`
	ClientID     string    `json:"clientID"`
	Audience     string    `json:"audience"`
	SubjectClaim string    `json:"subjectClaim"`
	GroupsClaim  string    `json:"groupsClaim"`
	Token        string    `json:"token"`
	RefreshToken string    `json:"refreshToken"`
	Ends         time.Time `json:"ends"`
}

// home is the directory of the sign-ins of a person.
func home(inv commands.Invocation) (string, error) {
	if d, _ := inv.Env("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "aiops"), nil
	}
	if d, _ := inv.Env("HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, ".config", "aiops"), nil
	}
	return "", fmt.Errorf("no token: neither XDG_CONFIG_HOME nor HOME says where a sign-in is kept: set %s", TokenVariable)
}

// File is that of the sign-in to the site at, and Last that with the address of the last login.
func File(dir string, at *url.URL) string {
	return filepath.Join(dir, "sites", url.QueryEscape(at.String())+".json")
}
func Last(dir string) string { return filepath.Join(dir, "site") }

// Read returns the sign-in to the site at as it is kept; without one the error matches ErrNone.
func Read(inv commands.Invocation, at *url.URL) (k Kept, err error) {
	dir, err := home(inv)
	if err != nil {
		return k, err
	}
	f, err := os.Open(File(dir, at))
	if errors.Is(err, fs.ErrNotExist) {
		return k, fmt.Errorf("%w: you are not signed in to %[2]s: run aiopsctl login %[2]s, or set %[3]s, for the internal listener to that of a sign-in: %[3]s=$(aiopsctl token)", ErrNone, at, TokenVariable)
	}
	if err != nil {
		return k, err
	}
	defer func() { _ = f.Close() }()
	if i, err := f.Stat(); err != nil || i.Mode().Perm()&0o077 != 0 { // of the open file, which nobody can exchange
		return k, errors.Join(fmt.Errorf("others can read %s: run aiopsctl logout %s and sign in again", f.Name(), at), err)
	}
	if json.NewDecoder(f).Decode(&k) != nil { // whose error could show a part of it
		return k, fmt.Errorf("%s holds no sign-in: run aiopsctl logout %s", f.Name(), at)
	}
	return k, nil
}

// current is the sign-in to the site at, renewed where it ends within a minute. A refresh token may be
// good for one use, so one command at a time renews, and one that waited finds the new token.
func (s Site) current(ctx context.Context, inv commands.Invocation, at *url.URL) (Kept, error) {
	now := s.Now
	if now == nil {
		now = time.Now
	}
	lasts := func(k Kept, d time.Duration) bool { return !now().Add(d).After(k.Ends) }
	k, err := Read(inv, at)
	if err != nil || lasts(k, time.Minute) || k.RefreshToken == "" && lasts(k, 0) {
		return k, err
	}
	dir, unlock, err := Lock(ctx, inv)
	if err != nil {
		return Kept{}, err
	}
	defer unlock()
	old := k.Token
	if k, err = Read(inv, at); err != nil || lasts(k, time.Minute) || k.Token != old && lasts(k, 0) {
		return k, err
	}
	var is Issuer
	var a Answer
	if err = errKind; k.RefreshToken != "" {
		is, err = Discover(ctx, s.Dial, k.Issuer)
	}
	if err == nil {
		err = Call(ctx, s.Dial, is.Token, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {k.RefreshToken}, "client_id": {k.ClientID}}, &a)
	}
	if err == nil {
		err = k.Take(a, now())
	}
	if no := (*Refusal)(nil); errors.Is(err, errKind) || errors.As(err, &no) && no.Code == "invalid_grant" {
		return Kept{}, fmt.Errorf("the sign-in to %[1]s is over: run aiopsctl login %[1]s", at)
	}
	if err != nil {
		return Kept{}, fmt.Errorf("the sign-in to %s was not renewed: %w", at, err)
	}
	b, _ := json.Marshal(k) // of texts and a time within a century
	return k, Write(File(dir, at), b)
}

// Lock makes the directory of the sign-ins and holds it for this process. It waits until ctx ends.
func Lock(ctx context.Context, inv commands.Invocation) (dir string, unlock func(), err error) {
	if dir, err = home(inv); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "sites"), 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "sites", ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return "", nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return dir, func() { _ = f.Close() }, nil // which gives the lock back
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || ctx.Err() != nil {
			return "", nil, errors.Join(cmp.Or(ctx.Err(), err), f.Close())
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Write replaces the file at path as a whole. Its mode is 0600, which os.CreateTemp gives.
func Write(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Refusal is an answer of no use: its status, and its error code (RFC 6749) where that is letters and _ alone. The rest
// is not shown, since it may repeat what was sent.
type Refusal struct {
	Status int
	Code   string
}

func (r *Refusal) Error() string {
	return strings.TrimSpace(fmt.Sprintf("the answer is of no use: %d %s", r.Status, r.Code))
}

// Call asks the address at, of a site or an issuer, and reads the answer into out, unless that is nil. It posts form in
// the body, or gets where form is nil. It follows no redirect: one of 307 would carry a secret to another host. An
// answer that is no success, or not such JSON, is a *Refusal.
func Call(ctx context.Context, d dialer.Dialer, at string, form url.Values, out any) error {
	method := http.MethodPost
	if form == nil {
		method = http.MethodGet
	}
	r, err := http.NewRequestWithContext(ctx, method, at, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h := dialer.Client(d, 30*time.Second)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer h.CloseIdleConnections()
	got, err := h.Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = got.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(got.Body, 1<<20))
	if err != nil {
		return err
	}
	var said struct{ Error string }
	switch ok := got.StatusCode/100 == 2; {
	case ok && (out == nil || json.Unmarshal(b, out) == nil):
		return nil
	case ok || json.Unmarshal(b, &said) != nil || !code.MatchString(said.Error):
		said.Error = ""
	}
	return &Refusal{got.StatusCode, said.Error}
}

// Issuer is the discovery document of an issuer. Device and Revocation are "" for one that has none.
type Issuer struct {
	Name       string `json:"issuer"`
	Token      string `json:"token_endpoint"`
	Device     string `json:"device_authorization_endpoint"`
	Revocation string `json:"revocation_endpoint"`
}

// Discover asks issuer for its endpoints, and refuses one that calls itself something else or has an
// endpoint in clear.
func Discover(ctx context.Context, d dialer.Dialer, issuer string) (is Issuer, err error) {
	if !Safe(issuer) {
		return is, fmt.Errorf("the issuer %q is not https", issuer)
	}
	if err := Call(ctx, d, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration", nil, &is); err != nil {
		return is, fmt.Errorf("the discovery of the issuer %s: %w", issuer, err)
	}
	if is.Name != issuer {
		return is, fmt.Errorf("the discovery of the issuer %s is that of %q", issuer, is.Name)
	}
	if !Safe(is.Token) || is.Device != "" && !Safe(is.Device) || is.Revocation != "" && !Safe(is.Revocation) {
		return is, fmt.Errorf("the issuer %s has no token_endpoint, or an endpoint that is not https", issuer)
	}
	return is, nil
}

// Answer is that of a token endpoint.
type Answer struct {
	Access  string  `json:"access_token"`
	ID      string  `json:"id_token"`
	Refresh string  `json:"refresh_token"`
	Life    float64 `json:"expires_in"`
}

// Take puts the tokens of an answer that came at the time at into k: the ID token where the client is the audience, the
// access token elsewhere. It reads what the server will ask of it, so that a wrong setting shows here, but for the
// signature. exp is not held against the clock of this computer, which may be wrong (ADR-071 decisions 14 and 16).
func (k *Kept) Take(a Answer, at time.Time) error {
	token := a.Access
	if k.ClientID == k.Audience {
		token = a.ID
	}
	if token == "" {
		return errKind
	}
	c, err := Claims(token)
	if err != nil {
		return err
	}
	exp, ends := c["exp"].(float64)
	list, _ := c["aud"].([]any)
	switch subject, _ := c[k.SubjectClaim].(string); {
	case c["iss"] != k.Issuer:
		return fmt.Errorf("the token is of another issuer than %s", k.Issuer)
	case c["aud"] != k.Audience && !slices.Contains(list, any(k.Audience)):
		return fmt.Errorf("the token is not for the audience %q, which the issuer has to put into those of the client %q", k.Audience, k.ClientID)
	case !ends:
		return errors.New("the token does not say when it ends")
	case subject == "":
		return fmt.Errorf("the token has no text in the claim %q, by which the site names a person", k.SubjectClaim)
	}
	life := exp - float64(at.Unix())
	if from, _ := c["iat"].(float64); from > 0 && from <= exp {
		life = min(exp-from, cmp.Or(max(0, a.Life), exp-from))
	}
	k.Token, k.RefreshToken = token, cmp.Or(a.Refresh, k.RefreshToken)
	life = max(0, min(life, 1<<32)) // a much longer one overflows
	k.Ends = at.UTC().Truncate(time.Second).Add(time.Duration(life * float64(time.Second)))
	return nil
}

// Claims are those of a token, whose signature nobody has checked here.
func Claims(token string) (c map[string]any, err error) {
	if parts := jwt.FindStringSubmatch(token); parts != nil {
		b, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(b, &c)
	}
	if c == nil {
		return nil, errors.New("the token is no JWT, so nothing can be read in it")
	}
	return c, nil
}
