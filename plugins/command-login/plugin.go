// SPDX-License-Identifier: Apache-2.0

// Package commandlogin is the row command-login of aiopsctl: login, logout, whoami and token (ADR-071 decisions 11
// to 19). login is the device authorization grant (RFC 8628): it prints an address and a code, the person signs in at
// the issuer in any browser, here or on another machine, and the command goes on by itself. It asks the site for the
// issuer and the client. The sign-in is kept for that site alone, and every command of the public listener renews and
// uses it, by the package signin beside the definition of commands.
package commandlogin

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-login"

// Config is the row config, which has no field: a person signs in to more than one site.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(spec(time.Now, wait))

// spec is the row on a clock and a wait, which a test replaces.
func spec(now func() time.Time, wait func(context.Context, time.Duration) error) plugin.Spec[Config] {
	return plugin.Spec[Config]{
		ID:        ID,
		Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
		Registers: []kernel.AnyKey{commands.Key},
		Apply: func(c *kernel.Context, _ *Config) error {
			var errs []error
			add := func(run func(command, context.Context, commands.Invocation) error, s commands.Spec) {
				errs = append(errs, commands.Key.Of(c).Register(c, s, command{signin.Site{Dial: dialer.Key.Of(c), Now: now}, wait, run}))
			}
			add(command.login, commands.Spec{Path: []string{"login"}, Summary: "Sign in to a site with a browser, on this machine or on another one.", Args: []string{"[<address>]"}, Max: 1})
			add(command.logout, commands.Spec{Path: []string{"logout"}, Summary: "End the sign-in to a site, at its issuer and here.", Args: []string{"[<address>]"}, Max: 1})
			add(command.whoami, commands.Spec{Path: []string{"whoami"}, Summary: "Print the site, the subject and the groups that your token has, and when it ends."})
			add(command.token, commands.Spec{Path: []string{"token"}, Summary: "Print your token, renewed, for a script."})
			return errors.Join(errs...)
		},
	}
}

type command struct {
	site signin.Site
	wait func(context.Context, time.Duration) error
	run  func(command, context.Context, commands.Invocation) error
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return x.run(x, ctx, inv)
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// address is that of the command line, or else as for any command.
func (x command) address(inv commands.Invocation) (*url.URL, error) {
	if len(inv.Args) > 0 {
		return signin.Address(inv.Args[0])
	}
	return x.site.Address(inv)
}

// say writes one line for the person. A site or an issuer may have written a part of it.
func say(inv commands.Invocation, format string, a ...any) {
	fmt.Fprintln(inv.Err, strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '\uFFFD'
	}, fmt.Sprintf(format, a...)))
}

// device is the answer of a device authorization endpoint (RFC 8628 section 3.2). Code is a secret, which is never
// shown.
type device struct {
	Code     string  `json:"device_code"`
	UserCode string  `json:"user_code"`
	Address  string  `json:"verification_uri"`
	Complete string  `json:"verification_uri_complete"`
	Ends     float64 `json:"expires_in"`
	Interval float64 `json:"interval"`
}

func (x command) login(ctx context.Context, inv commands.Invocation) error {
	at, err := x.address(inv)
	if err != nil {
		return err
	}
	var site httpdef.SignInAnswer
	_, route, _ := strings.Cut(httpdef.SignIn, " ")
	err = signin.Call(ctx, x.site.Dial, at.JoinPath(route).String(), nil, &site)
	if no := (*signin.Refusal)(nil); errors.As(err, &no) && no.Status == http.StatusNotFound {
		return fmt.Errorf("%s has no sign-in for aiopsctl: its config has no login.clientID, it is of an earlier version, the address is that of the internal listener, or it is still starting. A token in %s works without one", at, signin.TokenVariable)
	}
	if err != nil {
		return fmt.Errorf("%s does not say how to sign in: %w", at, err)
	}
	old, err := signin.Read(inv, at)
	if err != nil && !errors.Is(err, signin.ErrNone) {
		return err
	}
	if err == nil && (old.Issuer != site.Issuer || old.ClientID != site.ClientID || old.Audience != site.Audience) {
		return fmt.Errorf("%[1]s names the issuer %[2]q, the client %[3]q and the audience %[4]q, and you signed in to it with %[5]q, %[6]q and %[7]q. If that is meant, run aiopsctl logout %[1]s first",
			at, site.Issuer, site.ClientID, site.Audience, old.Issuer, old.ClientID, old.Audience)
	}
	is, err := signin.Discover(ctx, x.site.Dial, site.Issuer)
	if err != nil {
		return err
	}
	if is.Device == "" {
		return fmt.Errorf("the issuer %s offers no sign-in by a code: it has no device_authorization_endpoint", site.Issuer)
	}
	var d device
	if err := signin.Call(ctx, x.site.Dial, is.Device, url.Values{"client_id": {site.ClientID}, "scope": {strings.Join(site.Scopes, " ")}}, &d); err != nil {
		return fmt.Errorf("the issuer %s begins no sign-in for the client %q: %w", site.Issuer, site.ClientID, err)
	}
	open := cmp.Or(d.Complete, d.Address)
	if d.Code == "" || d.UserCode == "" || !signin.Safe(open) {
		return fmt.Errorf("the issuer %s gives no code, or an address to open that is not https", site.Issuer)
	}
	x.end(ctx, inv, old) // before the new one: an issuer may end every sign-in of the person at this client with it
	say(inv, "Signing in to %s at the issuer %s, by the client %q.", at, site.Issuer, site.ClientID)
	say(inv, "Open %s", open)
	say(inv, "The code is %s. Go on there only if you began this sign-in yourself.", d.UserCode)
	a, err := x.poll(ctx, is.Token, site.ClientID, d)
	if err != nil {
		return err
	}
	k := signin.Kept{Issuer: site.Issuer, ClientID: site.ClientID, Audience: site.Audience, SubjectClaim: site.SubjectClaim, GroupsClaim: site.GroupsClaim}
	if err = k.Take(a, x.site.Now()); err == nil {
		err = keep(ctx, inv, at, k)
	}
	if err != nil {
		k.RefreshToken = a.Refresh
		x.end(ctx, inv, k)
		return err
	}
	say(inv, "You are signed in to %s.", at)
	if k.RefreshToken == "" {
		say(inv, "The issuer gave no refresh token, so this lasts until %s.", k.Ends.Format(time.RFC3339))
	}
	if _, set := inv.Env(signin.TokenVariable); set {
		say(inv, "%s is set and goes first: unset it to use this sign-in.", signin.TokenVariable)
	}
	return nil
}

// poll asks for the tokens until the person is done (RFC 8628 section 3.5).
func (x command) poll(ctx context.Context, endpoint, client string, d device) (a signin.Answer, err error) {
	seconds := func(n float64) time.Duration { return time.Duration(max(1, min(n, 86400)) * float64(time.Second)) }
	every, end, last := seconds(cmp.Or(d.Interval, 5)), x.site.Now().Add(seconds(d.Ends)), errors.New("none")
	for {
		if err := x.wait(ctx, every); err != nil {
			return a, err
		}
		if !x.site.Now().Before(end) {
			return a, fmt.Errorf("the code ran out: run aiopsctl login again. The last answer of the issuer: %w", last)
		}
		last = signin.Call(ctx, x.site.Dial, endpoint, url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {d.Code}, "client_id": {client}}, &a)
		no := (*signin.Refusal)(nil)
		answered := errors.As(last, &no)
		switch {
		case last == nil:
			return a, nil
		case ctx.Err() != nil:
			return a, ctx.Err()
		case answered && no.Code == "slow_down":
			every += 5 * time.Second
		case answered && no.Status < 500 && no.Code != "authorization_pending":
			return a, fmt.Errorf("the issuer ended the sign-in: %w", last)
		}
	}
}

// keep writes the sign-in, and then that its site is the one of the last login.
func keep(ctx context.Context, inv commands.Invocation, at *url.URL, k signin.Kept) error {
	dir, unlock, err := signin.Lock(ctx, inv)
	if err != nil {
		return err
	}
	defer unlock()
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	if err := signin.Write(signin.File(dir, at), b); err != nil {
		return err
	}
	return signin.Write(signin.Last(dir), []byte(at.String()))
}

func (x command) logout(ctx context.Context, inv commands.Invocation) error {
	at, err := x.address(inv)
	if err != nil {
		return err
	}
	dir, unlock, err := signin.Lock(ctx, inv)
	if err != nil {
		return err
	}
	defer unlock()
	k, err := signin.Read(inv, at)
	if errors.Is(err, signin.ErrNone) {
		return err
	}
	if err == nil && k.RefreshToken != "" {
		err = x.revoke(ctx, k)
	}
	gone := os.Remove(signin.File(dir, at)) // whatever the issuer said
	if b, _ := os.ReadFile(signin.Last(dir)); strings.TrimSpace(string(b)) == at.String() {
		gone = errors.Join(gone, os.Remove(signin.Last(dir)))
	}
	if gone != nil {
		return errors.Join(gone, err)
	}
	if err != nil {
		return fmt.Errorf("the sign-in to %s is gone here, and its refresh token was not revoked at the issuer: %w", at, err)
	}
	say(inv, "You are signed out of %s.", at)
	return nil
}

// end revokes the refresh token of a sign-in that login does not keep, and says where that failed.
func (x command) end(ctx context.Context, inv commands.Invocation, k signin.Kept) {
	if k.RefreshToken == "" {
		return
	}
	if err := x.revoke(ctx, k); err != nil {
		say(inv, "A refresh token that is not kept was not revoked at the issuer: %v.", err)
	}
}

// revoke ends the refresh token at the issuer (RFC 7009).
func (x command) revoke(ctx context.Context, k signin.Kept) error {
	is, err := signin.Discover(ctx, x.site.Dial, k.Issuer)
	if err != nil {
		return err
	}
	if is.Revocation == "" {
		return errors.New("it has no revocation_endpoint")
	}
	return signin.Call(ctx, x.site.Dial, is.Revocation, url.Values{"client_id": {k.ClientID}, "token": {k.RefreshToken}, "token_type_hint": {"refresh_token"}}, nil)
}

// whoami says what the token has, and no role, which the server alone knows.
func (x command) whoami(ctx context.Context, inv commands.Invocation) error {
	at, token, err := x.site.Caller(ctx, inv)
	if err != nil {
		return err
	}
	c, err := signin.Claims(token)
	if err != nil {
		return err
	}
	k, err := signin.Read(inv, at)
	if err != nil { // the token is that of the environment, and nothing here names its claims
		k = signin.Kept{SubjectClaim: "sub", GroupsClaim: "groups"}
	}
	issuer, _ := c["iss"].(string)
	subject, _ := c[k.SubjectClaim].(string)
	if subject == "" {
		return fmt.Errorf("the token has no text in the claim %q, by which the site names a person", k.SubjectClaim)
	}
	lines := []string{"site: " + at.String(), "subject: " + issuer + "#" + subject}
	claim, there := c[k.GroupsClaim]
	groups, ok := claim.([]any)
	names := []string{fmt.Sprintf("groups, by the claim %q: %d", k.GroupsClaim, len(groups))}
	for _, g := range groups {
		name, text := g.(string)
		names, ok = append(names, "  "+strconv.Quote(name)), ok && text
	}
	switch {
	case !there:
		names = []string{fmt.Sprintf("groups: none, since the token has no claim %q", k.GroupsClaim)}
	case !ok:
		names = []string{fmt.Sprintf("groups: none, since the claim %q is no list of texts", k.GroupsClaim)}
	}
	ends := "the token does not say when it ends"
	if exp, ok := c["exp"].(float64); ok {
		ends = "ends: " + time.Unix(int64(exp), 0).UTC().Format(time.RFC3339)
	}
	inv.Err = inv.Out // say writes there
	for _, l := range append(append(lines, names...), ends) {
		say(inv, "%s", l)
	}
	return nil
}

// token prints that of the environment with no site at all, for a script that takes either.
func (x command) token(ctx context.Context, inv commands.Invocation) error {
	raw, set := inv.Env(signin.TokenVariable)
	token, err := signin.Clean(raw)
	if !set {
		_, token, err = x.site.Caller(ctx, inv)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(inv.Out, token)
	return err
}
