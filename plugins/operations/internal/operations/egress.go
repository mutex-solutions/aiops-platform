// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/review"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unit"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The network allow-list of remote code whose manifest lists network entries (ADR-047,
// addition of 2026-12-23): what its proxy admits, and the unit rendered again where that
// changes.

// dialerGuarded is the plugin whose row config names the ranges that no outbound dial of
// the site enters.
const dialerGuarded = "aiops/dialer-guarded"

// rowRef names the rows of a profile that are about to be enabled, and the process's patch files.
type rowRef struct {
	profile string
	rows    []string
	running string
	patches []string
}

// of returns the --patch files that count for the profile p.
func (r rowRef) of(p string) []string {
	if p != r.running {
		return nil
	}
	return r.patches
}

// egressOf returns the allow-list of remote code id whose manifest lists entries, nil for
// none, and what it says of it. The image is the one that image.yaml of h names. An entry
// is a host with its port, 443 where it names none. A config: pointer is what every
// enabled row of the plugin in the home gives it, since one instance serves them all, and
// the row on, which a command is about to enable, counts as one. The refused ranges are
// those that the row of dialer-guarded names in each profile that names the plugin, and in
// that of on, and link-local for a profile whose row names none or that has no such row.
func (l Library) egressOf(ctx context.Context, h Home, id string, pm pluginYAML, on rowRef) (*unit.Egress, []string, error) {
	if len(pm.Capabilities.Network) == 0 {
		return nil, nil, nil
	}
	image, err := kernelImage(h)
	if name, digest, _ := strings.Cut(image, "@"); err == nil && (!strings.HasPrefix(digest, "sha256:") || imageRepo(name) != nil) {
		err = fmt.Errorf("%s names %s, which is no image of a registry by its digest", h.path("image.yaml"), image)
	}
	if err != nil {
		return nil, nil, refused("%s lists the network entries %q, and its allow-list runs from the aiops image: %v: run \"aiopsctl dist use\" on an image of a registry first", id, pm.Capabilities.Network, err)
	}
	e := &unit.Egress{Image: image}
	var pointers []string
	for _, n := range pm.Capabilities.Network {
		if p, ok := strings.CutPrefix(n, "config:"); ok {
			pointers = append(pointers, p)
			continue
		}
		to, err := hostPort(n)
		if err != nil {
			return nil, nil, refused("the network entry %q of %s: %v", n, id, err)
		}
		e.Allow = append(e.Allow, to)
	}
	linkLocal := []any{"169.254.0.0/16", "fe80::/10"} // where no row names the ranges (00 §5.7)
	var notes []string
	judged := false
	profiles := []string{on.profile} // the home may not hold the file of a shipped one yet
	for _, f := range h.glob("profiles/*/profile.yaml") {
		profiles = append(profiles, filepath.Base(filepath.Dir(f)))
	}
	for _, p := range union(profiles, nil) {
		if p == "" {
			continue
		}
		rd, err := l.composes(ctx, h, p, on.of(p))
		if err != nil {
			if p == on.profile {
				return nil, nil, err
			}
			notes = append(notes, fmt.Sprintf("%s does not render, so no row of it adds to the network allow-list of %s: %v", p, id, err))
			continue
		}
		named := p == on.profile
		for _, x := range rd.Composition.Rows {
			if x.Plugin != id {
				continue
			}
			named = true
			enables := p == on.profile && slices.Contains(on.rows, x.ID)
			if enables { // refused before the unit is written again
				if err := review.Overruled(h.Dir, &x, true); err != nil {
					return nil, nil, err
				}
			}
			if !x.Enabled && !enables {
				continue
			}
			for _, at := range pointers {
				to, err := pointed(x.Config, pm.ConfigSchema, at)
				if err != nil {
					return nil, nil, refused("the network entry %q of %s in the row %s of %s: %v", "config:"+at, id, x.ID, p, err)
				}
				e.Allow = append(e.Allow, to...)
			}
		}
		if !named {
			continue
		}
		var refuse any
		if i := slices.IndexFunc(rd.Composition.Rows, func(x launch.Row) bool { return x.Plugin == dialerGuarded && x.Enabled }); i >= 0 {
			c, _ := rd.Composition.Rows[i].Config.(map[string]any)
			refuse = c["refuse"]
		}
		list, ok := refuse.([]any)
		if !ok && refuse != nil {
			return nil, nil, refused("refuse of the row of %s in %s is a %T and no list of ranges", dialerGuarded, p, refuse)
		} else if !ok {
			list = linkLocal
		}
		for _, v := range list {
			r, err := netip.ParsePrefix(fmt.Sprint(v))
			if err == nil && r.Addr().Is4In6() {
				err = fmt.Errorf("%s would match nothing: write the IPv4 range itself", r)
			}
			if err != nil {
				return nil, nil, refused("refuse of the row of %s in %s: %v", dialerGuarded, p, err)
			}
			e.Refuse = append(e.Refuse, r.String())
		}
		judged = true
	}
	if !judged { // no profile of the home names the plugin, as in the home of plugin verify
		for _, v := range linkLocal {
			e.Refuse = append(e.Refuse, fmt.Sprint(v))
		}
	}
	e.Allow, e.Refuse = union(e.Allow, nil), union(e.Refuse, nil)
	return e, notes, nil
}

// kernelImage is the image that image.yaml of h names by digest, the one that its kernel
// container runs from (ADR-047 decision 13).
func kernelImage(h Home) (string, error) {
	var img struct{ Image string }
	b, err := os.ReadFile(h.path("image.yaml"))
	if err == nil {
		err = yaml.Unmarshal(b, &img)
	}
	if err == nil && img.Image == "" {
		err = errors.New("the field image is empty")
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", launch.ErrNoImage, h.path("image.yaml"), err)
	}
	return img.Image, nil
}

// hostPort is <host>:<port> of v, a URL or a host with an optional port, 443 where it has
// none. The host is an address with no zone, or a name of letters, digits, '-', '_' and '.'
// that begins with no '-', so it is read as no flag of the proxy.
func hostPort(v string) (string, error) {
	host, port := v, "443"
	if u, err := url.Parse(v); strings.Contains(v, "://") {
		if err != nil {
			return "", errors.New("the value is not a URL") // the error of url holds the value, which may hold a credential
		}
		if host, port = u.Hostname(), u.Port(); port == "" {
			if port = map[string]string{"https": "443", "wss": "443", "http": "80", "ws": "80"}[u.Scheme]; port == "" {
				return "", fmt.Errorf("a URL of the scheme %q names its port", u.Scheme)
			}
		}
	} else if _, err := netip.ParseAddr(v); err != nil && strings.Contains(v, ":") {
		if host, port, err = net.SplitHostPort(v); err != nil {
			return "", errors.New("it is no URL and no host with an optional port")
		}
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	n, err := strconv.ParseUint(port, 10, 16)
	if to := net.JoinHostPort(host, strconv.FormatUint(n, 10)); err == nil && !strings.HasPrefix(host, "-") && !strings.Contains(host, "%") && tableHostPort(to) {
		return to, nil
	}
	return "", errors.New("it is no URL and no host with an optional port")
}

// pointed returns what the JSON Pointer at names in the config of a row, or its default in
// the config schema: a string or a list of strings, none where neither gives it a value.
func pointed(config, schema any, at string) ([]string, error) {
	v := config
	for _, k := range strings.Split(strings.TrimPrefix(at, "/"), "/") {
		k = strings.ReplaceAll(strings.ReplaceAll(k, "~1", "/"), "~0", "~")
		m, _ := v.(map[string]any)
		s, _ := schema.(map[string]any)
		props, _ := s["properties"].(map[string]any)
		v, schema = m[k], props[k]
		if s, _ := schema.(map[string]any); v == nil {
			v = s["default"]
		}
	}
	list, ok := v.([]any)
	if !ok && v != nil {
		list = []any{v}
	}
	var out []string
	for _, x := range list {
		s, ok := x.(string)
		if _, ref := x.(launch.Ref); ref {
			return nil, errors.New("the value is a reference, which the server alone resolves: write the address itself in the config of the row")
		} else if !ok {
			return nil, fmt.Errorf("the value is a %T and no address", x)
		}
		if s == "" {
			continue
		}
		to, err := hostPort(s)
		if err != nil {
			return nil, err
		}
		out = append(out, to)
	}
	return out, nil
}

// recordedEgress is the allow-list that the fragment b of a unit holds, nil for none.
func recordedEgress(b []byte) *unit.Egress {
	var f struct {
		Services map[string]struct {
			Image   string
			Command []string
		}
	}
	_ = yaml.Unmarshal(b, &f)
	x, ok := f.Services["egress"]
	if !ok {
		return nil
	}
	e := &unit.Egress{Image: strings.ReplaceAll(x.Image, "$$", "$")}
	for i := 1; i < len(x.Command); i++ {
		switch x.Command[i-1] {
		case "--allow":
			e.Allow = append(e.Allow, x.Command[i])
		case "--refuse":
			e.Refuse = append(e.Refuse, x.Command[i])
		}
	}
	return e
}

// renetwork renders the unit of the remote plugin id again where its allow-list is not the
// one of the home as it is, with the row on counted as enabled, and has a running unit of
// this home take it. It writes under the lock and reaches the container runtime with none.
// It does nothing for a plugin that is not installed, lists no network entry or has no pin,
// which the command that calls it refuses or leaves.
func (l Library) renetwork(ctx context.Context, h Home, id string, on rowRef) (def.Change, error) {
	var pm pluginYAML
	if !remoteCode(h, id) || readYAML(h.path("bundles/"+id+"/plugin.yaml"), &pm) != nil || len(pm.Capabilities.Network) == 0 {
		return def.Change{}, nil
	}
	if _, err := os.Stat(h.path("remote/pins/" + id + "/cert.pem")); err != nil {
		return def.Change{}, nil
	}
	var notes []string
	done, err := h.Write(ctx, Write{Command: "the network allow-list of " + id, Plan: func() ([]Change, error) {
		in, files, n, err := l.unitFiles(ctx, h, id, on)
		notes = n
		if err != nil || files == nil {
			return nil, err
		}
		notes = append(notes, fmt.Sprintf("the network allow-list of %s is %q, and its unit was rendered again", id, in.egress.Allow))
		return []Change{{Path: "remote/units/" + id, Files: files}}, nil
	}})
	ch := def.Change{Written: done.Written, Notes: slices.Concat(done.Notes, notes)}
	if err != nil || len(done.Written) == 0 {
		return ch, err
	}
	st, err := l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: id, Action: "state"})
	command := "aiopsctl plugin start " + id
	switch {
	case err != nil: // a server process carries no Unit, and a host may have no runtime
		ch.Notes = append(ch.Notes, fmt.Sprintf("a running instance of %s keeps its former allow-list until %q runs on the host: %v", id, command, err))
		return ch, nil
	case !ours(h, id, st):
		return ch, nil
	case st.Target == "systemd":
		ch.Notes = append(ch.Notes, fmt.Sprintf("the running instance of %s keeps its former allow-list until root copies the unit files of %s again, reloads the service manager and %q runs",
			id, h.path("remote/units/"+id), command))
		return ch, nil
	}
	_, err = l.Box.Unit(ctx, launch.UnitRequest{Home: h.Dir, ID: id, Action: "start"})
	var x *launch.UnitRefusal
	if errors.As(err, &x) {
		err = worded(x, id, h.Dir, "")
	}
	if err != nil {
		return ch, fmt.Errorf("the running instance of %s did not take its new allow-list: %w", id, err)
	}
	return ch, nil
}

// unitFiles returns the files of the unit of id as install renders them now, nil where the
// home holds them, and what it says of the allow-list. Only the allow-list may differ, as
// after a change of a config value, of the ranges of dialer-guarded or of the image of the
// kernel; any other difference, and a denial of check 5, is refused.
func (l Library) unitFiles(ctx context.Context, h Home, id string, on rowRef) (locked, map[string][]byte, []string, error) {
	in, why := l.check5(ctx, h, id)
	if why != "" {
		return in, nil, nil, refused("%s is denied with check 5: %s: nothing was started", id, why)
	}
	now, notes, err := l.egressOf(ctx, h, id, in.pm, on)
	if err != nil {
		return in, nil, notes, err
	}
	in.egress = now
	files, d := l.held(h, &in)
	if d == "" {
		return in, nil, notes, nil
	}
	b, _ := os.ReadFile(h.path("remote/units/" + id + "/compose.yaml"))
	in.egress = recordedEgress(b)
	_, former := l.held(h, &in)
	in.egress = now
	if former != "" {
		return in, nil, notes, refused("the unit of %s in %s is not what install renders for the locked artifact: %s: remove the plugin from each profile that names it and install it again", id, h.Dir, d)
	}
	return in, files, notes, nil
}
