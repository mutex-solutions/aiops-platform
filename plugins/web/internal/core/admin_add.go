// SPDX-License-Identifier: Apache-2.0

package core

import (
	"crypto/rand"
	"errors"
	nethttp "net/http"
	"net/url"
	"strings"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
)

const addPath = "/ui/admin/add"
const addressHelp = "Enter an oci:// address or a plugin name with its version, such as pellgrove/queue-reader@1.4.0."

func validSpec(spec string) bool {
	if operations.OCISpec(spec) {
		return true
	}
	id, version, ok := operations.IndexSpec(spec)
	return ok && version != "" && addedPath(id, false) != ""
}

const namedRegistry = "A registry inside your network, or one with a password, has to be named first by whoever runs the server: kernel.registries of the chart, or prepare.sh --registry."

type addView struct{ Spec, Error string }

func (r *row) addPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	r.adminRender(w, r.asks(q), nethttp.StatusOK, "admin-add", "Add by address", addView{Spec: q.URL.Query().Get("spec")})
}

func (r *row) readPlugin(a *asker, w nethttp.ResponseWriter, form url.Values) {
	spec := typed(form, "spec")
	fail := func(code int, note string) {
		r.adminRender(w, a, code, "admin-add", "Add by address", addView{form.Get("spec"), note})
	}
	if !validSpec(spec) {
		fail(nethttp.StatusBadRequest, addressHelp)
		return
	}
	manager, ok := r.manager.get()
	if !ok {
		fail(nethttp.StatusServiceUnavailable, a.failed("the plugins", nil))
		return
	}
	x, err := manager.Review(a.ctx, spec, "")
	if err != nil {
		r.log.WarnContext(a.ctx, "a plugin could not be read", "error", err)
		switch {
		case errors.Is(err, operations.ErrUnreachable):
			fail(nethttp.StatusUnprocessableEntity, "The server could not read the plugin. Check the address. "+namedRegistry)
		case errors.Is(err, operations.ErrUsage):
			fail(nethttp.StatusBadRequest, addressHelp)
		case errors.Is(err, operations.ErrRefused):
			fail(nethttp.StatusUnprocessableEntity, "The site could not read this plugin. Check its address and try again.")
		default:
			fail(nethttp.StatusServiceUnavailable, "The service that keeps the plugins does not answer.")
		}
		return
	}
	p := reviewOf(x, spec, r.release, r.cluster)
	r.adminRender(w, a, nethttp.StatusOK, "admin-review", p.Title, p)
}

type reviewView struct {
	ID, Version, Digest, Pattern, Index, Owner, Release, Spec, Once, Title string
	From                                                                   string // the index that resolves Spec: an address names the artifact itself
	Key, Others, DistLines                                                 []string
	Stops                                                                  []operations.Stop
	Causes                                                                 map[string]bool
	PublisherView                                                          publisherView
	Cluster                                                                bool
}

func reviewOf(x pluginmanager.Review, spec, release string, cluster bool) reviewView {
	p := reviewView{ID: x.ID, Digest: x.Digest, Key: keyGroups(x.Key), Release: release, Cluster: cluster}
	p.Causes = map[string]bool{}
	for _, s := range x.Stops {
		p.Causes[s.Cause] = true
	}
	switch {
	case p.Causes[operations.StopUntrusted]:
		// Nothing from the manifest, including any other reason derived from it, belongs on this page.
		p.Stops = []operations.Stop{{Cause: operations.StopUntrusted}}
	case len(x.Stops) != 0:
		p.Version, p.Spec, p.Stops, p.DistLines = x.Version, spec, x.Stops, x.DistLines
	default:
		p.Title = "Read this before you install"
		p.Version, p.Spec, p.Once = x.Version, spec, rand.Text()
		p.Owner, _, _ = strings.Cut(x.ID, "/")
		p.Pattern, p.Index, p.Others = x.Pattern, x.Index, x.Others
		if !operations.OCISpec(spec) {
			p.From = x.Index
		}
		p.PublisherView = publisherOf(x.Added)
		p.PublisherView.Review = true
		return p
	}
	p.Title = "This plugin cannot be installed yet"
	return p
}
