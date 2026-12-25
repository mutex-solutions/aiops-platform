// SPDX-License-Identifier: Apache-2.0

// Package unit renders the unit files of a remote plugin under remote/units/<plugin id>/
// of a home (ADR-047 decisions 31 and 46, the note of 2026-12-07 at decision 31; ADR-063
// decision 25; G3-D19): compose.yaml, the compose fragment, written by the encoder of
// go.yaml.in/yaml/v3 from a fixed structure; <unit name>.service, the systemd unit for
// Docker; and podman/<unit name>.service, the systemd unit for the rootless Podman of the
// site user, each written by unitfile, an encoder of systemd's syntax. No value is spliced
// into a text, and nothing of an artifact but its three inputs reaches a file. Install, the
// byte comparison of plugin start and the throwaway home of plugin verify all render
// through it (ADR-061 decision 65). It is pure: it reads and writes nothing.
package unit

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unitfile"
	"go.yaml.in/yaml/v3"
)

// The fixed values of every unit (ADR-047 decisions 30 and 32; ADR-041 decision 23).
const (
	user     = "65532:65532"     // the user of the unit, never the artifact's
	identity = "/aiops/identity" // where the directory of the instance is bound
	listen   = "0.0.0.0:7443"    // the one port of the instance, on its one network

	proxyURL  = "http://egress:3128"  // the proxy of the allow-list, as the instance dials it
	noForward = "net.ipv4.ip_forward" // 0 in the proxy: it relays connections and routes no packet
)

// Input is what a unit is rendered from: the three inputs that ADR-063 decision 25 lets
// an artifact give a unit, the plugin id, the image reference by digest
// (<registry>/<repository>@sha256:<hex>) and the words of entrypoint; the absolute path
// of remote/instances/<id>/ of the home; and the uid and gid of the site user.
type Input struct {
	ID, Image, Entrypoint string
	Instance              string
	UID, GID              int
	Egress                *Egress // nil for a manifest that lists no network entry
}

// Egress is the network allow-list of a unit whose manifest lists network entries
// (ADR-047, addition of 2026-12-23): the aiops image by digest, which runs aiops egress in
// a second container, the only one with a route out; the <host>:<port> that it admits;
// and the ranges in which it dials no address.
type Egress struct {
	Image         string
	Allow, Refuse []string
}

// Proxy is the name of the container of the allow-list of the unit name, and of the one
// routed network, which holds that container alone. It is longer than a DNS label, and the
// instance finds the proxy by the alias egress of the network of the unit.
func Proxy(name string) string { return name + "-egress" }

// command is what runs in the container of the allow-list, its entrypoint first.
func (e Egress) command() []string {
	out := []string{"/aiops", "egress", "--listen", "0.0.0.0:3128"}
	for _, a := range e.Allow {
		out = append(out, "--allow", a)
	}
	for _, r := range e.Refuse {
		out = append(out, "--refuse", r)
	}
	return out
}

// Name returns the unit name of the plugin id (ADR-047 decision 46): remote-plugin-, then
// <owner>--<name> cut to its first 32 bytes with any hyphen at its end removed, then -
// and the first 16 hexadecimal digits of the SHA-256 of the id; at most 63 bytes, one
// DNS label.
func Name(id string) string {
	base := strings.Replace(id, "/", "--", 1)
	if len(base) > 32 {
		base = base[:32]
	}
	sum := sha256.Sum256([]byte(id))
	return "remote-plugin-" + strings.TrimRight(base, "-") + "-" + hex.EncodeToString(sum[:])[:16]
}

// Render returns the three files of the unit of in, by slash path under
// remote/units/<plugin id>/, and with an allow-list the two unit files of its proxy. The
// uid 65532 of the site user is refused: under a mapping that changes no uid the instance
// would run as the site user (ADR-047 decision 30).
func Render(in Input) (map[string][]byte, error) {
	words := strings.Fields(in.Entrypoint)
	switch {
	case in.UID == 65532:
		return nil, fmt.Errorf("the site user has the uid 65532, the user %s of every unit, so its instance would run as the site user (ADR-047 decision 30)", user)
	case len(words) == 0:
		return nil, fmt.Errorf("%s has no entrypoint", in.ID)
	}
	name := Name(in.ID)
	compose, err := fragment(name, in, words)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{"compose.yaml": compose}
	for dir, e := range map[string]engine{"": dockerEngine(), "podman/": podmanEngine(in)} {
		out[dir+name+".service"] = e.instance(name, in, words)
		if in.Egress != nil {
			out[dir+Proxy(name)+".service"] = e.proxy(name, in)
		}
	}
	return out, nil
}

// The compose fragment, in the form of row 7 of ADR-047 decision 39.
type (
	composeFile struct {
		Name     string             `yaml:"name"`
		Services map[string]service `yaml:"services"`
		Networks map[string]network `yaml:"networks"`
	}
	service struct {
		ContainerName string            `yaml:"container_name"`
		Image         string            `yaml:"image"`
		Entrypoint    []string          `yaml:"entrypoint,flow"`
		Command       []string          `yaml:"command,omitempty,flow"`
		User          quoted            `yaml:"user"`
		CapDrop       []string          `yaml:"cap_drop,flow"`
		SecurityOpt   []string          `yaml:"security_opt,flow"`
		Environment   map[string]string `yaml:"environment,omitempty"`
		Sysctls       map[string]string `yaml:"sysctls,omitempty"`
		Volumes       []volume          `yaml:"volumes,omitempty"`
		Networks      []string          `yaml:"networks,flow"`
	}
	volume struct {
		Type     string `yaml:"type"`
		Source   string `yaml:"source"`
		Target   string `yaml:"target"`
		ReadOnly bool   `yaml:"read_only"`
		Bind     struct {
			CreateHostPath bool `yaml:"create_host_path"`
		} `yaml:"bind"`
	}
	network struct {
		Name       string            `yaml:"name"`
		Driver     string            `yaml:"driver"`
		Internal   bool              `yaml:"internal"`
		EnableIPv6 bool              `yaml:"enable_ipv6"`
		DriverOpts map[string]string `yaml:"driver_opts,omitempty"`
	}
)

// quoted is a string that the encoder writes in double quotes, as the recorded fragment
// writes the user, so that no reader of YAML takes it for a number.
type quoted string

func (q quoted) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: string(q)}, nil
}

// fragment writes compose.yaml: a project named by the unit name, so that a/x and b/x
// never share one; one service, the instance, with the first word as its entrypoint and
// the others as its command; and one network of the unit name. With an allow-list the
// proxy is a second service, whose name egress is its alias, on the network of the unit and
// on the routed one, and the instance is told of it in HTTPS_PROXY. Compose interpolates every
// string, so each $ is written $$ (ADR-048 decision 41).
func fragment(name string, in Input, words []string) ([]byte, error) {
	esc := func(s string) string { return strings.ReplaceAll(s, "$", "$$") }
	all := func(ss []string) []string {
		var out []string
		for _, s := range ss {
			out = append(out, esc(s))
		}
		return out
	}
	v := volume{Type: "bind", Source: esc(in.Instance), Target: identity, ReadOnly: true}
	f := composeFile{Name: name,
		Services: map[string]service{"instance": {ContainerName: name, Image: esc(in.Image), Entrypoint: all(words[:1]), Command: all(words[1:]),
			User: user, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
			Environment: map[string]string{"AIOPS_REMOTE_LISTEN": listen, "AIOPS_REMOTE_CREDENTIALS": identity},
			Volumes:     []volume{v}, Networks: []string{"unit"}}},
		Networks: map[string]network{"unit": {Name: name, Driver: "bridge", Internal: true,
			DriverOpts: map[string]string{"com.docker.network.bridge.gateway_mode_ipv4": "isolated", "com.docker.network.bridge.gateway_mode_ipv6": "isolated"}}}}
	if in.Egress != nil {
		f.Services["instance"].Environment["HTTPS_PROXY"] = proxyURL
		cmd := all(in.Egress.command())
		f.Services["egress"] = service{ContainerName: Proxy(name), Image: esc(in.Egress.Image), Entrypoint: cmd[:1], Command: cmd[1:],
			User: user, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
			Sysctls: map[string]string{noForward: "0"}, Networks: []string{"unit", "routed"}}
		f.Networks["routed"] = network{Name: Proxy(name), Driver: "bridge"}
	}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	err := e.Encode(f)
	if err == nil {
		err = e.Close()
	}
	return b.Bytes(), err
}

// The checks that a unit makes of the network of its name before it runs the instance:
// on Docker the line of row N-UNIT, a bridge network that is internal, has IPv6 off,
// exactly the two gateway-mode options and no gateway (ADR-047 decision 50); on Podman
// the line of row P4-UNIT, the fields of decision 68 on a rootless runtime with netavark.
const (
	dockerCheck = `r=$(docker network inspect --format '{{.Driver}}/{{.Internal}}/{{.EnableIPv6}}/{{range $k, $v := .Options}}{{$k}}={{$v}};{{end}}/{{range .IPAM.Config}}{{if .Gateway.IsValid}}{{.Gateway}}{{end}}{{end}}' NAME); ` +
		`[ "$r" = "bridge/true/false/com.docker.network.bridge.gateway_mode_ipv4=isolated;com.docker.network.bridge.gateway_mode_ipv6=isolated;/" ] || { echo "network NAME is not the network of the unit: $r"; exit 1; }`
	podmanCheck = `r="$(podman info --format {{.Host.Security.Rootless}}/{{.Host.NetworkBackend}}) $(podman network inspect --format "{{.Driver}}/{{.Internal}}/{{.IPv6Enabled}}/{{.DNSEnabled}}/{{len .Subnets}}/{{.Options}}" NAME)"; ` +
		`[ "$r" = "true/netavark bridge/true/false/true/1/map[]" ] || { echo "network NAME is not the network of the unit: $r"; exit 1; }`
)

// routedCheck is the check of the routed network of a proxy, with what each runtime reports
// where it holds; %s is the program.
const routedCheck = `r=$(%s network inspect --format '{{.Driver}}/{{.Internal}}/{{.%s}}' NAME); ` +
	`[ "$r" = "bridge/false/false" ] || { echo "network NAME is not the routed network of the unit: $r"; exit 1; }`

// engine is what a unit file holds of its runtime: the unit of the service manager that it
// needs, its settings, and the creation and the check of the two networks.
type engine struct {
	prog, needs     string
	settings        [][2]string
	create, routed  []string
	check, checkOut string
}

// dockerEngine is the unit that runs docker (ADR-047 decision 31, row N-UNIT).
func dockerEngine() engine {
	return engine{prog: "docker", needs: "docker.service",
		create: []string{"--internal", "--ipv6=false", "-o", "com.docker.network.bridge.gateway_mode_ipv4=isolated", "-o", "com.docker.network.bridge.gateway_mode_ipv6=isolated"},
		routed: []string{"--ipv6=false"}, check: dockerCheck, checkOut: fmt.Sprintf(routedCheck, "docker", "EnableIPv6")}
}

// podmanEngine is the unit that runs the rootless Podman of the site user (ADR-047
// decisions 68, 70 and 71, row P4-UNIT).
func podmanEngine(in Input) engine {
	uid := strconv.Itoa(in.UID)
	return engine{prog: "podman", needs: "user@" + uid + ".service",
		settings: [][2]string{{"User", uid}, {"Group", strconv.Itoa(in.GID)}, {"Environment", "XDG_RUNTIME_DIR=/run/user/" + uid}},
		create:   []string{"--internal"}, check: podmanCheck, checkOut: fmt.Sprintf(routedCheck, "podman", "IPv6Enabled")}
}

// network returns the settings that make a network where it is absent and check it.
func (e engine) network(name string, create []string, check string) [][2]string {
	return [][2]string{{"ExecStartPre", "-" + unitfile.Line(slices.Concat([]string{e.prog, "network", "create"}, create, []string{name})...)},
		{"ExecStartPre", unitfile.Line("sh", "-c", strings.ReplaceAll(check, "NAME", name))}}
}

// run returns the settings that run and stop the container name, in the forms of rows
// N-UNIT and P4-UNIT: its networks, the user, no capability and no gain of privilege, and
// more, what this container has beside; the first word of words as --entrypoint, and the
// later words after the image reference, where the parse of the flags has stopped.
func (e engine) run(name string, networks, more []string, image string, words []string) [][2]string {
	args := slices.Concat([]string{e.prog, "run", "--rm", "--name", name}, networks,
		[]string{"--user", user, "--cap-drop", "ALL", "--security-opt", "no-new-privileges"}, more, []string{"--entrypoint", words[0], image}, words[1:])
	return [][2]string{{"ExecStart", unitfile.Line(args...)}, {"ExecStop", unitfile.Line(e.prog, "stop", name)}}
}

// instance writes <unit name>.service, the unit of the system's service manager that runs
// the instance, with the bind in the --mount form with no label option and never Z. With
// an allow-list it starts the unit of the proxy first.
func (e engine) instance(name string, in Input, words []string) []byte {
	var mount strings.Builder
	w := csv.NewWriter(&mount)
	_ = w.Write([]string{"type=bind", "src=" + in.Instance, "dst=" + identity, "readonly"})
	w.Flush()
	needs, env := e.needs, []string{"--env", "AIOPS_REMOTE_LISTEN=" + listen, "--env", "AIOPS_REMOTE_CREDENTIALS=" + identity}
	if in.Egress != nil {
		needs, env = needs+" "+Proxy(name)+".service", append(env, "--env", "HTTPS_PROXY="+proxyURL)
	}
	env = append(env, "--mount", strings.TrimSuffix(mount.String(), "\n"))
	return slices.Concat(
		unitfile.Section("Unit", [][2]string{{"Description", "The instance of the remote plugin " + in.ID}, {"Requires", needs}, {"After", needs}}),
		unitfile.Section("Service", slices.Concat(e.settings, e.network(name, e.create, e.check), e.run(name, []string{"--network", name}, env, in.Image, words))),
		unitfile.Section("Install", [][2]string{{"WantedBy", "multi-user.target"}}))
}

// proxy writes <unit name>-egress.service, the unit of the allow-list: the instance's unit
// pulls it in and stops and restarts it, so it has no Install section of its own.
func (e engine) proxy(name string, in Input) []byte {
	networks := []string{"--network", name, "--network-alias", "egress", "--network", Proxy(name)}
	return slices.Concat(
		unitfile.Section("Unit", [][2]string{{"Description", "The network allow-list of the remote plugin " + in.ID}, {"Requires", e.needs}, {"After", e.needs}, {"PartOf", name + ".service"}}),
		unitfile.Section("Service", slices.Concat(e.settings, e.network(name, e.create, e.check), e.network(Proxy(name), e.routed, e.checkOut),
			e.run(Proxy(name), networks, []string{"--sysctl", noForward + "=0"}, in.Egress.Image, in.Egress.command()))))
}
