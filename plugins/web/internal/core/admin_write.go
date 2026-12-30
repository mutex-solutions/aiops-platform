// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const (
	installPath = "/ui/admin/install"
	switchPath  = "/ui/admin/switch"
	removePath  = "/ui/admin/remove"
	undoPath    = "/ui/admin/undo"
)

func validActID(id string) bool {
	return len(id) == 64 && !strings.ContainsFunc(id, func(c rune) bool {
		return (c < '0' || c > '9') && (c < 'a' || c > 'f')
	})
}

func (r *row) adminMessage(w nethttp.ResponseWriter, a *asker, code int, title, note string) {
	r.adminRender(w, a, code, "message", title, note)
}

func (r *row) adminRender(w nethttp.ResponseWriter, a *asker, code int, page, title string, body any) {
	f := a.frame(title, "Admin", body)
	if title != "Activity" {
		f.Part = "Plugins"
	}
	r.render(w, code, page, "page", f)
}

// The manager keeps one act for this person, form and request, even if two requests arrive at once.
func actID(once, subject string, in pluginmanager.Ask) string {
	raw, _ := json.Marshal([]any{once, subject, in})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (r *row) startPlugin(title, action string, keep []field) nethttp.HandlerFunc {
	return r.sure(title, append(keep, field{"once", ""}), func(a *asker, w nethttp.ResponseWriter, form url.Values) {
		in, no := pluginAsk(action, form)
		once := form.Get("once")
		if !onceID.MatchString(once) || no != "" {
			r.adminMessage(w, a, nethttp.StatusBadRequest, title, cmp.Or(no, "The form was not whole. Open the page and try again.")+" Nothing was done.")
			return
		}
		who, _ := identities.FromContext(a.ctx)
		in.ID = actID(once, who.Subject(), in)
		d, ok := r.manager.get()
		if !ok {
			r.adminMessage(w, a, nethttp.StatusServiceUnavailable, title, a.failed("the plugins", nil)+" Nothing was done.")
			return
		}
		_, err := d.Start(a.ctx, in)
		switch {
		case err == nil:
			w.Header().Set("Location", activityPath+"/"+in.ID)
			w.WriteHeader(nethttp.StatusSeeOther)
		case errors.Is(err, pluginmanager.ErrCaller), errors.Is(err, tenants.ErrDenied):
			r.adminMessage(w, a, nethttp.StatusForbidden, title, "You cannot change the plugins of this site. Nothing was done.")
		case errors.Is(err, operations.ErrUsage), errors.Is(err, operations.ErrRefused):
			r.log.WarnContext(a.ctx, "a plugin change could not begin", "error", err)
			r.adminMessage(w, a, nethttp.StatusBadRequest, title, "The site did not take this request. Nothing was done.")
		default:
			r.adminMessage(w, a, nethttp.StatusServiceUnavailable, title, a.failed("the plugins", err)+" Nothing was done.")
		}
	})
}

func pluginAsk(action string, form url.Values) (in pluginmanager.Ask, no string) {
	switch action {
	case installPath:
		in = pluginmanager.Ask{Do: pluginmanager.Install, Spec: typed(form, "spec"), Index: form.Get("index"), Digest: form.Get("digest")}
		digest, sha := strings.CutPrefix(in.Digest, "sha256:")
		switch {
		case form.Get("read") != "yes":
			no = "Tick the box to say you have read what it may do."
		case !validSpec(in.Spec), !sha || !validActID(digest), in.Index != "" && !operations.BundleName(in.Index):
			no = "Read what it is again before you install it."
		}
	case switchPath:
		in.Do = map[string]string{"yes": pluginmanager.Enable, "no": pluginmanager.Disable}[form.Get("on")]
		in.Rows = slices.Compact(slices.Sorted(slices.Values(form["row"])))
		if in.Do == "" || len(in.Rows) == 0 || slices.Contains(in.Rows, "") {
			no = "The form does not say which rows to switch on or off."
		}
	case removePath:
		in.Do, in.Target = pluginmanager.Remove, form.Get("id")
		if addedPath(in.Target, !strings.Contains(in.Target, "/")) == "" {
			no = "The form does not name a plugin to remove."
		}
	case undoPath:
		if in.Undoes = form.Get("act"); !validActID(in.Undoes) {
			no = "The form does not name a change to undo."
		}
	}
	return in, no
}
