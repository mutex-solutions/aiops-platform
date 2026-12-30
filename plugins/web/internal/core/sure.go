// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/json"
	"errors"
	"mime"
	nethttp "net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
)

const (
	adminRoot    = "/ui/admin/"
	againPath    = adminRoot + "again/"
	adminCookie  = "__Secure-aiops-admin"
	resumeField  = "_again"
	maxAdminForm = 16 << 10
	freshFor     = 10 * time.Minute
	keepFor      = time.Hour
	formGone     = "This form is not kept any more. Fill it in again."
	formAway     = "The service that keeps the form does not answer. Nothing was done. Try again in a moment."
)

// field names something that can be kept. No field that takes a secret belongs in this list, and one
// with no Label is sent again without a word.
type field struct{ Name, Label string }

type keptField struct {
	field
	Values []string
}

type keptForm struct {
	Name, Path, Title string
	Until             time.Time
	Fields            []keptField
	Retype            []string
}

type actFlow struct{ Tenant, Key, Name string }

func (p *keptForm) take(form url.Values, keep []field) {
	for _, f := range keep {
		if f.Name != resumeField && form.Has(f.Name) {
			p.Fields = append(p.Fields, keptField{f, form[f.Name]})
		}
	}
}

func (p keptForm) values() url.Values {
	v := make(url.Values, len(p.Fields)+1)
	for _, f := range p.Fields {
		v[f.Name] = f.Values
	}
	return v
}

func recent(now, at time.Time) bool {
	return !at.After(now.Add(time.Minute)) && now.Before(at.Add(freshFor))
}

func (r *row) adminTag(at, value string) string { return r.seal.tag("admin-proof:" + at + ":" + value) }

func (r *row) proofCookie(value string, at time.Time) *nethttp.Cookie {
	text := strconv.FormatInt(at.Unix(), 10)
	left := at.Add(freshFor).Sub(r.clk.Now())
	age := -1
	if left > 0 {
		age = seconds(left)
	}
	c := cookie(adminCookie, text+"."+r.adminTag(text, value), age)
	c.Path, c.SameSite = adminRoot, nethttp.SameSiteStrictMode
	return c
}

func (r *row) fresh(q *nethttp.Request) bool {
	proof, err := q.Cookie(adminCookie)
	session, err2 := q.Cookie(sessionCookie)
	if err != nil || err2 != nil {
		return false
	}
	text, tag, _ := strings.Cut(proof.Value, ".")
	at, err := strconv.ParseInt(text, 10, 64)
	return err == nil && recent(r.clk.Now(), time.Unix(at, 0)) && hmac.Equal([]byte(tag), []byte(r.adminTag(text, session.Value)))
}

// One slot per session makes replacement a single write. Its name is derived from the random session key;
// the name in the sealed form changes at every replacement, so an old page cannot send the new form.
func (r *row) formKey(key string) string { return key + "." + r.seal.tag("admin-form:" + key)[:32] }

func (r *row) formData(tenant, key string) []byte {
	return []byte("admin-form:" + tenant + ":" + r.formKey(key))
}

func (r *row) keepForm(ctx context.Context, tenant, key string, p keptForm) error {
	left := p.Until.Sub(r.clk.Now())
	if left <= 0 {
		return told{nethttp.StatusNotFound, formGone}
	}
	raw, _ := json.Marshal(p) // only texts and a time of the row
	ctx, stop := context.WithTimeout(ctx, storeTime)
	defer stop()
	return r.kv.Set(ctx, r.formKey(key), r.seal.aead.Seal(nil, nil, raw, r.formData(tenant, key)), left)
}

func (r *row) readForm(ctx context.Context, tenant, key string) (p keptForm, err error) {
	ctx, stop := context.WithTimeout(ctx, storeTime)
	defer stop()
	raw, found, err := r.kv.Get(ctx, r.formKey(key))
	if !found || err != nil {
		return p, err
	}
	clear, err := r.seal.aead.Open(nil, nil, raw, r.formData(tenant, key))
	if err != nil || json.Unmarshal(clear, &p) != nil || !r.clk.Now().Before(p.Until) {
		return keptForm{}, nil
	}
	return p, nil
}

func (r *row) dropForm(ctx context.Context, key string) error {
	ctx, stop := context.WithTimeout(ctx, storeTime)
	defer stop()
	return r.kv.Delete(ctx, r.formKey(key))
}

func (r *row) finishAct(w nethttp.ResponseWriter, q *nethttp.Request, as context.Context, by identities.Caller, f flow, token signed, random, value string, raw []byte) (string, error) {
	act := *f.Act
	var facts struct {
		At *int64 `json:"auth_time"`
	}
	if token.id.Claims(&facts) != nil || facts.At == nil {
		return "", told{nethttp.StatusForbidden, "This issuer does not say when a person signed in, so nothing was done. With freshSignIn: false in the config of the row web the session alone is enough for an act, and whoever copies a session can act too."}
	}
	at := time.Unix(*facts.At, 0)
	if !recent(r.clk.Now(), at) {
		return "", told{nethttp.StatusForbidden, "The issuer did not confirm a sign-in in the last 10 minutes. Nothing was done."}
	}
	old, tenant, key, err := r.entry(q.Context(), q)
	if errors.Is(err, errNoSession) {
		return "", told{nethttp.StatusNotFound, formGone}
	}
	if err != nil {
		return "", told{nethttp.StatusServiceUnavailable, formAway}
	}
	if tenant != act.Tenant || key != act.Key {
		return "", told{nethttp.StatusNotFound, formGone}
	}
	claim, err := r.claim(q.Context(), q)
	if errors.Is(err, errNoSession) {
		return "", told{nethttp.StatusNotFound, formGone}
	}
	if err != nil {
		return "", told{nethttp.StatusServiceUnavailable, formAway}
	}
	if by.Tenant() != claim.Tenant || by.Subject() != claim.PlatformSubject() || token.id.Issuer != claim.Issuer || token.id.Subject != claim.Subject {
		return "", told{nethttp.StatusForbidden, "Sign in with the same account you used to send this form. Nothing was done."}
	}
	next := kvKey(random)
	to := f.To
	if act.Name != "" {
		p, err := r.readForm(old, tenant, key)
		if err != nil {
			return "", told{nethttp.StatusServiceUnavailable, formAway}
		}
		if p.Name != act.Name || !adminTarget(p.Path) {
			return "", told{nethttp.StatusNotFound, formGone}
		}
		if err := r.keepForm(as, tenant, next, p); err != nil {
			return "", told{nethttp.StatusServiceUnavailable, formAway}
		}
		to = againPath + p.Name
	} else if !adminTarget(to) {
		return "", told{nethttp.StatusNotFound, formGone}
	}
	if err := r.kv.Set(as, next, raw, r.cfg.Session); err != nil {
		if act.Name != "" {
			_ = r.dropForm(as, next)
		}
		return "", err
	}
	if err := r.end(q); err != nil {
		_ = r.kv.Delete(as, next)
		if act.Name != "" {
			_ = r.dropForm(as, next)
		}
		return "", err
	}
	// Once the old session is gone, even a form that could not be deleted is unreachable.
	_ = r.dropForm(old, key)
	nethttp.SetCookie(w, cookie(sessionCookie, value, int(r.cfg.Session.Seconds())))
	nethttp.SetCookie(w, r.proofCookie(value, at))
	return to, nil
}

// bareMessage is a page of the administration for a request that may have passed no identity, as the way back
// from the issuer.
func (r *row) bareMessage(w nethttp.ResponseWriter, q *nethttp.Request, code int, title, says string) {
	who, _ := identities.FromContext(q.Context())
	f := frame{Title: title, At: "Admin", Who: who.Subject(), Tenant: who.Tenant(), Now: r.clk.Now(), Body: says}
	r.render(w, code, "message", "page", f)
}

// sure takes a form only after the checks of the page and, where the site asks for it, a recent sign-in.
func (r *row) sure(title string, keep []field, do func(a *asker, w nethttp.ResponseWriter, form url.Values)) nethttp.HandlerFunc {
	return r.surePrepared(title, func(*asker, *nethttp.Request, url.Values) ([]field, []string, int, string) {
		return keep, nil, 0, ""
	}, func(a *asker, w nethttp.ResponseWriter, _ *nethttp.Request, form url.Values) { do(a, w, form) })
}

func (r *row) adminForm(w nethttp.ResponseWriter, q *nethttp.Request, most int64) (*asker, url.Values) {
	if !r.cfg.Administration {
		nethttp.NotFound(w, q)
		return nil, nil
	}
	refuse := func(code int, says string) { r.bareMessage(w, q, code, "Not done", says+" Nothing was done.") }
	form, code, no := r.sent(w, q, most)
	if no != "" {
		refuse(code, no)
		return nil, nil
	}
	if kind, _, _ := mime.ParseMediaType(q.Header.Get("Content-Type")); kind != "application/x-www-form-urlencoded" {
		refuse(nethttp.StatusBadRequest, "The form cannot be read.")
		return nil, nil
	}
	a, p := r.asks(q), r.perms[q.Pattern]
	if !adminTarget(q.URL.EscapedPath()) || p == "" {
		nethttp.NotFound(w, q)
		return nil, nil
	}
	if no := a.refused(p); no != "" {
		refuse(nethttp.StatusForbidden, no)
		return nil, nil
	}
	return a, form
}

// sureUnkept returns to the empty page after sign-in. No part of the submission is kept.
func (r *row) sureUnkept(title string, most int64, do func(*asker, nethttp.ResponseWriter, *nethttp.Request, url.Values)) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, q *nethttp.Request) {
		a, form := r.adminForm(w, q, most)
		if a == nil {
			return
		}
		if !r.cfg.FreshSignIn || r.fresh(q) {
			do(a, w, q, form)
			return
		}
		_, tenant, key, err := r.entry(q.Context(), q)
		switch {
		case errors.Is(err, errNoSession):
			r.bareMessage(w, q, nethttp.StatusForbidden, title, "The administration needs a session of this browser. Nothing was done.")
		case err != nil:
			r.bareMessage(w, q, nethttp.StatusServiceUnavailable, title, "The service that keeps the session does not answer. Nothing was done.")
		default:
			r.beginSignIn(w, q, flow{To: q.URL.EscapedPath(), Act: &actFlow{Tenant: tenant, Key: key}})
		}
	}
}

// surePrepared lets an authoritative schema decide which values may be kept.
func (r *row) surePrepared(title string, prepare func(*asker, *nethttp.Request, url.Values) ([]field, []string, int, string), do func(*asker, nethttp.ResponseWriter, *nethttp.Request, url.Values)) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, q *nethttp.Request) {
		a, form := r.adminForm(w, q, maxAdminForm)
		if a == nil {
			return
		}
		refuse := func(code int, says string) { r.bareMessage(w, q, code, "Not done", says) }
		to := q.URL.EscapedPath()
		fresh, name := !r.cfg.FreshSignIn || r.fresh(q), form.Get(resumeField)
		if fresh && !form.Has(resumeField) {
			do(a, w, q, form)
			return
		}
		as, tenant, key, err := r.entry(q.Context(), q)
		if errors.Is(err, errNoSession) {
			refuse(nethttp.StatusForbidden, "The administration needs a session of this browser. Nothing was done.")
			return
		}
		if err != nil {
			refuse(nethttp.StatusServiceUnavailable, formAway)
			return
		}
		if form.Has(resumeField) {
			kept, err := r.readForm(as, tenant, key)
			switch {
			case err != nil:
				refuse(nethttp.StatusServiceUnavailable, formAway)
			case !onceID.MatchString(name) || kept.Name != name || kept.Path != to:
				refuse(nethttp.StatusNotFound, formGone)
			case !fresh:
				r.beginSignIn(w, q, flow{Act: &actFlow{tenant, key, name}})
			case r.dropForm(as, key) != nil:
				refuse(nethttp.StatusServiceUnavailable, formAway)
			default:
				a.retype = kept.Retype
				do(a, w, q, kept.values())
			}
			return
		}
		keep, retype, code, no := prepare(a, q, form)
		if no != "" {
			refuse(code, no)
			return
		}
		kept := keptForm{Name: rand.Text(), Path: to, Title: title, Until: r.clk.Now().Add(keepFor), Retype: retype}
		kept.take(form, keep)
		if err := r.keepForm(as, tenant, key, kept); err != nil {
			refuse(nethttp.StatusServiceUnavailable, formAway)
			return
		}
		r.beginSignIn(w, q, flow{Act: &actFlow{tenant, key, kept.Name}})
	}
}

func adminTarget(to string) bool {
	return strings.HasPrefix(to, adminRoot) && !strings.ContainsAny(to, "?#") && below(to) != ""
}

// again needs the session, not the Strict proof: a navigation from the issuer need not carry it.
func (r *row) again(w nethttp.ResponseWriter, q *nethttp.Request) {
	name := q.PathValue("name")
	as, tenant, key, err := r.entry(q.Context(), q)
	if errors.Is(err, errNoSession) || !onceID.MatchString(name) {
		r.bareMessage(w, q, nethttp.StatusNotFound, "Form not kept", formGone)
		return
	}
	if err != nil {
		r.bareMessage(w, q, nethttp.StatusServiceUnavailable, "Not available", formAway)
		return
	}
	p, err := r.readForm(as, tenant, key)
	if err != nil {
		r.bareMessage(w, q, nethttp.StatusServiceUnavailable, "Not available", formAway)
		return
	}
	if p.Name != name || !adminTarget(p.Path) {
		r.bareMessage(w, q, nethttp.StatusNotFound, "Form not kept", formGone)
		return
	}
	a := r.asks(q)
	u, _ := url.Parse(p.Path)
	_, pattern := r.paths.Handler(&nethttp.Request{Method: nethttp.MethodPost, URL: u, Host: q.Host})
	if perm := r.perms[pattern]; perm == "" {
		r.bareMessage(w, q, nethttp.StatusNotFound, "Form not kept", formGone)
	} else if no := a.refused(perm); no != "" {
		r.bareMessage(w, q, nethttp.StatusForbidden, "Not available", no)
	} else {
		values := p.values()
		values.Set(resumeField, p.Name)
		back := p.Path
		if id, ok := strings.CutPrefix(p.Path, settingsPath+"/"); ok {
			if values.Get("intent") == "text" {
				back += "?" + url.Values{"row": {values.Get("row")}}.Encode()
			} else {
				back = adminPluginsPath + "/" + id + "#settings"
			}
		}
		// A form already at the limit does not need to send its values again.
		body := struct {
			keptForm
			Back        string
			ReceiptOnly bool
		}{p, back, len(values.Encode()) > maxAdminForm}
		r.render(w, nethttp.StatusOK, "again", "page", a.frame(p.Title, "Admin", body))
	}
}
