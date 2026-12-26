// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The network allow-list of remote code whose manifest lists network entries (ADR-047,
// addition of 2026-12-23): what install, enable, start, disable and verify render of it.

const (
	siteImage = "registry.test/site/aiops@sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	pointerOf = `capabilities: {network: ["api.example", "Files.example:8443", "config:/url", "config:/more/a~1b"]}
configSchema: {type: object, properties: {url: {type: string}, more: {type: object, properties: {a/b: {type: array, items: {type: string}}}}}}
`
)

// networkPlugin is remotePlugin with the text at the end of its manifest.
func networkPlugin(text string) map[string]string {
	return remoteFiles("acme/echo-remote", func(m string) string { return m + text })
}

// networkSite is a home with acme/echo-remote, whose manifest ends in text, installed into
// dev and ops on a box that renders what the case says of each profile.
func networkSite(t testing.TB, text string) (*profileBox, Library, string) {
	t.Helper()
	b := &profileBox{unitBox: newUnitBox(), full: map[string][]launch.Row{}}
	l := Library{Box: b, LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	put(t, Home{Dir: home}, "image.yaml", "image: "+siteImage+"\n")
	spec, _ := p.publish(t, networkPlugin(text), true)
	for _, profile := range []string{"dev", "ops"} {
		if _, err := p.install(t, home, profile, spec); err != nil {
			t.Fatalf("install of a plugin with network entries: %v", err)
		}
	}
	return b, l, home
}

// proxyOf is the command of the second service of the fragment of the home, with its image.
func proxyOf(t testing.TB, home string) (string, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, "remote", "units", "acme", "echo-remote", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return proxyIn(t, string(b))
}

// proxyIn is proxyOf of the fragment text.
func proxyIn(t testing.TB, text string) (string, string) {
	t.Helper()
	var f struct {
		Services map[string]struct {
			Image   string
			Command []string
		}
	}
	if err := yaml.Unmarshal([]byte(text), &f); err != nil {
		t.Fatal(err)
	}
	return f.Services["egress"].Image, strings.Join(f.Services["egress"].Command, " ")
}

const (
	proxyHead = "egress --listen 0.0.0.0:3128 --allow api.example:443 --allow files.example:8443"
	proxyTail = " --refuse 169.254.0.0/16 --refuse fe80::/10"
)

func echoRow(enabled bool, config any) launch.Row {
	return launch.Row{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: enabled, Config: config}
}

// Install renders the hosts that the manifest lists, with the port 443 where an entry has
// none, the link-local ranges and the image that image.yaml names, and leaves a config:
// entry to enable; it refuses where the home names no image, with nothing written.
func TestInstallWithNetworkEntries(t *testing.T) {
	t.Parallel()
	_, _, installed := networkSite(t, pointerOf)
	if image, got := proxyOf(t, installed); image != siteImage || got != proxyHead+proxyTail {
		t.Errorf("the proxy runs %q from %s; want %q from %s", got, image, proxyHead+proxyTail, siteImage)
	}
	l := Library{Box: newRemoteBox(), LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	spec, _ := p.publish(t, networkPlugin(pointerOf), true)
	for _, image := range []string{"", "image: \"\"\n", "image: /site/dist/image@sha256:" + strings.Repeat("cd", 32) + "\n", "image: registry.test/site/aiops:latest\n"} {
		if image != "" {
			put(t, Home{Dir: home}, "image.yaml", image)
		}
		before := tree(t, Home{Dir: home})
		if _, err := p.install(t, home, "dev", spec); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "api.example") || !equal(tree(t, Home{Dir: home}), before) {
			t.Errorf("install in a home whose image.yaml is %q: %v; want a refusal that names the entries and nothing written", image, err)
		}
	}
}

// Enable resolves the config: entries of the row, a URL or a host or a list of them, for
// every enabled row of the site, since one instance serves them all, and has the running
// unit take the allow-list with no lock held, before the row reaches it; Disable takes
// back what its row alone gave.
func TestEnableResolvesTheConfigOfANetworkEntry(t *testing.T) {
	t.Parallel()
	b, l, home := networkSite(t, pointerOf)
	row := func(profile string) def.RowRequest {
		return def.RowRequest{Caller: caller(), Home: home, Profile: profile, Row: "echo-remote:echo"}
	}
	b.running, b.calls = true, nil
	b.full["dev"] = []launch.Row{echoRow(false, map[string]any{"url": "https://Metrics.Example/api", "more": map[string]any{"a/b": []any{"192.0.2.7:9000", "http://[2001:db8::1]/"}}})}
	b.full["ops"] = []launch.Row{echoRow(false, map[string]any{"url": "wss://ops.example"})}
	ch, err := l.Enable(t.Context(), row("dev"))
	allDev := "egress --listen 0.0.0.0:3128 --allow 192.0.2.7:9000 --allow [2001:db8::1]:80 --allow api.example:443 --allow files.example:8443 --allow metrics.example:443" + proxyTail
	if _, got := proxyOf(t, home); err != nil || got != allDev || !slices.ContainsFunc(ch.Written, func(p string) bool { return strings.HasSuffix(p, "remote/units/acme/echo-remote") }) {
		t.Fatalf("Enable wrote %q, %v; the proxy runs %q; want %q", ch.Written, err, got, allDev)
	}
	if want := []string{"state acme/echo-remote", "start acme/echo-remote"}; !slices.Equal(b.calls, want) {
		t.Errorf("Enable reached the runtime with %q; want %q and no lock held", b.calls, want)
	}

	// A second enable with the same value changes nothing, and ops adds its own.
	b.full["dev"][0].Enabled, b.calls = true, nil
	if _, err := l.Enable(t.Context(), row("dev")); err != nil || len(b.calls) != 0 {
		t.Errorf("a second Enable: %v, calls %q; want no call", err, b.calls)
	}
	if _, err := l.Enable(t.Context(), row("ops")); err != nil {
		t.Fatal(err)
	}
	b.full["ops"][0].Enabled = true
	if _, got := proxyOf(t, home); got != strings.Replace(allDev, proxyTail, " --allow ops.example:443"+proxyTail, 1) {
		t.Errorf("the proxy of two enabled rows runs %q", got)
	}
	b.full["ops"][0].Enabled = false
	ch, err = l.Disable(t.Context(), row("ops"))
	if _, got := proxyOf(t, home); err != nil || ch.Unit.Outcome != def.UnitLeft || got != allDev {
		t.Errorf("Disable in ops = %+v, %v; the proxy runs %q; want what dev gives alone", ch.Unit, err, got)
	}

	// On the systemd target the operator copies the files again, and says so.
	b.target, b.calls = "systemd", nil
	b.full["dev"][0].Config = map[string]any{"url": "https://second.example"}
	ch, err = l.Enable(t.Context(), row("dev"))
	if err != nil || !slices.Equal(b.calls, []string{"state acme/echo-remote"}) || !strings.Contains(strings.Join(ch.Notes, "\n"), "until root copies the unit files") {
		t.Errorf("Enable on the systemd target = %q, %v, calls %q; want the copy named and nothing started", ch.Notes, err, b.calls)
	}
	// A server process, which carries no Unit, names the command.
	b.carried = false
	b.full["dev"][0].Config = map[string]any{"url": "https://third.example"}
	if ch, err = l.Enable(t.Context(), row("dev")); err != nil || !strings.Contains(strings.Join(ch.Notes, "\n"), `until "aiopsctl plugin start acme/echo-remote" runs on the host`) {
		t.Errorf("Enable in a server process = %q, %v", ch.Notes, err)
	}
}

// An enable whose value is no address, a reference that the server alone resolves among
// them, is refused before anything is written; one that the unit or the row refuses puts
// the allow-list back.
func TestEnableRefusesAValueThatIsNoAddress(t *testing.T) {
	t.Parallel()
	b, l, home := networkSite(t, pointerOf)
	enable := func(config any) (def.Change, error) {
		b.full["dev"] = []launch.Row{echoRow(false, config)}
		return l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
	}
	b.full["dev"] = []launch.Row{echoRow(false, nil)}
	before := tree(t, Home{Dir: home})
	for name, v := range map[string]any{
		"a reference":         launch.Ref{Scheme: "env", Name: "URL"},
		"a number":            int64(7),
		"another scheme":      "postgres://user:hunter2@db.example/x",
		"a path":              "api.example/x",
		"a host with a space": "api example",
		"a port of 0":         "api.example:0",
		"no host":             "https://:443",
		"a flag":              "--allow",
		"a zone":              "http://[fe80::1%25eth0]/",
	} {
		_, err := enable(map[string]any{"url": v})
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "config:/url") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v; want a refusal that names the entry and not a credential", name, err)
		}
		if after := tree(t, Home{Dir: home}); !equal(after, before) {
			t.Errorf("%s: something was written", name)
		}
	}
	b.running, b.unitBox.fails = true, map[string]error{"start": errors.New("no such image")}
	if _, err := enable(map[string]any{"url": "https://metrics.example"}); err == nil || !strings.Contains(err.Error(), "no such image") {
		t.Errorf("Enable whose unit does not take the allow-list: %v", err)
	}
	if after := tree(t, Home{Dir: home}); !equal(after, before) {
		t.Error("an Enable that failed left the home changed")
	}
}

// Start renders the unit again where the allow-list changed since, by the config of an
// enabled row, by the image that dist use named or by the ranges of a dialer-guarded row
// of a profile that names the plugin; it refuses a unit that differs otherwise.
func TestStartRendersAChangedAllowList(t *testing.T) {
	t.Parallel()
	b, l, home := networkSite(t, pointerOf)
	b.full["dev"] = []launch.Row{echoRow(true, map[string]any{"url": "https://metrics.example"}),
		{ID: "dialer", Plugin: "aiops/dialer-guarded", Enabled: true, Config: map[string]any{"refuse": []any{"198.51.100.0/24", "169.254.0.0/16"}}}}
	b.full["cli"] = []launch.Row{{ID: "dialer", Plugin: "aiops/dialer-guarded", Enabled: true, Config: map[string]any{"refuse": []any{"192.0.2.0/24"}}}}
	put(t, Home{Dir: home}, "image.yaml", "image: "+strings.ReplaceAll(siteImage, "cd", "ef")+"\n")
	s, err := start(t, l, home, nil)
	image, got := proxyOf(t, home)
	if want := proxyHead + " --allow metrics.example:443 --refuse 169.254.0.0/16 --refuse 198.51.100.0/24"; err != nil || got != want || image != strings.ReplaceAll(siteImage, "cd", "ef") {
		t.Fatalf("Start: %v; the proxy runs %q from %s; want %q", err, got, image, want)
	}
	if !strings.Contains(strings.Join(s.Change.Notes, "\n"), "the network allow-list of acme/echo-remote changed") {
		t.Errorf("Start says %q; want the change named", s.Change.Notes)
	}
	if s, err = start(t, l, home, nil); err != nil || len(s.Change.Written) != 0 {
		t.Errorf("a second Start wrote %q, %v; want nothing", s.Change.Written, err)
	}
	b.full["ops"] = []launch.Row{echoRow(false, nil)} // a profile with no row of dialer-guarded refuses link-local
	if _, err := start(t, l, home, nil); err != nil {
		t.Fatal(err)
	}
	if _, got := proxyOf(t, home); !strings.HasSuffix(got, " --refuse 169.254.0.0/16 --refuse 198.51.100.0/24 --refuse fe80::/10") {
		t.Errorf("the proxy of two profiles runs %q; want the ranges of both", got)
	}
	file := filepath.Join(home, "remote", "units", "acme", "echo-remote", "compose.yaml")
	text, err := os.ReadFile(file)
	if err == nil {
		err = os.WriteFile(file, []byte(strings.Replace(string(text), "networks: [unit, routed]", "networks: [unit, routed, host]", 1)), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := start(t, l, home, nil); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "is not what install renders") {
		t.Errorf("Start of an edited fragment: %v; want it refused", err)
	}
}

// A range of dialer-guarded in the IPv4-mapped form is refused, as that row refuses it: it
// would match nothing.
func TestAMappedRangeIsRefused(t *testing.T) {
	b, l, home := networkSite(t, pointerOf)
	b.full["dev"] = []launch.Row{echoRow(true, map[string]any{"url": "https://metrics.example"}),
		{ID: "dialer", Plugin: "aiops/dialer-guarded", Enabled: true, Config: map[string]any{"refuse": []any{"::ffff:198.51.100.0/120"}}}}
	if _, err := start(t, l, home, nil); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "IPv4 range") {
		t.Errorf("Start: %v; want the range refused", err)
	}
}

// A config: entry that the row leaves out is the default of the config schema, which the
// plugin then reads, and nothing where there is none.
func TestANetworkEntryReadsTheDefaultOfTheSchema(t *testing.T) {
	b, l, home := networkSite(t, `capabilities: {network: ["config:/url", "config:/spare"]}
configSchema: {type: object, properties: {url: {type: string, default: "https://default.example"}, spare: {type: string}}}
`)
	b.full["dev"] = []launch.Row{echoRow(false, nil)}
	if _, err := l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil {
		t.Fatal(err)
	}
	if _, got := proxyOf(t, home); got != "egress --listen 0.0.0.0:3128 --allow default.example:443"+proxyTail {
		t.Errorf("the proxy runs %q; want the default admitted", got)
	}
}

// Verify starts the unit of its throwaway home with the hosts that the manifest itself
// lists, from the image that the home names, and reads no row of the home; smoke runs the
// allow-list from the released image, with the row that it enables.
func TestVerifyAndSmokeWithNetworkEntries(t *testing.T) {
	t.Parallel()
	const fragment = "remote/units/acme/echo-remote/compose.yaml"
	b := newRunBox()
	l, p, home, _ := verifySite(t, b)
	spec, _ := p.publish(t, networkPlugin(pointerOf), true)
	if v, steps, err := verifyOf(t, l, home, spec); err != nil || !v.Passed {
		t.Fatalf("Verify = %q, %v", steps, err)
	}
	if image, got := proxyIn(t, b.homes[fragment]); image != siteImage || got != proxyHead+proxyTail {
		t.Errorf("the proxy of verify runs %q from %q", got, image)
	}

	s := newRunBox()
	s.unitBox.rows = []launch.Row{echoRow(true, map[string]any{"url": "https://metrics.example"})}
	reg := ocitest.New(t, ocitest.Options{})
	repo, image, against := smokeRelease(t, reg)

	_, _, err := smokeOf(t, Library{Box: s, LockWait: time.Second}, pluginDir(t, networkPlugin(pointerOf)), repo, against)
	if from, got := proxyIn(t, s.homes[fragment]); err != nil || from != image || got != proxyHead+" --allow metrics.example:443"+proxyTail {
		t.Errorf("Smoke: %v; its proxy runs %q from %q", err, got, from)
	}
}
