// SPDX-License-Identifier: Apache-2.0

package render

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	tokensdef "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

var update = flag.Bool("update", false, "write the golden files")

// Two public keys of P-256 that nobody holds the private half of: made once and dropped.
const (
	edgeKeys  = `{"keys":[{"kty":"EC","crv":"P-256","kid":"edge-1","x":"rjTyop3ZDOXcfzks7SOC_UbeMG-mjKlD5VVt8Nj5Ttc","y":"r0EUgDaAbZ8uShi27sg4A1bC_C4JRC8gpG3iFGWqjqc"}]}`
	adminKeys = `{"keys":[{"kty":"EC","crv":"P-256","kid":"admin-1","x":"vIKeXLBZQhS4J-YsYleM-pCQ7BVKRmVSJ5yYJZazkN4","y":"GGcdA_1W8Y4XnM9wj3LEzLIx_E6_eU7vP9YmvrtiyAo"}]}`
)

func sample() Input {
	return Input{
		Routes: Table(), JWKS: []byte(edgeKeys), AdminJWKS: []byte(adminKeys),
		Issuer: "https://edge.example.net", AdminIssuer: "https://admin.example.net",
		Denylist: []string{"service-token-2", "service-token-1"},
		Upstreams: map[string]string{"metrics-store": "metrics-store:9009", "metrics-store.query": "metrics-query:9009", "logs-store": "logs-store:3100",
			"traces-store": "traces-store:3200", "traces-store.distributor": "traces-store:4318", "profiles-store": "profiles-store:4040", "kernel-edge": "kernel:8082"},
		EdgeAuthority: "/etc/gateway-tls/edge-ca.pem",
		Listeners:     Listeners{Public: "0.0.0.0:8443", Internal: "0.0.0.0:8444", Cert: "/etc/gateway-tls/tls.crt", Key: "/etc/gateway-tls/tls.key", ProxyProtocol: true},
		CacheSize:     250000, AuthRate: 500, Dir: "/etc/gateway", Node: "gateway", Admin: 9901, Release: "0.2.0",
	}
}

func render(t *testing.T, in Input) Files {
	t.Helper()
	f, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The golden listener holds the first route of each kind, which is how every route of that kind
// is written, and the golden table every route. TestGatewaySuite runs the shipped table.
func TestGoldens(t *testing.T) {
	var table bytes.Buffer
	in, seen := sample(), map[Kind]bool{}
	in.Routes = nil
	for _, r := range Table() {
		fmt.Fprintf(&table, "%s %s %s to %s scope=%s max=%d flood=%t\n", r.Group, strings.Join(r.Methods, ","), r.Path, r.Upstream, r.Scope, r.MaxBody, r.Flood)
		if !seen[r.Kind] {
			seen[r.Kind] = true
			in.Routes = append(in.Routes, r)
		}
	}
	f := render(t, in)
	routes, err := json.Marshal(strings.Split(strings.TrimSpace(table.String()), "\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]byte{BootstrapFile: f.Bootstrap, ListenerFile: f.Listener, ClusterFile: f.Cluster, "routes.json": routes} {
		var b bytes.Buffer
		if err := json.Indent(&b, got, "", " "); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join("testdata", name+".golden")
		if *update {
			if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b.Bytes(), want) {
			t.Errorf("%s differs from its golden file; go test -update writes it", name)
		}
	}
}

// The Read routes are the list of ADR-053, path by path with their methods. The record owns the
// list, so a path is written there first.
func TestTheReadRoutesAreTheListOfADR053(t *testing.T) {
	record, err := os.ReadFile("../../../../docs/adr/ADR-053-read-tools-and-routes.md")
	if err != nil {
		t.Fatal(err)
	}
	var want, got []string
	for _, row := range regexp.MustCompile("(?m)^ *\\| `(/[^`]+)` \\| (GET, POST|GET|POST) \\|").FindAllStringSubmatch(string(record), -1) {
		want = append(want, row[1]+" "+row[2])
	}
	for _, r := range Table() {
		if r.Kind == Read {
			got = append(got, r.Path+" "+strings.Join(r.Methods, ", "))
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("the renderer routes\n%s\nand ADR-053 lists\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The version names the listener and the clusters by their content, whatever the order of the
// snapshot, and every change that the proxy must learn of changes it.
func TestTheVersionNamesTheContent(t *testing.T) {
	first := render(t, sample())
	same := sample()
	same.Denylist = []string{"service-token-1", "service-token-2", "service-token-1"}
	if got := render(t, same); got.Version != first.Version || !bytes.Equal(got.Listener, first.Listener) {
		t.Error("the order of the denylist changes the render")
	}
	if !slices.Equal(same.Denylist, []string{"service-token-1", "service-token-2", "service-token-1"}) {
		t.Errorf("Render changed the denylist of its caller to %q", same.Denylist)
	}
	if !bytes.Contains(first.Listener, []byte(`"direct_response":{"body":{"inline_string":"`+first.Version+`"},"status":200}`)) {
		t.Error("/ready does not answer with the version")
	}
	for name, change := range map[string]func(*Input){
		"a key":            func(in *Input) { in.JWKS = conformance.JWKS(conformance.NewSigner(t, "edge-2")) },
		"an admin key":     func(in *Input) { in.AdminJWKS = conformance.JWKS(conformance.NewSigner(t, "admin-2")) },
		"a revoked token":  func(in *Input) { in.Denylist = append(in.Denylist, "service-token-3") },
		"a route":          func(in *Input) { in.Routes = in.Routes[1:] },
		"an upstream":      func(in *Input) { in.Upstreams["kernel-edge"] = "kernel:8083" },
		"the authority":    func(in *Input) { in.EdgeAuthority = "/etc/gateway-tls/next-ca.pem" },
		"the cache":        func(in *Input) { in.CacheSize++ },
		"the certificates": func(in *Input) { in.Listeners.Cert = "/etc/gateway-tls/next.crt" },
		"the release":      func(in *Input) { in.Release = "0.2.1" },
	} {
		in := sample()
		change(&in)
		got := render(t, in)
		if got.Version == first.Version {
			t.Errorf("%s keeps the version", name)
		}
		if !bytes.Equal(got.Bootstrap, first.Bootstrap) {
			t.Errorf("%s changes the bootstrap, which the proxy reads at its start only", name)
		}
	}
}

func TestTheListenerFileHasABound(t *testing.T) {
	in, revoked := sample(), 0
	for size := 0; size <= WarnListener; { // the first render over the half
		revoked += 500
		in.Denylist = append(in.Denylist, tokens(revoked-500, revoked)...)
		f := render(t, in)
		if size = len(f.Listener); (f.Warning != "") != (size > WarnListener) {
			t.Fatalf("%d bytes with the warning %q", size, f.Warning)
		}
	}
	if revoked < 2500 {
		t.Errorf("the warning comes with %d revoked tokens", revoked)
	}
	in.Denylist = tokens(0, tokensdef.MaxDenied) // what auth lets be revoked, with room for keys and routes
	if f := render(t, in); len(f.Listener) > MaxListener-MaxListener/20 {
		t.Errorf("with %d revoked tokens the file has %d bytes of %d", tokensdef.MaxDenied, len(f.Listener), MaxListener)
	}
	in.Denylist = append(in.Denylist, tokens(tokensdef.MaxDenied, 4*revoked)...)
	if f, err := Render(in); err == nil || !strings.Contains(err.Error(), "over the bound") || f.Listener != nil {
		t.Errorf("Render of %d revoked tokens = %d bytes, %v", 4*revoked, len(f.Listener), err)
	}
}

func tokens(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("0190a3f2-0000-7000-8000-%012d", i))
	}
	return out
}

func TestRenderRefuses(t *testing.T) {
	point := func(j string) string { return strings.NewReplacer(`"x":"`, `"x":"A`).Replace(j) }
	for name, change := range map[string]func(*Input){
		"no issuer":                     func(in *Input) { in.Issuer = "" },
		"one issuer for both listeners": func(in *Input) { in.AdminIssuer = in.Issuer },
		"one key for both issuers":      func(in *Input) { in.AdminJWKS = []byte(strings.Replace(edgeKeys, "edge-1", "admin-1", 1)) },
		"no key set":                    func(in *Input) { in.JWKS = nil },
		"an empty key set":              func(in *Input) { in.JWKS = []byte(`{"keys":[]}`) },
		"an empty admin key set":        func(in *Input) { in.AdminJWKS = []byte(`{"keys":[]}`) },
		"a private key":                 func(in *Input) { in.JWKS = []byte(strings.Replace(edgeKeys, `"kid"`, `"d":"AAAA","kid"`, 1)) },
		"a key with no id":              func(in *Input) { in.JWKS = []byte(strings.Replace(edgeKeys, "edge-1", "", 1)) },
		"a symmetric key":               func(in *Input) { in.JWKS = []byte(`{"keys":[{"kty":"oct","kid":"a","k":"AAAA"}]}`) },
		"a key of another algorithm":    func(in *Input) { in.JWKS = []byte(strings.Replace(edgeKeys, `"kid"`, `"alg":"HS256","kid"`, 1)) },
		"a point that is off the curve": func(in *Input) { in.JWKS = []byte(point(edgeKeys)) },
		"two keys of one id":            func(in *Input) { s := conformance.NewSigner(t, "k"); in.JWKS = conformance.JWKS(s, s) },
		"an empty jti":                  func(in *Input) { in.Denylist = []string{""} },
		"no authority for the kernel":   func(in *Input) { in.EdgeAuthority = "" },
		"no certificate":                func(in *Input) { in.Listeners.Cert = "" },
		"a listener on a name":          func(in *Input) { in.Listeners.Public = "gateway:8443" },
		"a listener on no port":         func(in *Input) { in.Listeners.Internal = "0.0.0.0" },
		"no cache":                      func(in *Input) { in.CacheSize = 0 },
		"no flood guard":                func(in *Input) { in.AuthRate = 0 },
		"a relative directory":          func(in *Input) { in.Dir = "gateway" },
		"no route":                      func(in *Input) { in.Routes = nil },
		"an upstream with no address":   func(in *Input) { delete(in.Upstreams, "kernel-edge") },
		"an upstream with no port":      func(in *Input) { in.Upstreams["kernel-edge"] = "kernel" },
		"a route with no scope":         func(in *Input) { in.Routes[0].Scope = "" },
		"an open route of another kind": func(in *Input) { in.Routes = []Route{{Kind: Auth, Path: "/x", Scope: "fleet", Upstream: Edge}} },
		"an admin route on the public": func(in *Input) {
			in.Routes = []Route{{Kind: Read, Path: "/admin/metrics/x", Scope: "admin", Upstream: Edge}}
		},
		"a write route with no limit":     func(in *Input) { in.Routes[0].MaxBody = 0 },
		"a write route with a wildcard":   func(in *Input) { in.Routes[0].Path = "/api/*" },
		"a route that is in it twice":     func(in *Input) { in.Routes = append(in.Routes, in.Routes[0]) },
		"a path that is no absolute path": func(in *Input) { in.Routes[0].Path = "api" },
	} {
		in := sample()
		in.Routes = slices.Clone(in.Routes)
		change(&in)
		if f, err := Render(in); err == nil || f.Version != "" {
			t.Errorf("Render with %s = %q, %v; want an error", name, f.Version, err)
		}
	}
}

// The page stands at / of the public listener alone, and every path that no route has keeps its 404.
func TestThePageAtTheRoot(t *testing.T) {
	routes := func(in Input) (public, internal []map[string]any) {
		var file struct {
			Resources []struct {
				Name   string
				Chains []struct {
					Filters []struct {
						Config struct {
							Routes struct {
								Hosts []struct{ Routes []map[string]any } `json:"virtual_hosts"`
							} `json:"route_config"`
						} `json:"typed_config"`
					}
				} `json:"filter_chains"`
			}
		}
		if err := json.Unmarshal(render(t, in).Listener, &file); err != nil {
			t.Fatal(err)
		}
		last := func(i int) []map[string]any {
			c := file.Resources[i].Chains
			return c[len(c)-1].Filters[0].Config.Routes.Hosts[0].Routes
		}
		return last(0), last(1)
	}
	at := func(routes []map[string]any) (page string) {
		for _, r := range routes {
			if m := r["match"].(map[string]any); m["path"] == "/" {
				page = fmt.Sprint(r["direct_response"], r["response_headers_to_add"])
			}
		}
		if none := fmt.Sprint(routes[len(routes)-1]["match"], routes[len(routes)-1]["direct_response"]); none != "map[prefix:/] map[status:404]" {
			t.Errorf("a path of no route is answered by %s", none)
		}
		return page
	}
	in := sample()
	public, internal := routes(in)
	if page := at(public); !strings.Contains(page, "status:200") || !strings.Contains(page, "text/html") || !strings.Contains(page, "<p>Version 0.2.0</p>") || !strings.Contains(page, "/docs/install/self-host-full.md") {
		t.Errorf("the page is %s", page)
	}
	if page := at(internal); page != "" {
		t.Errorf("the internal listener has the page %s", page)
	}
	for release, want := range map[string]string{"": "", "<b>": "<p>Version &lt;b&gt;</p>"} {
		in.Release = release
		public, _ = routes(in)
		if page := at(public); !strings.Contains(page, want) || strings.Contains(page, "Version") != (want != "") {
			t.Errorf("with the release %q the page is %s", release, page)
		}
	}
}

// What a key set holds beside the fields of a public key is not written to the proxy.
func TestOnlyThePublicFieldsOfAKeyAreRendered(t *testing.T) {
	in := sample()
	in.JWKS = []byte(strings.Replace(edgeKeys, `"kid"`, `"note":"private-note","kid"`, 1))
	if bytes.Contains(render(t, in).Listener, []byte("private-note")) {
		t.Error("the listener file holds a field that is no part of a public key")
	}
}

// The hop to kernel-edge is checked, and those to the stores are plain (02 §3). An address is
// checked as an address, which no handshake asks for by name.
func TestOnlyTheHopToTheKernelIsTLS(t *testing.T) {
	for addr, want := range map[string]string{
		"kernel:8082":     `"match_typed_subject_alt_names":[{"matcher":{"exact":"kernel"},"san_type":"DNS"}],"trusted_ca":{"filename":"/etc/gateway-tls/edge-ca.pem"}}},"max_session_keys":0,"sni":"kernel"}`,
		"[2001:DB8::1]:1": `"match_typed_subject_alt_names":[{"matcher":{"exact":"2001:db8::1"},"san_type":"IP_ADDRESS"}],"trusted_ca":{"filename":"/etc/gateway-tls/edge-ca.pem"}}},"max_session_keys":0}}`,
	} {
		in := sample()
		in.Upstreams[Edge] = addr
		var file struct{ Resources []map[string]json.RawMessage }
		if err := json.Unmarshal(render(t, in).Cluster, &file); err != nil {
			t.Fatal(err)
		}
		for _, c := range file.Resources {
			name, socket := strings.Trim(string(c["name"]), `"`), string(c["transport_socket"])
			if name == Edge && !strings.Contains(socket, want) || name != Edge && socket != "" {
				t.Errorf("%s at %s has the transport socket %q", name, addr, socket)
			}
		}
	}
}

// The dev compose file starts the proxy with Args, on the directory that it mounts there.
func TestTheComposeFileStartsTheProxyWithArgs(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "deploy", "compose", "dev.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// The one line of the file that names the bootstrap file: a flow list of plain words.
	_, line, _ := strings.Cut(string(data), "\n    command: [-c, /etc/gateway/")
	line, _, _ = strings.Cut(line, "]\n")
	got := append([]string{"-c"}, strings.Split(strings.ReplaceAll("/etc/gateway/"+line, `"`, ""), ", ")...)
	if want := Args("/etc/gateway"); !slices.Equal(got, want) {
		t.Errorf("the command of the gateway is %q, want %q", got, want)
	}
	if !strings.Contains(string(data), "- ${AIOPS_STATE}/gateway:/etc/gateway:ro\n") {
		t.Error("the gateway does not mount /etc/gateway")
	}
}
