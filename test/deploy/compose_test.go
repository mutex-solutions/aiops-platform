// SPDX-License-Identifier: Apache-2.0

// Package deploy_test reads the files of deploy/ against the upstream register and the
// rules on what we deploy, and runs what they run on the host, with no container
// (08-profiles-roadmap-adrs.md §4.1 and §5.1 L5, L9, L15; ADR-064 decisions 23 and 36). The
// live start of the services is a step of the S7 exit.
package deploy_test

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	gatewayrenderer "github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

const (
	root    = "../.."
	compose = root + "/deploy/compose"
	boards  = root + "/dist/bundles/aiops-dashboards/dashboards" // content of the bundle, held to its data by test/dashboards
)

func read(t testing.TB, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// mapping reads a YAML mapping. The parser of a row's config reads ${...} as a reference of
// a row, which a variable of compose is not, so another sign stands for the dollar.
func mapping(t *testing.T, file string) map[string]any {
	t.Helper()
	v, err := boot.ParseConfig(file, []byte(strings.ReplaceAll(read(t, file), "$", "§")))
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

func services(t *testing.T) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for name, s := range mapping(t, compose+"/dev.yaml")["services"].(map[string]any) {
		out[name] = s.(map[string]any)
	}
	return out
}

func texts(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, s := range l {
		out = append(out, s.(string))
	}
	return out
}

// joins are the networks of the service s, in either form: the second has its names on each.
func joins(s map[string]any) []string {
	if m, ok := s["networks"].(map[string]any); ok {
		return slices.Collect(maps.Keys(m))
	}
	return texts(s["networks"])
}

type entry struct {
	id, text string // text is the whole entry as JSON
	fields   map[string]any
}

func register(t *testing.T) []entry {
	t.Helper()
	var out []entry
	for _, e := range mapping(t, root+"/tools/upstream-components.yaml")["entries"].([]any) {
		m := e.(map[string]any)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, entry{m["id"].(string), string(b), m})
	}
	return out
}

// The services are those of 00 §3.2 for the profile, by role.
func TestTheServicesAreTheRolesOfTheProfile(t *testing.T) {
	want := []string{"dashboard-ui", "gateway", "kernel", "kernel-db", "logs-store", "metrics-store", "object-store", "profiles-store", "traces-store"}
	if got := slices.Sorted(maps.Keys(services(t))); !slices.Equal(got, want) {
		t.Errorf("the services are %v, want %v", got, want)
	}
}

// Each image is a digest, and that of an upstream is the one of a register entry which says
// that a file of ours has the user pull it. The server image is a variable, for which
// prepare.sh takes a digest alone.
func TestEveryImageIsADigestOfTheRegister(t *testing.T) {
	entries := register(t)
	digest := regexp.MustCompile(`^[a-z0-9./-]+:[A-Za-z0-9.-]+@sha256:[0-9a-f]{64}$`)
	for name, s := range services(t) {
		image, _ := s["image"].(string)
		if _, built := s["build"]; built {
			t.Errorf("%s is built", name)
		}
		if name == "kernel" {
			if !strings.HasPrefix(image, "§{AIOPS_IMAGE:?") {
				t.Errorf("the server image is %q", image)
			}
			continue
		}
		if !digest.MatchString(image) {
			t.Errorf("%s: the image %q is no reference by digest", name, image)
			continue
		}
		i := slices.IndexFunc(entries, func(e entry) bool {
			l, _ := e.fields["images"].([]any)
			return slices.ContainsFunc(l, func(im any) bool { return im.(map[string]any)["ref"] == image })
		})
		if i < 0 {
			t.Errorf("%s: no register entry holds the image %s", name, image)
			continue
		}
		e := entries[i]
		if e.fields["role"] != name || e.fields["default"] != true || !slices.Contains(texts(e.fields["modes"]), "pull") {
			t.Errorf("%s: the entry %s has the role %v, default %v and the modes %v", name, e.id, e.fields["role"], e.fields["default"], e.fields["modes"])
		}
		// Its licence texts, each the one that was read.
		files, _ := filepath.Glob(filepath.Join(compose, "THIRD_PARTY_LICENSES", e.id+"-*"))
		if len(files) == 0 {
			t.Errorf("%s: no licence text of %s", name, e.id)
		}
		for _, f := range files {
			sum := sha256.Sum256([]byte(read(t, f)))
			if !strings.Contains(e.text, hex.EncodeToString(sum[:])) {
				t.Errorf("%s: the entry %s does not record the text %s at %x", name, e.id, f, sum)
			}
		}
	}
	// The deployment uses the same pins as the default test stores.
	if s := services(t); s["kernel-db"]["image"] != container.PostgresImage || s["object-store"]["image"] != container.ObjectStoreImage {
		t.Error("a store has another image than the default test store")
	}
}

func TestEveryLicenceTextBelongsToAnImage(t *testing.T) {
	var ids []string
	text := read(t, compose+"/dev.yaml")
	for _, e := range register(t) {
		l, _ := e.fields["images"].([]any)
		if slices.ContainsFunc(l, func(im any) bool { return strings.Contains(text, im.(map[string]any)["ref"].(string)) }) {
			ids = append(ids, e.id)
		}
	}
	files, err := os.ReadDir(filepath.Join(compose, "THIRD_PARTY_LICENSES"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !slices.ContainsFunc(ids, func(id string) bool { return strings.HasPrefix(f.Name(), id+"-") }) {
			t.Errorf("%s belongs to no image of the compose file", f.Name())
		}
	}
}

// U1 on what a chart or a compose file names: no name of an upstream in the name of a
// service, a network, a volume or a file (00-decisions.md §4.3 and §8.1; ADR-054 decision 14).
func TestNoNameIsThatOfAnUpstream(t *testing.T) {
	doc := mapping(t, compose+"/dev.yaml")
	names := []string{doc["name"].(string)}
	for _, k := range []string{"services", "networks", "volumes"} {
		m, _ := doc[k].(map[string]any)
		names = append(names, slices.Collect(maps.Keys(m))...)
	}
	for _, d := range []string{compose, boards} {
		err := filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err == nil && !strings.Contains(p, "THIRD_PARTY_LICENSES") {
				names = append(names, de.Name())
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	word := regexp.MustCompile(`[a-z0-9]+`)
	for _, e := range register(t) {
		for _, n := range texts(e.fields["names"]) {
			upstream := strings.Join(word.FindAllString(strings.ToLower(n), -1), " ")
			for _, name := range names {
				if strings.Contains(" "+strings.Join(word.FindAllString(strings.ToLower(name), -1), " ")+" ", " "+upstream+" ") {
					t.Errorf("%q holds %q, a name of the entry %s", name, n, e.id)
				}
			}
		}
	}
}

// No Enterprise image, licence or switch, and none of the store that was refused (L9, L15).
func TestNoEnterpriseAndNoRefusedStore(t *testing.T) {
	refused := regexp.MustCompile(`(?i)enterprise|minio|seaweed[-_]licen[cs]e|-licen[cs]e[= ]|artifactory|bitnami`)
	err := filepath.WalkDir(root+"/deploy", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(p, "THIRD_PARTY_LICENSES") {
			return err
		}
		for i, l := range strings.Split(read(t, p), "\n") {
			if m := refused.FindString(l); m != "" {
				t.Errorf("%s:%d: %q", p, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A backend takes the tenant header of whoever reaches it, so none but the gateway and the
// other backends do (00-decisions.md §5.7), and no store has a route out (ADR-064 decision 36).
func TestOnlyTheGatewayReachesABackend(t *testing.T) {
	s := services(t)
	networks := mapping(t, compose+"/dev.yaml")["networks"].(map[string]any)
	inside := func(n string) bool {
		m, _ := networks[n].(map[string]any)
		return m["internal"] == true
	}
	on := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(s)) {
		if s[name]["network_mode"] != nil || s[name]["privileged"] != nil || s[name]["cap_add"] != nil {
			t.Errorf("%s leaves its networks or its user", name)
		}
		for _, n := range joins(s[name]) {
			on[n] = append(on[n], name)
		}
	}
	backends := []string{"logs-store", "metrics-store", "profiles-store", "traces-store"}
	want := map[string][]string{
		"store":  {"kernel", "kernel-db", "object-store"},
		"stack":  append([]string{"gateway"}, append(slices.Clone(backends[:2]), "object-store", "profiles-store", "traces-store")...),
		"routed": {"dashboard-ui", "gateway", "kernel"}, "dashboards": {"dashboard-ui", "kernel-db"},
	}
	want["stack"] = slices.Sorted(slices.Values(want["stack"]))
	if !maps.EqualFunc(on, want, slices.Equal) {
		t.Errorf("the networks hold %v, want %v", on, want)
	}
	if !inside("store") || !inside("stack") || !inside("dashboards") || inside("routed") {
		t.Error("the networks with no route out are not store, stack and dashboards")
	}
	for name := range s {
		ports := texts(s[name]["ports"])
		if want := map[string]int{"gateway": 1, "kernel": 2, "dashboard-ui": 1}[name]; len(ports) != want {
			t.Errorf("%s publishes %v", name, ports)
		}
		for _, p := range ports {
			if !strings.HasPrefix(p, "127.0.0.1:") && !(name == "gateway" && strings.HasPrefix(p, "§{AIOPS_EDGE_ADDRESS:-127.0.0.1}:")) {
				t.Errorf("%s publishes %s beyond the machine by default", name, p)
			}
		}
	}
}

// aiopsctl on the host works with the kernel of the container: the paths of the home that the plugin
// manager writes are mounted to be written, once prepare.sh has made them, and no other one is, and the
// internal listener is published at its own port, on the name that the container has on routed alone
// (ADR-067 decisions 2 and 10).
func TestAiopsctlReachesTheKernelOfTheContainer(t *testing.T) {
	for _, file := range []string{"dev.yaml", "self-host-full.yaml"} {
		t.Run(file, func(t *testing.T) { reachesTheKernel(t, mapping(t, compose+"/"+file)["services"].(map[string]any)) })
	}
}

func reachesTheKernel(t *testing.T, all map[string]any) {
	kernel := all["kernel"].(map[string]any)
	var writes []string
	for _, mount := range kernel["volumes"].([]any) {
		v, ok := mount.(string)
		if !ok {
			m := mount.(map[string]any)
			if from, _ := m["source"].(string); strings.HasPrefix(from, "§{AIOPS_HOME}") {
				t.Errorf("the kernel mounts the home with an unexpected bind: %v", m)
			}
			continue
		}
		if from, ok := strings.CutPrefix(v, "§{AIOPS_HOME}/"); ok {
			from, to, _ := strings.Cut(from, ":")
			if to != "§{AIOPS_HOME}/"+from {
				t.Errorf("the kernel mounts %s", v)
			}
			writes = append(writes, from)
		}
	}
	slices.Sort(writes)
	if want := slices.Sorted(slices.Values(append([]string{"run", "write.lock"}, operations.Mounts...))); !slices.Equal(writes, want) {
		t.Errorf("the kernel writes %q of the home, want %q", writes, want)
	}
	home, state, prepare := site(t)
	if out, err := prepare("--home", home, "--state", state, "--bootstrap", bootstrapFile); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	for _, p := range writes {
		if fi, err := os.Stat(filepath.Join(home, p)); err != nil || fi.IsDir() != (p != "write.lock") || fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s of the home after prepare.sh: %v, %v", p, fi, err)
		}
	}
	if !slices.Contains(texts(kernel["ports"]), "127.0.0.1:8081:8081") {
		t.Errorf("the kernel publishes %v", kernel["ports"])
	}
	for name, s := range all {
		on, _ := s.(map[string]any)["networks"].(map[string]any)
		if name == "kernel" && on["routed"] == nil {
			t.Error("the kernel has no name on routed")
		}
		for network, as := range on {
			m, _ := as.(map[string]any)
			if names := texts(m["aliases"]); slices.Contains(names, "kernel-admin") != (name == "kernel" && network == "routed") {
				t.Errorf("%s has the names %q on %s", name, names, network)
			}
		}
	}
}

// Each backend keeps tenants apart, writes to the object store, to a bucket that this store
// makes at its start, and sends nothing to its vendor.
func TestTheBackendConfigurations(t *testing.T) {
	at := func(m map[string]any, path string) any {
		var v any = m
		for _, k := range strings.Split(path, ".") {
			n, _ := v.(map[string]any)
			v = n[k]
		}
		return v
	}
	var made []string
	s := services(t)
	for _, a := range texts(s["object-store"]["command"]) {
		if b, ok := strings.CutPrefix(a, "-bucket="); ok {
			made = strings.Split(b, ",")
		}
	}
	used := []string{"kernel"}
	for name, want := range map[string]map[string]any{
		"metrics-store": {"target": "all,alertmanager", "multitenancy_enabled": true, "usage_stats.enabled": false, "common.storage.backend": "s3",
			"common.storage.s3.endpoint": "object-store:8333", "server.http_listen_port": int64(8080)},
		"logs-store": {"target": "all", "auth_enabled": true, "analytics.reporting_enabled": false, "pattern_ingester.enabled": true,
			"common.storage.s3.endpoint": "object-store:8333", "server.http_listen_port": int64(3100)},
		"traces-store": {"target": "all", "multitenancy_enabled": true, "usage_report.reporting_enabled": false, "storage.trace.backend": "s3",
			"storage.trace.s3.endpoint": "object-store:8333", "server.http_listen_port": int64(3200)},
		"profiles-store": {"target": "all", "multitenancy_enabled": true, "analytics.reporting_enabled": false, "self_profiling.disable_push": true,
			"storage.backend": "s3", "storage.s3.endpoint": "object-store:8333", "server.http_listen_port": int64(4040)},
	} {
		c := mapping(t, compose+"/config/"+name+".yaml")
		for path, w := range want {
			if g := at(c, path); g != w {
				t.Errorf("%s: %s is %v, want %v", name, path, g, w)
			}
		}
		for _, path := range []string{"blocks_storage.s3.bucket_name", "ruler_storage.s3.bucket_name", "alertmanager_storage.s3.bucket_name",
			"common.storage.s3.bucketnames", "storage.trace.s3.bucket", "storage.s3.bucket_name"} {
			if b, ok := at(c, path).(string); ok {
				used = append(used, b)
			}
		}
		if g := texts(s[name]["command"]); !slices.Contains(g, "-config.file=/etc/aiops/"+name+".yaml") || !slices.Contains(g, "-config.expand-env=true") {
			t.Errorf("%s runs with %v", name, g)
		}
		if !slices.Contains(texts(s[name]["volumes"]), "./config/"+name+".yaml:/etc/aiops/"+name+".yaml:ro") {
			t.Errorf("%s does not mount its configuration", name)
		}
	}
	slices.Sort(made)
	slices.Sort(used)
	if !slices.Equal(made, used) {
		t.Errorf("the object store makes the buckets %v, and %v are used", made, used)
	}
}

// The process may write where its volume is and nowhere else, so each path that the pinned release
// takes relative to its directory by default is one below /data (the list of -help-all at v3.2.4).
func TestTheMetricsStoreWritesBelowItsData(t *testing.T) {
	text := read(t, compose+"/config/metrics-store.yaml")
	for _, path := range []string{`filepath`, `tsdb: \{dir`, `sync_dir`, `rule_path`, `compactor:\n  data_dir`, `alertmanager:\n  data_dir`} {
		if !regexp.MustCompile(path + `: /data/\w`).MatchString(text) {
			t.Errorf("metrics-store has no %s below /data", path)
		}
	}
}

// The stamps of the OTLP pipeline are resource attributes, which the two stores keep as labels
// only when they are told to (ADR-025 decision 14).
func TestTheStoresKeepTheStampsAsLabels(t *testing.T) {
	limits := func(store, key string) map[string]any {
		m, _ := mapping(t, compose+"/config/"+store+".yaml")[key].(map[string]any)
		return m
	}
	metrics, logs := limits("metrics-store", "limits"), limits("logs-store", "limits_config")
	if g := metrics["promote_otel_resource_attributes"]; g != "fleet_collector_id,host.name,host.id" {
		t.Errorf("metrics-store promotes %v", g)
	}
	want := map[string]any{"resource_attributes": map[string]any{"attributes_config": []any{
		map[string]any{"action": "index_label", "attributes": []any{"fleet_collector_id", "host.name"}}}}}
	if g := logs["otlp_config"]; !reflect.DeepEqual(g, want) {
		t.Errorf("logs-store has the otlp_config %v, want %v", g, want)
	}
}

// A data source makes no call that the gateway does not route (ADR-053 decision 4).
func TestTheDataSourcesAskForNoRules(t *testing.T) {
	got := map[string][2]any{}
	for _, d := range mapping(t, compose+"/config/dashboard-ui/datasources/datasources.yaml")["datasources"].([]any) {
		m := d.(map[string]any)
		data, _ := m["jsonData"].(map[string]any)
		got[m["uid"].(string)] = [2]any{data["manageAlerts"], data["disableRecordingRules"]}
	}
	if got["metrics"] != [2]any{false, true} || got["logs"] != [2]any{false, nil} {
		t.Errorf("manageAlerts and disableRecordingRules are %v", got)
	}
}

// Each file of the tree that a service mounts is there.
func TestEachMountedFileIsThere(t *testing.T) {
	for name, s := range services(t) {
		for _, v := range texts(s["volumes"]) {
			if src, _, _ := strings.Cut(v, ":"); strings.HasPrefix(src, ".") {
				if _, err := os.Stat(filepath.Join(compose, src)); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
	}
}

// The plugin manager runs in the kernel's container over a home that it has read-only, so each path that
// it writes is mounted read-write, and prepare.sh makes those that are missing, which docker would else
// make as root (ADR-067 decision 2; ADR-047 decision 13).
func TestTheKernelMountsWhatTheManagerWrites(t *testing.T) {
	const at = "§{AIOPS_HOME}"
	want := []string{at + ":" + at + ":ro"}
	written := append([]string{"run", "write.lock"}, operations.Mounts...)
	for _, rel := range written {
		want = append(want, at+"/"+rel+":"+at+"/"+rel)
	}
	got := slices.DeleteFunc(texts(services(t)["kernel"]["volumes"]), func(v string) bool { return !strings.HasPrefix(v, at) })
	if slices.Sort(want); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("the kernel mounts %q of the home, want %q", got, want)
	}

	home, state, prepare := site(t)
	lock := filepath.Join(home, "write.lock")
	if err := os.WriteFile(lock, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := prepare("--home", home, "--state", state, "--bootstrap", bootstrapFile); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if read(t, lock) != "kept" {
		t.Error("prepare.sh writes the lock of a home that has one")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if out, err := prepare("--home", home, "--state", state); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	for _, rel := range written {
		mode := os.ModeDir | 0o700
		if rel == "write.lock" {
			mode = 0o600
		}
		if f, err := os.Stat(filepath.Join(home, rel)); err != nil || f.Mode() != mode {
			t.Errorf("prepare.sh leaves %s of the home as %v, %v; want %s", rel, f, err, mode)
		}
	}
}

// Each data source of a signal reads through the gateway with the service token, the one of the kernel
// reads the database by the reader login, and a dashboard names a data source that is there.
func TestTheDashboardsReadThroughTheGateway(t *testing.T) {
	uids := map[string]bool{}
	for _, d := range mapping(t, compose+"/config/dashboard-ui/datasources/datasources.yaml")["datasources"].([]any) {
		m := d.(map[string]any)
		uids[m["uid"].(string)] = true
		secure, _ := m["secureJsonData"].(map[string]any)
		if m["uid"] == "kernel" {
			if m["url"] != "§__file{/run/aiops/kernel-db-address}" || m["user"] != "aiops_s_"+driver.PrincipalReaderLogin || m["editable"] != false || secure["password"] != "§__file{/run/aiops/kernel-db-password}" {
				t.Errorf("the data source of the kernel is %v", m)
			}
			continue
		}
		if u, err := url.Parse(m["url"].(string)); err != nil || u.Scheme != "https" || u.Host != "gateway:8443" || m["editable"] != false ||
			secure["httpHeaderValue1"] != "Bearer §__file{/run/aiops/service-token}" {
			t.Errorf("the data source %v is %v", m["uid"], m)
		}
	}
	if len(uids) != 5 {
		t.Errorf("the data sources are %v, want one for each signal and one for the kernel", uids)
	}
	files, _ := filepath.Glob(boards + "/*.json")
	if len(files) == 0 {
		t.Error("no dashboard")
	}
	for _, f := range files {
		var d struct {
			UID    string
			Title  string
			ID     any
			Panels []struct {
				ID         int
				Title      string
				Datasource struct{ UID string }
				Targets    []struct {
					Expr       string
					RawSQL     string `json:"rawSql"`
					Datasource struct{ UID string }
				}
			}
		}
		if err := json.Unmarshal([]byte(read(t, f)), &d); err != nil || d.UID == "" || d.Title == "" || d.ID != nil || len(d.Panels) == 0 {
			t.Fatalf("%s: %v, uid %q, title %q, id %v, %d panels", f, err, d.UID, d.Title, d.ID, len(d.Panels))
		}
		seen := map[int]bool{}
		for _, p := range d.Panels {
			if seen[p.ID] || !uids[p.Datasource.UID] || len(p.Targets) == 0 {
				t.Errorf("%s: the panel %d %q", f, p.ID, p.Title)
			}
			seen[p.ID] = true
			for _, q := range p.Targets {
				if (q.Expr == "") == (p.Datasource.UID != "kernel") || (q.RawSQL == "") == (p.Datasource.UID == "kernel") || q.Datasource.UID != p.Datasource.UID {
					t.Errorf("%s: the panel %q has a target %+v", f, p.Title, q)
				}
			}
		}
	}
}

const image = "registry.example/site/aiops@sha256:abababababababababababababababababababababababababababababababab"

// site is a home as aiopsctl leaves it, and prepare runs prepare.sh for it as a user that
// is not root, also where the test is.
func site(t *testing.T) (home, state string, prepare func(args ...string) (string, error)) {
	dir := t.TempDir()
	home, state = filepath.Join(dir, "home"), filepath.Join(dir, "state")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for f, text := range map[string]string{filepath.Join(home, "image.yaml"): "image: " + image + "\n", filepath.Join(bin, "id"): "#!/bin/sh\necho 1000\n"} {
		if err := os.WriteFile(f, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	read(t, compose+"/prepare.sh") // for the go command, which keys a cached result on what a test reads
	return home, state, func(args ...string) (string, error) {
		cmd := exec.Command("sh", append([]string{compose + "/prepare.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
}

// aiopsctl dist use has the compose file of the site start the image that it made current, which a
// restart would else not (ADR-060 decision 22; the row "Server image" of 02-c2-containers.md): prepare.sh leaves in the home where
// its .env is, and what else is in that file stays.
func TestDistUseMovesTheComposeFile(t *testing.T) {
	home, state, prepare := site(t)
	manifest := []byte(read(t, root+"/dist/distribution.yaml"))
	uses := func() {
		_ = os.Remove(filepath.Join(home, "trust.yaml")) // which Write makes with the key that it signs with
		trusted.Write(t, home, manifest)
	}
	uses()
	if out, err := prepare("--home", home, "--state", state, "--bootstrap", bootstrapFile); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	image := func() string {
		return strings.TrimSpace(strings.TrimPrefix(read(t, filepath.Join(home, "image.yaml")), "image: "))
	}
	first, before := image(), read(t, filepath.Join(state, ".env"))+"AIOPS_ALERT_ROUTER=/a\n"
	if err := os.WriteFile(filepath.Join(state, ".env"), []byte(before), 0o600); err != nil || !strings.Contains(before, "\nAIOPS_IMAGE="+first+"\n") {
		t.Fatalf("prepare.sh writes, %v,\n%s", err, before)
	}
	uses()
	if second := image(); second == first {
		t.Fatal("the two images are one")
	} else if got, want := read(t, filepath.Join(state, ".env")), strings.Replace(before, first, second, 1); got != want {
		t.Errorf("behind dist use .env is\n%s\nwant\n%s", got, want)
	}
	if fi, err := os.Stat(filepath.Join(state, ".env")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf(".env is %v, %v", fi, err)
	}
	// A state directory that is gone stops no dist use, and one that never was is none.
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	uses()
}

// The port and the address of the gateway are in .env, which the command that prepare.sh prints
// starts the services with, and a later run keeps them as it keeps the hosts: the address of an
// enrolment is the one that is published.
func TestPrepareKeepsThePortOfTheGateway(t *testing.T) {
	home, state, prepare := site(t)
	args := []string{"--home", home, "--state", state, "--bootstrap", bootstrapFile, "--edge-host", "site.example.com"}
	is := func(when, out, address, port string) {
		t.Helper()
		env := read(t, filepath.Join(state, ".env"))
		if !strings.Contains(env, "\nAIOPS_EDGE_ADDRESS="+address+"\n") || !strings.Contains(env, "\nAIOPS_EDGE_PORT="+port+"\n") {
			t.Errorf("%s .env is\n%s", when, env)
		}
		if got := read(t, filepath.Join(state, "refs/edge-url")); got != "https://site.example.com:"+port {
			t.Errorf("%s an enrolment answers %q", when, got)
		}
		if !strings.Contains(out, "https://site.example.com:"+port+"\n") || strings.Contains(out, "this machine alone") != (address == "127.0.0.1") {
			t.Errorf("%s prepare.sh says\n%s", when, out)
		}
	}
	out, err := prepare(args...)
	if err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	is("at first", out, "127.0.0.1", "8443")
	t.Setenv("AIOPS_EDGE_PORT", "9443")
	t.Setenv("AIOPS_EDGE_ADDRESS", "0.0.0.0")
	if out, err = prepare(args...); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	is("with both given", out, "0.0.0.0", "9443")
	t.Setenv("AIOPS_EDGE_PORT", "")
	t.Setenv("AIOPS_EDGE_ADDRESS", "")
	if out, err = prepare("--home", home, "--state", state); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	is("on a later run", out, "0.0.0.0", "9443")
	for name, bad := range map[string]string{"AIOPS_EDGE_PORT": "9443:1", "AIOPS_EDGE_ADDRESS": "site.example.com"} {
		t.Setenv(name, bad)
		if out, err := prepare(args...); err == nil || !strings.HasPrefix(out, "prepare.sh: ") {
			t.Errorf("%s=%s is taken: %v\n%s", name, bad, err, out)
		}
		t.Setenv(name, "")
	}
}

const bootstrapFile = root + "/sdk/def/sql/v0/driver/bootstrap.sql"

// prepare.sh writes each reference of the bundles of the profile dev, one password on both
// sides of each login, the variables of the compose file and the certificate of the gateway,
// all for the user alone, and a second run keeps every secret.
// references are the names of the ${file:} references in the rows of a file of YAML, and not those in
// its comments.
func references(text string) (out []string) {
	for _, m := range regexp.MustCompile(`\$\{file:([^}]+)\}`).FindAllStringSubmatch(regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(text, ""), -1) {
		out = append(out, m[1])
	}
	return out
}

func TestPrepareWritesTheSite(t *testing.T) {
	home, state, prepare := site(t)
	if out, err := prepare("--home", home, "--state", state, "--bootstrap", bootstrapFile, "--edge-host", "edge.example", "--edge-host", "192.0.2.7"); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	ref := func(name string) string { return read(t, filepath.Join(state, name)) }

	refs := map[string]bool{}
	profile := mapping(t, root+"/dist/profiles/dev/profile.yaml")
	rows := []string{compose + "/config/kernel.patch.yml"}
	for _, b := range texts(profile["bundles"]) {
		rows = append(rows, root+"/dist/bundles/"+b+"/bundle.yaml")
	}
	for _, f := range rows {
		for _, ref := range references(read(t, f)) {
			refs[ref] = true
		}
	}
	files, err := os.ReadDir(filepath.Join(state, "refs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !refs[f.Name()] {
			t.Errorf("no row of dev names the reference %s", f.Name())
		}
		delete(refs, f.Name())
	}
	if len(refs) > 0 {
		t.Errorf("the references %v of dev are not written", slices.Sorted(maps.Keys(refs)))
	}
	if n := len(ref("refs/kek-key")); n != 32 {
		t.Errorf("the key of kek-local-file has %d bytes", n)
	}

	passwords := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^ALTER ROLE ([a-z_]+) PASSWORD '([0-9a-f]{48})';$`).FindAllStringSubmatch(ref("db/passwords.sql"), -1) {
		passwords[m[1]] = m[2]
	}
	for name, principal := range map[string]string{"sql-runtime-dsn": driver.PrincipalRuntimeLogin, "sql-platform-dsn": driver.PrincipalPlatformLogin,
		"sql-migration-dsn": driver.PrincipalMigrationLogin, "sql-role-admin-dsn": driver.PrincipalRoleAdmin} {
		role, err := driver.BootstrapRole("aiops_", principal)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(ref("refs/" + name))
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := u.User.Password(); u.User.Username() != role || p == "" || p != passwords[role] || u.Host != "kernel-db:5432" || u.Path != "/aiops" {
			t.Errorf("%s names %s at %s%s, or not with the password of the role", name, u.User.Username(), u.Host, u.Path)
		}
		delete(passwords, role)
	}
	reader, _ := driver.BootstrapRole("aiops_", driver.PrincipalReaderLogin)
	if g := ref("dashboard-ui/kernel-db-password"); g == "" || g != passwords[reader] || ref("dashboard-ui/kernel-db-address") != "kernel-db:5432" || ref("dashboard-ui/kernel-db-sslmode") != "disable" {
		t.Error("the dashboards have no way to the views of the kernel")
	}
	delete(passwords, reader)
	if g := ref("refs/edge-url"); g != "https://edge.example:8443" {
		t.Errorf("an enrolment answers the address %q, want that of the first --edge-host", g)
	}
	if len(passwords) > 0 {
		t.Errorf("passwords for the roles %v", slices.Collect(maps.Keys(passwords)))
	}
	if ref("db/bootstrap.sql") != driver.BootstrapSQL {
		t.Error("the bootstrap file differs")
	}
	if g, w := ref("object-store.env"), "AWS_ACCESS_KEY_ID="+ref("refs/s3-access-key")+"\nAWS_SECRET_ACCESS_KEY="+ref("refs/s3-secret-key")+"\n"; g != w || ref("refs/s3-bucket") != "kernel" {
		t.Error("the object store has another key or bucket than the kernel")
	}

	// Each variable of the compose file that has no default is in .env.
	env := ref(".env")
	for _, m := range regexp.MustCompile(`\$\{([A-Z_]+)(:-)?`).FindAllStringSubmatch(read(t, compose+"/dev.yaml"), -1) {
		if m[2] == "" && !strings.Contains("\n"+env, "\n"+m[1]+"=") {
			t.Errorf(".env holds no %s", m[1])
		}
	}
	if !strings.Contains(env, "\nAIOPS_IMAGE="+image+"\n") {
		t.Errorf(".env is\n%s", env)
	}
	// So is each path of the state directory that a service mounts or reads.
	for _, m := range regexp.MustCompile(`\$\{AIOPS_STATE\}/([^:"\s]+)`).FindAllStringSubmatch(read(t, compose+"/dev.yaml"), -1) {
		if _, err := os.Stat(filepath.Join(state, m[1])); err != nil {
			t.Error(err)
		}
	}

	pair, err := tls.LoadX509KeyPair(filepath.Join(state, "tls/cert.pem"), filepath.Join(state, "tls/key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pair.PrivateKey.(*ecdsa.PrivateKey); !ok {
		t.Errorf("the key is %T", pair.PrivateKey)
	}
	block, _ := pem.Decode([]byte(ref("tls/cert.pem")))
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(ref("tls/ca.pem")))
	if ref("refs/gateway-ca") != ref("tls/ca.pem") {
		t.Error("the kernel does not check the gateway by the authority of the site")
	}
	for _, host := range []string{"gateway", "localhost", "127.0.0.1", "edge.example", "192.0.2.7"} {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, DNSName: host}); err != nil {
			t.Errorf("a client that trusts the authority refuses %s: %v", host, err)
		}
	}

	// The gateway checks the kernel by its certificate alone: the key stays with the references,
	// which no other service mounts.
	for name, s := range services(t) {
		for _, v := range texts(s["volumes"]) {
			if strings.HasPrefix(v, "§{AIOPS_STATE}/refs") && name != "kernel" || strings.HasPrefix(v, "§{AIOPS_STATE}/tls:") && name != "gateway" || strings.HasPrefix(v, "§{AIOPS_STATE}/ca") || strings.HasPrefix(v, "§{AIOPS_STATE}:") {
				t.Errorf("%s mounts %s", name, v)
			}
		}
	}
	if strings.Contains(ref("tls/edge-ca.pem"), "KEY-----") {
		t.Error("the authority of the kernel holds a key")
	}

	before := map[string]string{}
	walk := func(each func(rel, text string)) {
		err := filepath.WalkDir(state, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s has the mode %v", p, fi.Mode())
			}
			if !d.IsDir() {
				rel, _ := filepath.Rel(state, p)
				each(rel, read(t, p))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	walk(func(rel, text string) { before[rel] = text })
	other := strings.Replace(image, "abab", "cdcd", 1)
	if err := os.WriteFile(filepath.Join(home, "image.yaml"), []byte("image: "+other+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := prepare("--home", home, "--state", state); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	} else {
		for rel, text := range before {
			if len(text) > 16 && strings.HasPrefix(rel, "refs/") && rel != "refs/edge-url" && strings.Contains(out, text) { // the address is no secret
				t.Errorf("the output holds %s", rel)
			}
		}
	}
	before[".env"] = strings.Replace(before[".env"], image, other, 1)
	walk(func(rel, text string) {
		if before[rel] != text {
			t.Errorf("a second run changed %s", rel)
		}
		delete(before, rel)
	})
	if len(before) > 0 {
		t.Errorf("a second run removed %v", slices.Sorted(maps.Keys(before)))
	}
}

// The authorities that a run was given are an answer like any other: a run without the option keeps them, and
// none takes those of the host again.
func TestPrepareKeepsTheAuthorities(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	home, state, prepare := site(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	const pem = "-----BEGIN CERTIFICATE-----\nof the site\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(ca, []byte(pem), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, more := range [][]string{{"--bootstrap", bootstrapFile, "--authorities", ca}, nil, {"--edge-host", "aiops.example.com"}, {"--authorities", "none"}, nil} {
		if out, err := prepare(append([]string{"--home", home, "--state", state}, more...)...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := read(t, state+"/authorities.pem"); (got == pem) != (i < 3) {
			t.Errorf("after the run %d with %v the kernel has the authorities %.60q", i+1, more, got)
		}
	}
}

// A slash at the end of a directory changes nothing, and leaves no half of the state behind. A
// later run with other hosts makes the certificate again, and one with the same hosts, or with
// none, keeps it until its year is nearly over; every other secret stays.
func TestPrepareRunsAgain(t *testing.T) {
	home, state, prepare := site(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := prepare(append([]string{"--home", home + "/", "--state", state + "//"}, args...)...)
		if err != nil {
			t.Fatalf("%q: %v:\n%s", args, err, out)
		}
		return out
	}
	file := func(name string) string { return read(t, filepath.Join(state, name)) }
	takes := func(host string) bool {
		if _, err := tls.LoadX509KeyPair(filepath.Join(state, "tls/cert.pem"), filepath.Join(state, "tls/key.pem")); err != nil {
			t.Fatal(err)
		}
		return certificateTakes(t, state, host)
	}
	run("--bootstrap", bootstrapFile)
	if env := file(".env"); !strings.Contains(env, "AIOPS_STATE="+state+"\n") || !strings.Contains(env, "AIOPS_HOME="+home+"\n") {
		t.Errorf(".env is\n%s", env)
	}
	kek, first := file("refs/kek-key"), file("tls/cert.pem")
	if out := run("--edge-host", "edge.example"); !takes("edge.example") || !takes("gateway") || !strings.Contains(out, "a new one") {
		t.Errorf("a later --edge-host changes no certificate, or says nothing of it:\n%s", out)
	}
	second := file("tls/cert.pem")
	if file("refs/gateway-ca") != file("tls/ca.pem") {
		t.Error("a renewal changes by what the kernel checks the gateway")
	}
	if err := os.Remove(filepath.Join(state, "refs/gateway-ca")); err != nil { // as in a state of an earlier script
		t.Fatal(err)
	}
	run()
	if file("refs/gateway-ca") != file("tls/ca.pem") {
		t.Error("a run does not write the reference by which the kernel checks the gateway")
	}
	if run("--edge-host", "edge.example"); second == first || file("tls/cert.pem") != second {
		t.Error("a run with the hosts of the one before makes another certificate")
	}
	writeCertificate(t, state, "20", "DNS:gateway")
	if run(); !takes("edge.example") {
		t.Error("a certificate that ends in twenty days stays")
	}
	if file("refs/kek-key") != kek {
		t.Error("a later run changed the key of kek-local-file")
	}
}

// What a host trusts once is good for every later certificate of the gateway, whose renewal may
// be in use before anybody could carry something to the hosts. It vouches for no other site by the
// key that the gateway holds.
func TestAHostTrustsTheSiteOnce(t *testing.T) {
	home, state, prepare := site(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := prepare(append([]string{"--home", home, "--state", state}, args...)...)
		if err != nil {
			t.Fatalf("%q: %v:\n%s", args, err, out)
		}
		return out
	}
	told := regexp.MustCompile(`(?m)^Agents: +trust (\S+)`).FindStringSubmatch(run("--bootstrap", bootstrapFile))
	if told == nil {
		t.Fatal("no run tells what a host has to trust")
	}
	trusted := x509.NewCertPool()
	if !trusted.AppendCertsFromPEM([]byte(read(t, told[1]))) {
		t.Fatalf("%s holds no certificate", told[1])
	}
	shown := func(name string) *x509.Certificate {
		t.Helper()
		block, _ := pem.Decode([]byte(read(t, filepath.Join(state, name))))
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return cert
	}
	old := shown("tls/cert.pem")
	if err := os.Remove(filepath.Join(state, "tls/cert.pem")); err != nil {
		t.Fatal(err)
	}
	run()
	run("--edge-host", "edge.example")
	next := shown("tls/cert.pem")
	if next.Equal(old) {
		t.Error("the certificate is the one before")
	}
	for _, host := range []string{"localhost", "edge.example"} {
		if _, err := next.Verify(x509.VerifyOptions{Roots: trusted, DNSName: host}); err != nil {
			t.Errorf("a host that trusted the site before the renewal refuses %s: %v", host, err)
		}
	}
	for _, name := range []string{"tls/cert.pem", "refs/edge-cert"} {
		if c := shown(name); c.IsCA || !c.BasicConstraintsValid {
			t.Errorf("%s can sign for other names", name)
		}
	}
	keys, err := filepath.Glob(filepath.Join(state, "tls", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range keys {
		if _, err := tls.LoadX509KeyPair(told[1], f); err == nil {
			t.Errorf("the gateway mounts %s, the key of what each host trusts", f)
		}
	}
}

// A state of a script from before the authority gets one, which no host trusts yet, and the run says
// so, also where the one that made it was cut off, and so does one that is told to make another. The
// run after one that was cut off ends what it began. The kernel takes the authority of what the gateway
// shows until it reads the new one. The run after that says nothing.
func TestPrepareTellsOfANewAuthority(t *testing.T) {
	const renewal, authority = "nothing changes there", "The authority of the site is a new one"
	for _, c := range []struct{ cut, option string }{{"", ""}, {"gateway-ca", ""}, {"ca.pem", ""}, {"cert.pem", ""}, {".env", ""},
		{"", "--new-authority"}, {"gateway-ca", "--new-authority"}, {"key.pem", "--new-authority"}, {"ca.pem", "--new-authority"}, {"cert.pem", "--new-authority"}, {".env", "--new-authority"}} {
		home, state, prepare := site(t)
		cutsOff(t, home)
		t.Setenv("CUT_OFF_AT", "")
		if out, err := prepare("--home", home, "--state", state, "--bootstrap", bootstrapFile); err != nil || strings.Contains(out, authority) {
			t.Fatalf("the first run: %v:\n%s", err, out)
		}
		args, trusted := []string{"--home", home, "--state", state}, "tls/ca.pem"
		if c.option != "" {
			args = append(args, c.option)
		} else {
			trusted = "tls/cert.pem"
			for _, file := range []string{"ca", "tls/ca.pem", "refs/gateway-ca"} {
				if err := os.RemoveAll(filepath.Join(state, file)); err != nil {
					t.Fatal(err)
				}
			}
			selfSigned(t, filepath.Join(state, "tls/key.pem"), filepath.Join(state, "tls/cert.pem"), "300", "DNS:gateway,DNS:localhost,IP:127.0.0.1")
		}
		before := read(t, filepath.Join(state, trusted))
		if c.cut != "" {
			t.Setenv("CUT_OFF_AT", c.cut)
			if out, err := prepare(args...); err == nil {
				t.Errorf("%v: the run was not cut off:\n%s", c, out)
			}
			t.Setenv("CUT_OFF_AT", "")
			args = args[:4]
		}
		out, err := prepare(args...)
		if err != nil || !strings.Contains(out, authority) || strings.Contains(out, renewal) || !strings.Contains(out, "trust "+state+"/tls/ca.pem before") ||
			!strings.Contains(out, "--force-recreate gateway kernel dashboard-ui") || strings.Contains(out, "is missing") {
			t.Errorf("%v: %v, and the notice does not say what every host and which services have to do:\n%s", c, err, out)
		}
		next := read(t, filepath.Join(state, "tls/ca.pem"))
		if next == before || read(t, filepath.Join(state, "refs/gateway-ca")) != next+before {
			t.Errorf("%v: the kernel does not take the new authority of the gateway and what it took before", c)
		}
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(next))
		if pair, err := tls.LoadX509KeyPair(filepath.Join(state, "tls/cert.pem"), filepath.Join(state, "tls/key.pem")); err != nil {
			t.Errorf("%v: %v", c, err)
		} else if _, err := pair.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "gateway"}); err != nil {
			t.Errorf("%v: a host that trusts the new authority refuses the gateway: %v", c, err)
		}
		if out, err := prepare(args[:4]...); err != nil || strings.Contains(out, authority) || strings.Contains(out, renewal) {
			t.Errorf("%v: the run after it: %v:\n%s", c, err, out)
		}
		for _, left := range []string{"tls/*untold", "*/*.new"} {
			if files, err := filepath.Glob(filepath.Join(state, left)); err != nil || files != nil {
				t.Errorf("%v: %v is left behind (%v)", c, files, err)
			}
		}
	}
}

// A state whose authority lost its key, as one that was restored without it, goes on with the
// certificate that it has, and each run says what is missing. No run puts another authority into
// the place of one that hosts trust unless it is told to.
func TestPrepareReplacesNoAuthorityUntold(t *testing.T) {
	home, state, prepare := site(t)
	args := []string{"--home", home, "--state", state}
	if out, err := prepare(append(args, "--bootstrap", bootstrapFile)...); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if err := os.RemoveAll(filepath.Join(state, "ca")); err != nil {
		t.Fatal(err)
	}
	trusted, shown := read(t, filepath.Join(state, "tls/ca.pem")), read(t, filepath.Join(state, "tls/cert.pem"))
	same := func(when string) {
		t.Helper()
		if read(t, filepath.Join(state, "tls/ca.pem")) != trusted || read(t, filepath.Join(state, "tls/cert.pem")) != shown {
			t.Errorf("%s: the authority or the certificate is another one", when)
		}
	}
	if out, err := prepare(args...); err != nil || !strings.Contains(out, "ca/key.pem is missing") {
		t.Errorf("a run that needs no key: %v:\n%s", err, out)
	}
	same("a run that needs no key")
	if out, err := prepare(append(args, "--edge-host", "edge.example")...); err == nil || !strings.Contains(out, "--new-authority") {
		t.Errorf("a run that needs the key: %v:\n%s", err, out)
	}
	same("a run that needs the key")
	if out, err := prepare(append(args, "--edge-host", "edge.example", "--new-authority")...); err != nil || !strings.Contains(out, "The authority of the site is a new one") {
		t.Errorf("a run that is told to: %v:\n%s", err, out)
	}
	if read(t, filepath.Join(state, "tls/ca.pem")) == trusted || !certificateTakes(t, state, "edge.example") {
		t.Error("a run that is told to makes no new authority, or no certificate of it")
	}
	if out, err := prepare(args...); err != nil || strings.Contains(out, "authority of the site is") || strings.Contains(out, "is missing") {
		t.Errorf("the run after it: %v:\n%s", err, out)
	}
}

// The gateway reads its certificate again with the next listener file, which comes within a month,
// so a certificate is renewed 35 days before its end (ADR-068 decision 19).
func TestPrepareRenewsTheCertificateInTime(t *testing.T) {
	home, state, prepare := site(t)
	args := []string{"--home", home, "--state", state}
	if out, err := prepare(append(args, "--bootstrap", bootstrapFile)...); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	cert := filepath.Join(state, "tls/cert.pem")
	for _, days := range []string{"36", "34"} {
		writeCertificate(t, state, days, "DNS:gateway")
		old := read(t, cert)
		if out, err := prepare(args...); err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
		if renewed := read(t, cert) != old; renewed != (days == "34") {
			t.Errorf("a certificate that ends in %s days is made again: %t", days, renewed)
		}
	}
}

// A run that is cut off at any of its moves leaves a state that the next run finishes: the key
// and the certificate belong together, and the certificate takes the hosts of that run, or keeps
// those that it has where the run names none.
func TestPrepareAfterARunThatWasCutOff(t *testing.T) {
	for _, cut := range []string{"key.pem", "cert.pem", "hosts"} {
		for _, again := range [][]string{{"--edge-host", "edge.example"}, nil} {
			home, state, prepare := site(t)
			cutsOff(t, home)
			args := []string{"--home", home, "--state", state}
			t.Setenv("CUT_OFF_AT", "")
			first := append(slices.Clone(args), "--bootstrap", bootstrapFile)
			if again == nil {
				first = append(first, "--edge-host", "edge.example")
			}
			if out, err := prepare(first...); err != nil {
				t.Fatalf("%v:\n%s", err, out)
			}
			if again == nil { // the run is a renewal with the hosts of the one before
				writeCertificate(t, state, "20", "DNS:gateway,DNS:localhost,IP:127.0.0.1,DNS:edge.example")
			}
			t.Setenv("CUT_OFF_AT", cut)
			if out, err := prepare(append(slices.Clone(args), again...)...); err == nil {
				t.Errorf("%s, %q: the run was not cut off:\n%s", cut, again, out)
			}
			t.Setenv("CUT_OFF_AT", "")
			for range 2 {
				if out, err := prepare(append(slices.Clone(args), again...)...); err != nil {
					t.Fatalf("%s, %q: %v:\n%s", cut, again, err, out)
				}
				if _, err := tls.LoadX509KeyPair(filepath.Join(state, "tls/cert.pem"), filepath.Join(state, "tls/key.pem")); err != nil {
					t.Errorf("%s, %q: %v", cut, again, err)
				}
				if !strings.HasPrefix(read(t, filepath.Join(state, "refs/gateway-ca")), read(t, filepath.Join(state, "tls/ca.pem"))) {
					t.Errorf("%s, %q: the kernel refuses the certificate of the gateway", cut, again)
				}
				if !certificateTakes(t, state, "edge.example") || !certificateTakes(t, state, "gateway") {
					t.Errorf("%s, %q: the certificate does not name its hosts", cut, again)
				}
			}
		}
	}
}

// The run after one that was cut off says that the certificate is a new one, wherever the one
// before ended once it had begun to write it, and the run after that says nothing.
func TestPrepareTellsOfTheCertificateOfARunCutOff(t *testing.T) {
	const notice = "--force-recreate gateway"
	for _, cut := range []string{"key.pem", "cert.pem", "hosts", "aiops.patch.yml", ".env"} {
		home, state, prepare := site(t)
		cutsOff(t, home)
		args := []string{"--home", home, "--state", state, "--edge-host", "edge.example"}
		t.Setenv("CUT_OFF_AT", "")
		if out, err := prepare("--home", home, "--state", state, "--bootstrap", bootstrapFile); err != nil || strings.Contains(out, notice) {
			t.Fatalf("the first run: %v:\n%s", err, out)
		}
		t.Setenv("CUT_OFF_AT", cut)
		if out, err := prepare(args...); err == nil || strings.Contains(out, notice) {
			t.Errorf("%s: the run was not cut off:\n%s", cut, out)
		}
		t.Setenv("CUT_OFF_AT", "")
		for _, told := range []bool{true, false} {
			if out, err := prepare(args...); err != nil || strings.Contains(out, notice) != told {
				t.Errorf("%s: %v, and the notice is not there as it should be (%t):\n%s", cut, err, told, out)
			}
		}
		for _, left := range []string{"*.new", "untold"} {
			if files, err := filepath.Glob(filepath.Join(state, "tls", left)); err != nil || files != nil {
				t.Errorf("%s: %v is left behind (%v)", cut, files, err)
			}
		}
	}
}

// prepare.sh writes the certificate of the listener that the gateway reads through: the pair is a
// reference of the kernel alone, and the gateway sees the authority without the key. It is
// renewed with 35 days left, since the gateway reads a file of a certificate again with the next
// listener file, which comes within a month (ADR-068 decisions 18 and 19). The authority of a
// renewal holds the certificate before it too, so a gateway that reads it first still takes the
// kernel.
func TestPrepareWritesTheCertificateOfTheKernel(t *testing.T) {
	home, state, prepare := site(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := prepare(append([]string{"--home", home, "--state", state}, args...)...)
		if err != nil {
			t.Fatalf("%q: %v:\n%s", args, err, out)
		}
		return out
	}
	file := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(state, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	verifies := func(cert string) error {
		block, _ := pem.Decode([]byte(cert))
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(file("tls/edge-ca.pem")))
		_, err = c.Verify(x509.VerifyOptions{Roots: roots, DNSName: "kernel"})
		return err
	}
	pair := func() {
		t.Helper()
		if _, err := tls.X509KeyPair([]byte(file("refs/edge-cert")), []byte(file("refs/edge-key"))); err != nil {
			t.Error(err)
		}
		if err := verifies(file("refs/edge-cert")); err != nil {
			t.Errorf("the gateway refuses the kernel: %v", err)
		}
	}
	const notice = "--force-recreate kernel gateway"
	if out := run("--bootstrap", bootstrapFile); strings.Contains(out, notice) {
		t.Errorf("the first run tells of a renewal:\n%s", out)
	}
	pair()
	if verifies(file("tls/cert.pem")) == nil {
		t.Error("the certificate of the gateway passes for that of the kernel")
	}
	first := file("refs/edge-cert")
	if out := run("--edge-host", "edge.example"); file("refs/edge-cert") != first || strings.Contains(out, notice) {
		t.Errorf("another host of the gateway changes the certificate of the kernel:\n%s", out)
	}
	for _, days := range []string{"36", "34"} {
		selfSigned(t, filepath.Join(state, "refs/edge-key"), filepath.Join(state, "refs/edge-cert"), days, "DNS:kernel")
		old := file("refs/edge-cert")
		if err := os.WriteFile(filepath.Join(state, "tls/edge-ca.pem"), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		out := run()
		if renewed := file("refs/edge-cert") != old; renewed != (days == "34") || renewed != strings.Contains(out, notice) {
			t.Errorf("with %s days left: renewed %t:\n%s", days, renewed, out)
		}
		pair()
		if err := verifies(old); err != nil {
			t.Errorf("the authority does not take the certificate that the kernel still shows: %v", err)
		}
	}
	// A run that is cut off leaves an authority that takes what the kernel shows, and the next
	// run finishes the renewal and tells of it.
	cutsOff(t, home)
	for _, cut := range []string{"edge-ca.pem", "edge-key", "edge-cert"} {
		t.Setenv("CUT_OFF_AT", "")
		selfSigned(t, filepath.Join(state, "refs/edge-key"), filepath.Join(state, "refs/edge-cert"), "20", "DNS:kernel")
		old := file("refs/edge-cert")
		if err := os.WriteFile(filepath.Join(state, "tls/edge-ca.pem"), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CUT_OFF_AT", cut)
		if out, err := prepare("--home", home, "--state", state); err == nil {
			t.Errorf("%s: the run was not cut off:\n%s", cut, out)
		}
		if err := verifies(old); err != nil {
			t.Errorf("%s: the authority of a run cut off: %v", cut, err)
		}
		t.Setenv("CUT_OFF_AT", "")
		for _, told := range []bool{true, false} {
			if out := run(); strings.Contains(out, notice) != told {
				t.Errorf("%s: the notice is not there as it should be (%t):\n%s", cut, told, out)
			}
			pair()
		}
		for _, dir := range []string{"tls", "refs"} {
			if files, err := filepath.Glob(filepath.Join(state, dir, "*.new")); err != nil || files != nil {
				t.Errorf("%s: %v is left behind (%v)", cut, files, err)
			}
		}
	}
}

// cutsOff puts an mv in the path of the runs of prepare.sh for home that kills the script
// where it is to write the file that CUT_OFF_AT names.
func cutsOff(t *testing.T, home string) {
	t.Helper()
	mv := "#!/bin/sh\nfor last; do :; done\nif [ \"${last##*/}\" = \"$CUT_OFF_AT\" ]; then kill -9 $PPID; exit 1; fi\nPATH=/usr/bin:/bin exec mv \"$@\"\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(home), "bin", "mv"), []byte(mv), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A state with no file of hosts keeps its certificate, whose names are then the hosts of the
// run before.
func TestPrepareWithNoFileOfHosts(t *testing.T) {
	home, state, prepare := site(t)
	run := func(args ...string) {
		t.Helper()
		if out, err := prepare(append([]string{"--home", home, "--state", state}, args...)...); err != nil {
			t.Fatalf("%q: %v:\n%s", args, err, out)
		}
	}
	run("--bootstrap", bootstrapFile, "--edge-host", "edge.example", "--edge-host", "192.0.2.7")
	if err := os.Remove(filepath.Join(state, "tls/hosts")); err != nil {
		t.Fatal(err)
	}
	before := read(t, filepath.Join(state, "tls/cert.pem"))
	run()
	run("--edge-host", "edge.example", "--edge-host", "192.0.2.7")
	if read(t, filepath.Join(state, "tls/cert.pem")) != before {
		t.Error("the certificate is made again for the hosts that it has")
	}
	if run("--edge-host", "other.example"); !certificateTakes(t, state, "other.example") || certificateTakes(t, state, "edge.example") {
		t.Error("the certificate does not take the hosts of a later run")
	}
}

// certificateTakes says whether the certificate of the state directory names host.
func certificateTakes(t *testing.T, state, host string) bool {
	t.Helper()
	block, _ := pem.Decode([]byte(read(t, filepath.Join(state, "tls/cert.pem"))))
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert.VerifyHostname(host) == nil
}

// writeCertificate writes a key and a certificate of names into the state directory that the
// authority of the site signed and that end in so many days.
func writeCertificate(t *testing.T, state, days, names string) {
	t.Helper()
	selfSigned(t, filepath.Join(state, "tls/key.pem"), filepath.Join(state, "tls/cert.pem"), days, names,
		"-CA", filepath.Join(state, "tls/ca.pem"), "-CAkey", filepath.Join(state, "ca/key.pem"))
}

func selfSigned(t *testing.T, key, cert, days, names string, more ...string) {
	t.Helper()
	old := exec.Command("openssl", append([]string{"req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", days, "-subj", "/CN=old",
		"-addext", "subjectAltName=" + names, "-keyout", key, "-out", cert}, more...)...)
	if out, err := old.CombinedOutput(); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

// patches are the patch of the kernel for each profile that has a compose file.
var patches = map[string]string{"dev": "config/kernel.patch.yml", "self-host-full": "self-host-full/kernel.patch.yml"}

// The kernel renders the gateway at the path that the proxy reads, and the two rows of aiops-stack
// that read its internal listener check its certificate by the reference that prepare.sh writes.
func TestTheKernelRendersTheGateway(t *testing.T) {
	for profile, patch := range patches {
		t.Run(profile, func(t *testing.T) { rendersTheGateway(t, profile, patch) })
	}
}

func rendersTheGateway(t *testing.T, profile, patch string) {
	c, warnings, err := boot.Compose(boot.Sources{Profile: profile, Home: dist.Shipped(), Bundles: dist.Shipped(),
		Patches: []boot.File{{FS: os.DirFS(compose), Path: patch}}}, boot.Options{Server: true})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%v %v", err, warnings)
	}
	rows := map[string]boot.ComposedRow{}
	for _, r := range c.Rows {
		rows[r.ID] = r
	}
	for _, id := range []string{"dialer-guarded", "auth", "auth-endpoints", "auth-keys", "gateway-renderer", "fleet", "fleet-agentapi", "fleet-sweeper", "stack-provisioning", "fleet-composer"} {
		if r := rows[id]; r.Plugin != "aiops/"+id || !r.Enabled {
			t.Errorf("the row %s is %+v", id, r)
		}
	}
	for id, want := range map[string]map[string]string{"gateway-renderer": {"ca": "gateway-ca"}, "auth-endpoints": {"edgeUrl": "edge-url"}, "stack-provisioning": {"ca": "gateway-ca", "gateway": "https://gateway:8444"},
		"metrics-query-http": {"ca": "gateway-ca", "endpoint": "metrics-query-url", "auth": "service-token"}, "logs-query-http": {"ca": "gateway-ca", "endpoint": "logs-query-url", "auth": "service-token"},
		"tool-traces-query": {"ca": "gateway-ca", "endpoint": "traces-query-url", "auth": "service-token", "pillars": "incident"}} {
		got := map[string]string{}
		for _, f := range rows[id].Config.Map {
			if f.Key == "alertRouter" { // of the site with an alert router
				said := map[string]string{}
				for _, x := range f.Value.Map {
					said[x.Key] = x.Value.Str + x.Value.Ref.Name
				}
				if profile != "self-host-full" || !maps.Equal(said, map[string]string{"ingest": "http://alert-path:8080/v1/ingest/signal-ingest-alert-webhook", "platformHealth": "platform-health"}) {
					t.Errorf("the alert router of a tenant is told %v", said)
				}
				continue
			}
			got[f.Key] = f.Value.Str + f.Value.Ref.Name
			for _, x := range f.Value.Map {
				got[f.Key] += x.Value.Str
			}
			for _, x := range f.Value.List {
				got[f.Key] += x.Str
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("the config of %s is %v, want %v", id, got, want)
		}
	}
	row, err := gatewayrenderer.Plugin.Decode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "§{AIOPS_STATE}/gateway:" + row.(*gatewayrenderer.Config).Dir; !slices.Contains(texts(services(t)["kernel"]["volumes"]), want) {
		t.Errorf("the kernel does not mount %s", want)
	}
}

// The patch that prepare.sh hands the kernel applies to a row of the profile, and opens the
// listener of the gateway's routes and that of the API alone.
func TestTheKernelPatchOpensTheListeners(t *testing.T) {
	for profile, patch := range patches {
		t.Run(profile, func(t *testing.T) { opensTheListeners(t, profile, patch) })
	}
}

func opensTheListeners(t *testing.T, profile, patch string) {
	c, warnings, err := boot.Compose(boot.Sources{Profile: profile, Home: dist.Shipped(), Bundles: dist.Shipped(),
		Patches: []boot.File{{FS: os.DirFS(compose), Path: patch}}}, boot.Options{Server: true})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%v %v", err, warnings)
	}
	for _, r := range c.Rows {
		if r.ID != "http-server" {
			continue
		}
		listen := map[string]string{}
		for _, f := range r.Config.Map {
			for _, l := range f.Value.Map {
				listen[f.Key+"."+l.Key] = l.Value.Str + l.Value.Ref.Name
			}
		}
		want := map[string]string{"listen.public": "0.0.0.0:8080", "listen.internal": "kernel-admin:8081", "listen.edge": "0.0.0.0:8082",
			"tls.cert": "edge-cert", "tls.key": "edge-key"}
		if !maps.Equal(listen, want) {
			t.Errorf("the listeners are %v, want %v", listen, want)
		}
		return
	}
	t.Errorf("%s has no row http-server", profile)
}

func TestPrepareRefuses(t *testing.T) {
	home, state, prepare := site(t)
	good := []string{"--home", home, "--state", state, "--bootstrap", bootstrapFile}
	for name, args := range map[string][]string{
		"no home":           {"--state", state, "--bootstrap", bootstrapFile},
		"no bootstrap file": good[:4],
		"a relative state":  {"--home", home, "--state", "state", "--bootstrap", bootstrapFile},
		"a colon":           {"--home", home, "--state", state + ":x", "--bootstrap", bootstrapFile},
		"a tag":             append(slices.Clone(good), "--image", "registry.example/site/aiops:1"),
		"an image layout":   append(slices.Clone(good), "--image", "/srv/build/image@sha256:"+strings.Repeat("ab", 32)),
		"a host of a shell": append(slices.Clone(good), "--edge-host", "$(id)"),
		"an unknown flag":   append(slices.Clone(good), "--force"),
	} {
		if out, err := prepare(args...); err == nil || !strings.HasPrefix(out, "prepare.sh: ") {
			t.Errorf("%s: %v:\n%s", name, err, out)
		}
		if _, err := os.Stat(state); err == nil {
			t.Errorf("%s: the state directory is written", name)
		}
	}
	if err := os.MkdirAll(filepath.Join(state, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := prepare(good...); err == nil {
		t.Errorf("a directory that prepare.sh did not write is taken:\n%s", out)
	}
}
