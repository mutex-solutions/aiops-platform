// SPDX-License-Identifier: Apache-2.0

// Package render writes the configuration of the tenant gateway proxy, Envoy, from the route
// table, the signing keys and the denylist (04-c3-agent-fleet-gateway.md §3.2 gwr and §4). It
// is pure: the same input gives the same bytes. The output is JSON, which the proxy reads from
// a path config source, so no YAML writer and no module of the proxy's API is linked.
package render

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"math"
	"net"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The names of the files under Input.Dir. The proxy reads the first at its start and the
// other two again on each atomic replace.
const (
	BootstrapFile = "bootstrap.json"
	SecretFile    = "sds.json" // the source of the certificate, which names files and holds no secret
	ListenerFile  = "lds.json"
	ClusterFile   = "cds.json"
)

// The size of a ConfigMap bounds the listener file. A key rotation needs the same file, so
// the warning comes at half of it.
const (
	MaxListener  = 1 << 20
	WarnListener = MaxListener / 2
)

// Drain is how long a connection of a replaced listener lives, and the longest answer that a
// route waits for, so a replace cuts no answer. A connection that is idle through a replace
// checks its next request against the old keys and is then closed: the margin between
// published_at and not_before of a key must be no less than Drain.
const Drain = 300 // seconds

// Args returns the arguments that the proxy starts with. A connection closes after its first
// answer on a replaced listener instead of at some point of the drain, and a field that the
// proxy does not know is refused with its file instead of dropped with a warning.
func Args(dir string) []string {
	return []string{"-c", path.Join(dir, BootstrapFile), "--drain-strategy", "immediate", "--drain-time-s", strconv.Itoa(Drain),
		"--reject-unknown-dynamic-fields"}
}

// Input is the snapshot that Render reads.
type Input struct {
	Routes []Route
	// JWKS is the key set of Issuer: next, current and previous. AdminJWKS is that of
	// AdminIssuer, whose tokens are taken on the internal listener only. The two share no
	// key, so nobody who holds an agent key signs an admin token (00-decisions.md §5.4).
	JWKS, AdminJWKS     []byte
	Issuer, AdminIssuer string
	// Denylist holds the jti of each revoked token.
	Denylist []string
	// Upstreams maps a component of the table to its host:port. The part before the dot
	// serves each component that has no entry of its own, as in a store of one process.
	Upstreams map[string]string
	// EdgeAuthority is the file, as the proxy sees it, of the authorities that may have signed
	// the certificate of Edge, which names the host of its address. The proxy reads it again
	// with each new listener file. It reads the certificate of a listener again once a chain of
	// that listener changes: for the public one, with a new JWKS or denylist.
	EdgeAuthority string
	Listeners     Listeners
	// CacheSize is how many verified tokens a replica remembers: five for each host agent and
	// four for each collector pod (04-c3-agent-fleet-gateway.md §2.2).
	CacheSize int
	// AuthRate is how many requests a second a replica lets through to each route behind the
	// flood guard.
	AuthRate int
	// Dir is where the proxy finds the files, and Node its id. Admin is the port of its admin
	// interface on the loopback address; 0 is none.
	Dir, Node string
	Admin     int
	// MaxConnections is how many connections of clients a replica holds at once; 0 is no limit.
	MaxConnections int
	// Release is the version that the page at / names, empty where nobody knows it.
	Release string
}

// Listeners says where the proxy listens.
type Listeners struct {
	// Public and Internal are host:port, the host an address.
	Public, Internal string
	// Cert and Key are the files of the certificate of both listeners, as the proxy sees them.
	Cert, Key string
	// Watch has the proxy read Cert and Key again when their directory changes, for a site whose
	// certificate somebody renews without telling (ADR-068 decision 19). It then needs SecretFile.
	Watch bool
	// ProxyProtocol is set when the load balancer sends the PROXY protocol. The listener then
	// refuses a connection without it.
	ProxyProtocol bool
}

// Files is one render.
type Files struct {
	Bootstrap, Listener, Cluster []byte
	Secret                       []byte // where Listeners.Watch is set
	// Version names the listener and the cluster file by their content. The internal listener
	// answers /ready with it.
	Version string
	// Warning says that the listener file passed half of its bound; empty when it did not.
	Warning string
}

type obj = map[string]any
type list = []any

const (
	jwtFilter   = "envoy.filters.http.jwt_authn"
	denyFilter  = "gateway.deny"
	scopeFilter = "gateway.scope"
	floodFilter = "gateway.flood"

	typeURL     = "type.googleapis.com/envoy."
	jwtType     = typeURL + "extensions.filters.http.jwt_authn.v3."
	rbacType    = typeURL + "extensions.filters.http.rbac.v3."
	tlsSocket   = "envoy.transport_sockets.tls"
	watchedPair = "listeners" // the name of the certificate that the proxy watches
	tlsType     = typeURL + "extensions.transport_sockets.tls.v3."
	floodType   = typeURL + "extensions.filters.http.local_ratelimit.v3.LocalRateLimit"
	tenant      = "X-Scope-OrgID"
	payload     = "jwt_payload"
	retryAfter  = "30" // of a mapped 401 or 403, seconds
	windowBytes = 64 << 10
)

// Render returns the files of in.
func Render(in Input) (Files, error) {
	if err := check(&in); err != nil {
		return Files{}, fmt.Errorf("gateway render: %w", err)
	}
	agents, err := keySet(in.JWKS)
	if err != nil {
		return Files{}, fmt.Errorf("gateway render: the key set of %s: %w", in.Issuer, err)
	}
	admins, err := keySet(in.AdminJWKS)
	if err != nil {
		return Files{}, fmt.Errorf("gateway render: the key set of %s: %w", in.AdminIssuer, err)
	}
	for _, k := range admins {
		if slices.ContainsFunc(agents, func(a jwk) bool { return a.X == k.X && a.Y == k.Y }) {
			return Files{}, fmt.Errorf("gateway render: the key %s signs for both issuers", k.Kid)
		}
	}
	// The version is in the bytes that it names, so it is taken over the listeners without it.
	bare, err := encode(listeners(in, agents, admins, ""))
	if err != nil {
		return Files{}, err
	}
	sum := sha256.Sum256(bare)
	clusters, err := encode(obj{"resources": clusters(in, hex.EncodeToString(sum[:]))})
	if err != nil {
		return Files{}, err
	}
	sum = sha256.Sum256(slices.Concat(bare, []byte{0}, clusters))
	out := Files{Cluster: clusters, Version: hex.EncodeToString(sum[:])}
	if out.Listener, err = encode(listeners(in, agents, admins, out.Version)); err != nil {
		return Files{}, err
	}
	if out.Bootstrap, err = encode(bootstrap(in)); err != nil {
		return Files{}, err
	}
	if in.Listeners.Watch {
		if out.Secret, err = encode(obj{"resources": list{obj{"@type": tlsType + "Secret", "name": watchedPair, "tls_certificate": obj{
			"certificate_chain": obj{"filename": in.Listeners.Cert}, "private_key": obj{"filename": in.Listeners.Key},
			"watched_directory": obj{"path": path.Dir(in.Listeners.Cert)}}}}}); err != nil {
			return Files{}, err
		}
	}
	switch n := len(out.Listener); {
	case n > MaxListener:
		return Files{}, fmt.Errorf("gateway render: the listener file has %d bytes, over the bound of %d; %d tokens are revoked", n, MaxListener, len(in.Denylist))
	case n > WarnListener:
		out.Warning = fmt.Sprintf("the listener file has %d bytes, over half of its bound of %d", n, MaxListener)
	}
	return out, nil
}

func encode(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	return append(b, '\n'), err
}

// Check returns why Render refuses in for what is no part of a snapshot: all but its key sets
// and the length of its denylist.
func Check(in Input) error { return check(&in) }

// check refuses what the proxy would refuse or, worse, take as an open door.
func check(in *Input) error {
	switch {
	case in.Issuer == "" || in.AdminIssuer == "" || in.Issuer == in.AdminIssuer:
		return errors.New("two different issuers are needed")
	case in.Listeners.Cert == "" || in.Listeners.Key == "":
		return errors.New("the listeners need a certificate and its key")
	case in.CacheSize < 1 || in.CacheSize > math.MaxUint32:
		return fmt.Errorf("a cache of %d tokens", in.CacheSize)
	case in.AuthRate < 1 || in.AuthRate > math.MaxUint32:
		return fmt.Errorf("a flood guard of %d requests a second", in.AuthRate)
	case !path.IsAbs(in.Dir) || in.Node == "":
		return errors.New("an absolute directory and a node id are needed")
	case in.Listeners.Watch && path.Dir(in.Listeners.Cert) != path.Dir(in.Listeners.Key):
		return errors.New("a certificate that is watched is in one directory with its key")
	case in.MaxConnections < 0 || in.MaxConnections > math.MaxUint32:
		return fmt.Errorf("%d connections at once", in.MaxConnections)
	case in.Admin < 0 || in.Admin > math.MaxUint16:
		return fmt.Errorf("an admin port %d", in.Admin)
	case len(in.Routes) == 0:
		return errors.New("no route")
	}
	for _, a := range []string{in.Listeners.Public, in.Listeners.Internal} {
		if host, _, err := split(a); err != nil {
			return err
		} else if net.ParseIP(host) == nil {
			return fmt.Errorf("a listener on %q, which is no address", a)
		}
	}
	in.Denylist = slices.Compact(slices.Sorted(slices.Values(in.Denylist)))
	if slices.Contains(in.Denylist, "") {
		return errors.New("an empty jti is revoked")
	}
	seen := map[string]bool{}
	for _, r := range in.Routes {
		where := fmt.Sprintf("the route %s", r.Path)
		if (r.Scope == "") != (r.Kind == Auth) {
			return fmt.Errorf("%s has the scope %q", where, r.Scope)
		}
		if !strings.HasPrefix(r.Path, "/") || strings.HasPrefix(r.Path, "/admin/") != (r.Kind == Admin) || r.Kind < Read || r.Kind > Admin {
			return fmt.Errorf("%s is no path of its kind", where)
		}
		if r.Kind == Write && (r.MaxBody <= 0 || strings.Contains(r.Path, "*")) || r.MaxBody < 0 {
			return fmt.Errorf("%s needs one path and a limit, and has %d", where, r.MaxBody)
		}
		addr, ok := upstream(*in, r.Upstream)
		if !ok {
			return fmt.Errorf("%s needs the address of %s", where, r.Upstream)
		}
		if _, _, err := split(addr); err != nil {
			return fmt.Errorf("%s: %w", r.Upstream, err)
		}
		if r.Upstream == Edge && in.EdgeAuthority == "" {
			return fmt.Errorf("%s needs the authority of %s", where, Edge)
		}
		id := r.Path + " " + strings.Join(r.Methods, " ")
		if seen[id] {
			return fmt.Errorf("%s is in the table twice", where)
		}
		seen[id] = true
	}
	return nil
}

func split(addr string) (string, int, error) {
	host, port, err := net.SplitHostPort(addr)
	n, perr := strconv.ParseUint(port, 10, 16)
	if err != nil || perr != nil || host == "" || n == 0 {
		return "", 0, fmt.Errorf("%q is no host:port", addr)
	}
	return host, int(n), nil
}

func upstream(in Input, component string) (string, bool) {
	if a, ok := in.Upstreams[component]; ok {
		return a, true
	}
	store, _, _ := strings.Cut(component, ".")
	a, ok := in.Upstreams[store]
	return a, ok
}

// jwk is the public half of a signing key: the fields that are rendered, whatever else the
// set holds.
type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// keySet reads a JWKS of ES256 keys, in its order, and refuses one that holds a private key.
func keySet(raw []byte) ([]jwk, error) {
	var set struct {
		Keys []struct {
			jwk
			D string `json:"d"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	if len(set.Keys) == 0 {
		return nil, errors.New("it holds no key")
	}
	var out []jwk
	for _, k := range set.Keys {
		switch {
		case k.D != "":
			return nil, fmt.Errorf("the key %q is private", k.Kid)
		case k.Kid == "" || slices.ContainsFunc(out, func(o jwk) bool { return o.Kid == k.Kid }):
			return nil, fmt.Errorf("the key id %q is empty or repeated", k.Kid)
		case k.Kty != "EC" || k.Crv != "P-256" || k.Alg != "" && k.Alg != "ES256" || k.Use != "" && k.Use != "sig":
			return nil, fmt.Errorf("the key %q is no ES256 signing key", k.Kid)
		}
		x, xerr := base64.RawURLEncoding.DecodeString(k.X)
		y, yerr := base64.RawURLEncoding.DecodeString(k.Y)
		if xerr != nil || yerr != nil || len(x) != 32 || len(y) != 32 {
			return nil, fmt.Errorf("the key %q has no point", k.Kid)
		}
		if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x, y)); err != nil {
			return nil, fmt.Errorf("the key %q: %w", k.Kid, err)
		}
		k.Alg, k.Use = "ES256", "sig"
		out = append(out, k.jwk)
	}
	return out, nil
}

// source has the proxy read file of the directory, and again when it is replaced there.
func source(in Input, file string) obj {
	return obj{"resource_api_version": "V3", "path_config_source": obj{
		"path": path.Join(in.Dir, file), "watched_directory": obj{"path": in.Dir}}}
}

func bootstrap(in Input) obj {
	out := obj{
		"node":              obj{"id": in.Node, "cluster": "gateway"},
		"dynamic_resources": obj{"lds_config": source(in, ListenerFile), "cds_config": source(in, ClusterFile)},
	}
	if in.MaxConnections != 0 {
		out["overload_manager"] = obj{"resource_monitors": list{obj{"name": "envoy.resource_monitors.global_downstream_max_connections", "typed_config": obj{
			"@type": typeURL + "extensions.resource_monitors.downstream_connections.v3.DownstreamConnectionsConfig", "max_active_downstream_connections": in.MaxConnections}}}}
	}
	if in.Admin != 0 {
		out["admin"] = obj{"address": address("127.0.0.1", in.Admin)}
	}
	return out
}

func address(host string, port int) obj {
	return obj{"socket_address": obj{"address": host, "port_value": port}}
}

func listenOn(addr string) obj {
	host, port, _ := split(addr) // check read it
	return address(host, port)
}

// clusters returns the cluster file for the listener file whose content listeners names.
func clusters(in Input, listeners string) list {
	used := map[string]bool{}
	for _, r := range in.Routes {
		used[r.Upstream] = true
	}
	var out list
	for _, name := range slices.Sorted(maps.Keys(used)) {
		addr, _ := upstream(in, name)
		cluster := obj{
			"@type": typeURL + "config.cluster.v3.Cluster", "name": name, "type": "STRICT_DNS", "connect_timeout": "5s",
			"per_connection_buffer_limit_bytes": windowBytes,
			"load_assignment": obj{"cluster_name": name, "endpoints": list{obj{
				"lb_endpoints": list{obj{"endpoint": obj{"address": listenOn(addr)}}}}}},
		}
		if name == Edge {
			cluster["transport_socket"] = edgeTLS(in, addr)
			// The proxy opens the file of the authority when the cluster changes, so it changes
			// with the listener file (ADR-068 decision 19).
			cluster["metadata"] = obj{"filter_metadata": obj{"gateway": obj{"listeners": listeners}}}
		}
		out = append(out, cluster)
	}
	return out
}

// edgeTLS is the hop to Edge at addr, which carries client secrets and bootstrap tokens: the
// proxy sends nothing to a peer whose certificate is not of the authority, has ended or names
// another host (ADR-068 decision 18). The hops to the stores stay plain HTTP (02 §3).
func edgeTLS(in Input, addr string) obj {
	host, _, _ := split(addr) // check read it
	// With no session to resume, each connection shows the certificate again.
	kind, config := "DNS", obj{"@type": tlsType + "UpstreamTlsContext", "max_session_keys": 0}
	if ip := net.ParseIP(host); ip != nil {
		kind, host = "IP_ADDRESS", ip.String()
	} else {
		config["sni"] = host
	}
	config["common_tls_context"] = obj{
		"alpn_protocols": list{"http/1.1"},
		// A client of the proxy ends at 1.2 where nothing says more.
		"tls_params": obj{"tls_minimum_protocol_version": "TLSv1_2", "tls_maximum_protocol_version": "TLSv1_3"},
		"validation_context": obj{"trusted_ca": obj{"filename": in.EdgeAuthority},
			"match_typed_subject_alt_names": list{obj{"san_type": kind, "matcher": obj{"exact": host}}}},
	}
	return obj{"name": tlsSocket, "typed_config": config}
}

// listeners returns the listener file. The proxy takes each listener of the file by itself: it
// would keep the old public listener beside a new internal one that reports the version, and a
// key would sign that the public one does not know. The internal listener therefore holds the
// public filters too, on a chain that no connection matches, so the proxy takes or refuses the
// two together. That copy leaves out the denylist, whose ids check read, and names the
// authority of Edge, so a version is out only where the cluster file can be taken as well. The
// proxy keeps a chain whose bytes stay and opens none of its files, so the copy has the version
// in its name.
// The names never change: the proxy drops a listener that a file does not name, even when it
// refuses the rest of the file.
func listeners(in Input, agents, admins []jwk, version string) obj {
	var public, internal []Route
	for _, r := range in.Routes {
		if r.Kind == Admin {
			internal = append(internal, r)
		} else {
			public = append(public, r)
		}
	}
	chain := func(in Input, authority string) obj {
		return obj{"transport_socket": listenTLS(in, authority), "filters": list{manager(in, "public",
			obj{"agent": provider(in, in.Issuer, agents, false), "agent-fleet": provider(in, in.Issuer, agents, true)},
			"agent", public, front(in.Release))}}
	}
	pub := listener("public", in.Listeners.Public, chain(in, ""))
	if in.Listeners.ProxyProtocol {
		pub["listener_filters"] = list{obj{"name": "envoy.filters.listener.proxy_protocol", "typed_config": obj{
			"@type": typeURL + "extensions.filters.listener.proxy_protocol.v3.ProxyProtocol"}}}
	}
	ready := obj{
		"name": "ready", "match": obj{"path": "/ready"},
		"direct_response":         obj{"status": 200, "body": obj{"inline_string": version}},
		"typed_per_filter_config": open(),
	}
	bare := in
	bare.Denylist = nil
	twin := chain(bare, in.EdgeAuthority)
	twin["name"], twin["filter_chain_match"] = "public-twin "+version, obj{"source_prefix_ranges": list{obj{"address_prefix": "255.255.255.255", "prefix_len": 32}}}
	ilst := listener("internal", in.Listeners.Internal, twin,
		obj{"transport_socket": listenTLS(in, ""), "filters": list{manager(in, "internal", obj{"admin": provider(in, in.AdminIssuer, admins, false)}, "admin", internal, ready)}})
	return obj{"version_info": version, "resources": list{pub, ilst}}
}

// listenTLS is the certificate of both listeners. It names an authority, where that is not
// empty, so that the proxy reads that file too: the chain that has it meets no client.
func listenTLS(in Input, authority string) obj {
	config := obj{"@type": tlsType + "DownstreamTlsContext"}
	common := obj{
		"alpn_protocols": list{"h2", "http/1.1"},
		"tls_params":     obj{"tls_minimum_protocol_version": "TLSv1_2"},
	}
	if in.Listeners.Watch {
		common["tls_certificate_sds_secret_configs"] = list{obj{"name": watchedPair, "sds_config": source(in, SecretFile)}}
	} else {
		common["tls_certificates"] = list{obj{"certificate_chain": obj{"filename": in.Listeners.Cert}, "private_key": obj{"filename": in.Listeners.Key}}}
	}
	if authority != "" {
		common["validation_context"], config["require_client_certificate"] = obj{"trusted_ca": obj{"filename": authority}}, true
	}
	config["common_tls_context"] = common
	return obj{"name": tlsSocket, "typed_config": config}
}

func listener(name, addr string, chains ...any) obj {
	return obj{
		"@type": typeURL + "config.listener.v3.Listener", "name": name, "address": listenOn(addr),
		// Of a body, no more than this waits in the proxy for each connection and stream.
		"per_connection_buffer_limit_bytes": windowBytes,
		"filter_chains":                     chains,
	}
}

func provider(in Input, issuer string, keys []jwk, forward bool) obj {
	set, _ := json.Marshal(obj{"keys": keys}) // strings alone
	return obj{
		"issuer": issuer, "audiences": list{"gateway"}, "local_jwks": obj{"inline_string": string(set)},
		"require_expiration": true,
		// Not from the query string, which the default takes too.
		"from_headers":     list{obj{"name": "Authorization", "value_prefix": "Bearer "}},
		"forward":          forward,
		"claim_to_headers": list{obj{"header_name": tenant, "claim_name": "orgid"}},
		// The scope claim is a string with blanks (RFC 9068); the filters below read a list.
		"payload_in_metadata":           payload,
		"normalize_payload_in_metadata": obj{"space_delimited_claims": list{"scope"}},
		"jwt_cache_config":              obj{"jwt_cache_size": in.CacheSize},
	}
}

// manager returns the HTTP filters of a listener with its routes, after first, which may be nil.
func manager(in Input, name string, providers obj, fallback string, routes []Route, first any) obj {
	var entries list
	if first != nil {
		entries = append(entries, first)
	}
	requirements := obj{}
	for p := range providers {
		requirements[p] = obj{"provider_name": p}
	}
	for _, r := range routes {
		entries = append(entries, route(in, r)...)
	}
	entries = append(entries, obj{"name": "none", "match": obj{"prefix": "/"}, "direct_response": obj{"status": 404}, "typed_per_filter_config": open()})
	filter := func(name string, config obj) obj { return obj{"name": name, "typed_config": config} }
	filters := list{
		// A route that names no requirement takes the token of the listener, and one that
		// names no scope lets nobody in.
		filter(jwtFilter, obj{"@type": jwtType + "JwtAuthentication", "providers": providers, "requirement_map": requirements,
			"rules": list{obj{"match": obj{"prefix": "/"}, "requires": obj{"provider_name": fallback}}}}),
		filter(denyFilter, denied(in.Denylist)),
		filter(scopeFilter, obj{"@type": rbacType + "RBAC", "rules": obj{"action": "ALLOW", "policies": obj{}}}),
		filter(floodFilter, obj{"@type": floodType, "stat_prefix": name}),
		filter("envoy.filters.http.router", obj{"@type": typeURL + "extensions.filters.http.router.v3.Router", "suppress_envoy_headers": true}),
	}
	config := obj{
		"@type":       typeURL + "extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
		"stat_prefix": name, "http_filters": filters,
		"route_config": obj{"name": name, "virtual_hosts": list{obj{"name": name, "domains": list{"*"}, "routes": entries}}},
		// The address that the proxy saw is the last entry of X-Forwarded-For. No peer is taken
		// for an internal one, whose headers for a retry and a timeout the proxy would obey: with
		// no range that is every private address, so the one range is an address of no peer.
		"use_remote_address": true, "xff_num_trusted_hops": 0,
		"internal_address_config": obj{"unix_sockets": false, "cidr_ranges": list{obj{"address_prefix": "255.255.255.255", "prefix_len": 32}}},
		// The filters and the upstream read one path: dot segments are resolved, and a slash
		// that is written as an escape is refused.
		"normalize_path": true, "merge_slashes": true, "path_with_escaped_slashes_action": "REJECT_REQUEST",
		"request_headers_timeout": "30s",
		"http2_protocol_options":  obj{"max_concurrent_streams": 100, "initial_stream_window_size": windowBytes, "initial_connection_window_size": 1 << 20},
		// Before any filter, so no route and no failure of one lets a client name a tenant.
		"early_header_mutation_extensions": list{obj{"name": "envoy.http.early_header_mutation.header_mutation", "typed_config": obj{
			"@type":     typeURL + "extensions.http.early_header_mutation.header_mutation.v3.HeaderMutation",
			"mutations": list{obj{"remove": tenant}}}}},
		"access_log": list{accessLog()},
	}
	if m := mapper(routes); m != nil {
		config["local_reply_config"] = obj{"mappers": list{m}}
	}
	return obj{"name": "envoy.filters.network.http_connection_manager", "typed_config": config}
}

// accessLog writes what the ingest SLO and its page on refused writes are counted from
// (00-decisions.md §5.5): the group, the class and, in details, whether the gateway refused
// the request. It holds no path and no header, so no query and no token.
func accessLog() obj {
	return obj{"name": "envoy.access_loggers.stdout", "typed_config": obj{
		"@type": typeURL + "extensions.access_loggers.stream.v3.StdoutAccessLog",
		"log_format": obj{"json_format": obj{
			"time": "%START_TIME%", "group": "%ROUTE_NAME%", "method": "%REQ(:METHOD)%", "status": "%RESPONSE_CODE%",
			"details": "%RESPONSE_CODE_DETAILS%", "flags": "%RESPONSE_FLAGS%", "tenant": "%DYNAMIC_METADATA(" + jwtFilter + ":" + payload + ":orgid)%",
			"received": "%BYTES_RECEIVED%", "sent": "%BYTES_SENT%", "duration_ms": "%DURATION%",
		}},
	}}
}

// route returns the entries of r: the 413 entry of a limited route, which holds the token and
// the scope that r holds, and then the one that forwards.
func route(in Input, r Route) list {
	config := open()
	if r.Kind != Auth {
		requirement := map[Kind]string{Fleet: "agent-fleet", Admin: "admin"}[r.Kind]
		config = obj{
			jwtFilter:   obj{"@type": jwtType + "PerRouteConfig", "requirement_name": cmp.Or(requirement, "agent")},
			scopeFilter: obj{"@type": rbacType + "RBACPerRoute", "rbac": obj{"rules": obj{"action": "ALLOW", "policies": obj{r.Scope: allowed(r)}}}},
		}
	}
	if r.Flood {
		all := obj{"default_value": obj{"numerator": 100, "denominator": "HUNDRED"}}
		config[floodFilter] = obj{"@type": floodType, "stat_prefix": "flood",
			"token_bucket":   obj{"max_tokens": in.AuthRate, "tokens_per_fill": in.AuthRate, "fill_interval": "1s"},
			"filter_enabled": all, "filter_enforced": all,
			"response_headers_to_add": list{header("Retry-After", "1")}}
	}
	entry := func(match obj, action string, with obj) obj {
		return obj{"name": r.Group, "match": match, "typed_per_filter_config": config, action: with}
	}
	var out list
	if r.MaxBody > 0 {
		m := matchOf(r)
		m["headers"] = append(m["headers"].(list), obj{"name": "content-length", "range_match": obj{"start": r.MaxBody + 1, "end": int64(math.MaxInt64)}})
		out = append(out, entry(m, "direct_response", obj{"status": 413}))
	}
	forward := obj{"cluster": r.Upstream, "timeout": strconv.Itoa(Drain) + "s"}
	if r.Kind == Admin {
		backend := strings.SplitN(r.Path, "/", 4)[2]
		forward["regex_rewrite"] = obj{"pattern": obj{"regex": "^/admin/" + backend + "/"}, "substitution": "/"}
	}
	return append(out, entry(matchOf(r), "route", forward))
}

// front answers exactly / of the public listener: a person who opens the address of a site sees that it runs
// (ADR-068, the addition of 2026-12-29). The page is one of ours alone, with no script and no data of the
// site, and an interface for people takes its place later.
func front(release string) obj {
	const project = "https://github.com/mutex-solutions/aiops-platform"
	if release != "" {
		release = "<p>Version " + html.EscapeString(release) + "</p>\n"
	}
	page := `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>AIOps Platform</title>
<h1>AIOps Platform</h1>
<p>This is the gateway of a site, and it runs. Agents send their telemetry here, and there is nothing to sign in to.</p>
` + release + `<ul>
<li><a href="` + project + `/blob/main/docs/install/self-host-full.md">Install a site and check it</a></li>
<li><a href="` + project + `#readme">The project and its documents</a></li>
</ul>
</html>
`
	return obj{
		"name": "front", "match": matchOf(Route{Path: "/", Methods: []string{"GET", "HEAD"}}),
		"direct_response":         obj{"status": 200, "body": obj{"inline_string": page}},
		"response_headers_to_add": list{header("Content-Type", "text/html; charset=utf-8")},
		"typed_per_filter_config": open(),
	}
}

// open is the filter config of a route that takes no token.
func open() obj {
	return obj{
		jwtFilter:   obj{"@type": jwtType + "PerRouteConfig", "disabled": true},
		scopeFilter: obj{"@type": rbacType + "RBACPerRoute"},
	}
}

func matchOf(r Route) obj {
	out := obj{"headers": list{}}
	if len(r.Methods) > 0 {
		out["headers"] = list{obj{"name": ":method", "string_match": obj{"safe_regex": obj{"regex": strings.Join(r.Methods, "|")}}}}
	}
	switch below, tree := strings.CutSuffix(r.Path, "**"); {
	case tree:
		out["prefix"] = below
	case strings.Contains(r.Path, "*"):
		out["safe_regex"] = obj{"regex": pattern(r.Path)}
	default:
		out["path"] = r.Path
	}
	return out
}

// pattern is the regular expression of a path without "**".
func pattern(p string) string {
	return strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, `[^/]+`)
}

func claim(name string, value obj) obj {
	return obj{"sourced_metadata": obj{"metadata_matcher": obj{"filter": jwtFilter, "path": list{obj{"key": payload}, obj{"key": name}}, "value": value}}}
}

// allowed is the policy of a route: the token holds the scope, and its orgid names one tenant.
// A token of the scope admin may name several on a Read route, and none on an Admin one, whose
// paths of the whole cell need none.
func allowed(r Route) obj {
	scope := func(s string) obj {
		return claim("scope", obj{"list_match": obj{"one_of": obj{"string_match": obj{"exact": s}}}})
	}
	orgid := func(regex string) obj {
		return claim("orgid", obj{"string_match": obj{"safe_regex": obj{"regex": regex}}})
	}
	tenant := orgid(`[^|]+`)
	switch r.Kind {
	case Read:
		tenant = obj{"or_ids": obj{"ids": list{tenant, obj{"and_ids": obj{"ids": list{orgid(`.+`), scope("admin")}}}}}}
	case Admin:
		tenant = obj{"or_ids": obj{"ids": list{tenant, obj{"not_id": claim("orgid", obj{"present_match": true})}}}}
	}
	return obj{"permissions": list{obj{"any": true}}, "principals": list{obj{"and_ids": obj{"ids": list{scope(r.Scope), tenant}}}}}
}

// denied is the policy of the revoked tokens, on every route that takes a token: agent tokens
// are never listed, and expire within minutes (ADR-002).
func denied(jtis []string) obj {
	out := obj{"@type": rbacType + "RBAC"}
	if len(jtis) == 0 {
		return out
	}
	var ids list
	for _, jti := range jtis {
		ids = append(ids, obj{"string_match": obj{"exact": jti}})
	}
	revoked := obj{"or_match": obj{"value_matchers": ids}}
	if len(ids) == 1 { // an or takes two at the least
		revoked = ids[0].(obj)
	}
	out["rules"] = obj{"action": "DENY", "policies": obj{"revoked": obj{"permissions": list{obj{"any": true}}, "principals": list{claim("jti", revoked)}}}}
	return out
}

// mapper answers a 401 or 403 of the gateway on a write route as 503 with Retry-After, so an
// auth mistake is a retry from the agent's buffer. It reads the path of the request, since the
// reply knows no route. An answer of an upstream is none of the gateway's and stays.
func mapper(routes []Route) any {
	paths := map[string]obj{}
	for _, r := range routes {
		if r.Kind == Write {
			paths[r.Path] = obj{"header_filter": obj{"header": obj{"name": ":path", "string_match": obj{"safe_regex": obj{"regex": regexp.QuoteMeta(r.Path) + `(\?.*)?`}}}}}
		}
	}
	var writes list
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		writes = append(writes, paths[p])
	}
	if len(writes) < 2 { // the least that an or takes
		writes = append(writes, writes...)
	}
	if len(writes) == 0 {
		return nil
	}
	status := func(code int) obj {
		return obj{"status_code_filter": obj{"comparison": obj{"op": "EQ", "value": obj{"default_value": code, "runtime_key": "gateway.refused_" + strconv.Itoa(code)}}}}
	}
	return obj{
		"filter": obj{"and_filter": obj{"filters": list{
			obj{"or_filter": obj{"filters": list{status(401), status(403)}}},
			obj{"or_filter": obj{"filters": writes}},
		}}},
		"status_code": 503, "headers_to_add": list{header("Retry-After", retryAfter)},
	}
}

func header(name, value string) obj {
	return obj{"header": obj{"key": name, "value": value}, "append_action": "OVERWRITE_IF_EXISTS_OR_ADD"}
}
