// SPDX-License-Identifier: Apache-2.0

// Package unit renders the unit files of a remote plugin under remote/units/<plugin id>/
// of a home (ADR-047 decisions 31 and 46, the note of 2026-12-07 at decision 31; ADR-063
// decision 25; G3-D19): compose.yaml, the compose fragment, written by the encoder of
// go.yaml.in/yaml/v3 from a fixed structure; <unit name>.service, the systemd unit for
// Docker; and podman/<unit name>.service, the systemd unit for the rootless Podman of the
// site user, each written by an encoder of systemd's syntax. No value is spliced into a
// text, and nothing of an artifact but its three inputs reaches a file. Install, the
// byte comparison of plugin start and the throwaway home of plugin verify all render
// through it (ADR-061 decision 65). It is pure: it reads and writes nothing.
package unit

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The fixed values of every unit (ADR-047 decisions 30 and 32; ADR-041 decision 23).
const (
	user     = "65532:65532"     // the user of the unit, never the artifact's
	identity = "/aiops/identity" // where the directory of the instance is bound
	listen   = "0.0.0.0:7443"    // the one port of the instance, on its one network
)

// Input is what a unit is rendered from: the three inputs that ADR-063 decision 25 lets
// an artifact give a unit, the plugin id, the image reference by digest
// (<registry>/<repository>@sha256:<hex>) and the words of entrypoint; the absolute path
// of remote/instances/<id>/ of the home; and the uid and gid of the site user.
type Input struct {
	ID, Image, Entrypoint string
	Instance              string
	UID, GID              int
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
// remote/units/<plugin id>/. The uid 65532 of the site user is refused: under a mapping
// that changes no uid the instance would run as the site user (ADR-047 decision 30).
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
	return map[string][]byte{"compose.yaml": compose, name + ".service": docker(name, in, words), "podman/" + name + ".service": podman(name, in, words)}, nil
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
		Environment   map[string]string `yaml:"environment"`
		Volumes       []volume          `yaml:"volumes"`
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
		DriverOpts map[string]string `yaml:"driver_opts"`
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
// the others as its command; and one network of the unit name. Compose interpolates every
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

// run returns the words of the command line that runs the instance with the program
// prog, in the forms of rows N-UNIT and P4-UNIT: the bind in the --mount form with no
// label option and never Z, the first word of entrypoint as --entrypoint, and the later
// words after the image reference, where the parse of the flags has stopped.
func run(prog, name string, in Input, words []string) []string {
	var mount strings.Builder
	w := csv.NewWriter(&mount)
	_ = w.Write([]string{"type=bind", "src=" + in.Instance, "dst=" + identity, "readonly"})
	w.Flush()
	return append([]string{prog, "run", "--rm", "--name", name, "--network", name, "--user", user, "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--env", "AIOPS_REMOTE_LISTEN=" + listen, "--env", "AIOPS_REMOTE_CREDENTIALS=" + identity,
		"--mount", strings.TrimSuffix(mount.String(), "\n"), "--entrypoint", words[0], in.Image}, words[1:]...)
}

// docker writes <unit name>.service, the unit of the system's service manager that runs
// the instance through docker (ADR-047 decision 31, row N-UNIT).
func docker(name string, in Input, words []string) []byte {
	return unitFile(
		section{"Unit", [][2]string{{"Description", "The instance of the remote plugin " + in.ID}, {"Requires", "docker.service"}, {"After", "docker.service"}}},
		section{"Service", [][2]string{
			{"ExecStartPre", "-" + line("docker", "network", "create", "--internal", "--ipv6=false", "-o", "com.docker.network.bridge.gateway_mode_ipv4=isolated",
				"-o", "com.docker.network.bridge.gateway_mode_ipv6=isolated", name)},
			{"ExecStartPre", line("sh", "-c", strings.ReplaceAll(dockerCheck, "NAME", name))},
			{"ExecStart", line(run("docker", name, in, words)...)},
			{"ExecStop", line("docker", "stop", name)}}},
		section{"Install", [][2]string{{"WantedBy", "multi-user.target"}}})
}

// podman writes podman/<unit name>.service, the unit that runs the instance on the
// rootless Podman of the site user (ADR-047 decisions 68, 70 and 71, row P4-UNIT).
func podman(name string, in Input, words []string) []byte {
	uid, gid := strconv.Itoa(in.UID), strconv.Itoa(in.GID)
	return unitFile(
		section{"Unit", [][2]string{{"Description", "The instance of the remote plugin " + in.ID}, {"Requires", "user@" + uid + ".service"}, {"After", "user@" + uid + ".service"}}},
		section{"Service", [][2]string{{"User", uid}, {"Group", gid}, {"Environment", "XDG_RUNTIME_DIR=/run/user/" + uid},
			{"ExecStartPre", "-" + line("podman", "network", "create", "--internal", name)},
			{"ExecStartPre", line("sh", "-c", strings.ReplaceAll(podmanCheck, "NAME", name))},
			{"ExecStart", line(run("podman", name, in, words)...)},
			{"ExecStop", line("podman", "stop", name)}}},
		section{"Install", [][2]string{{"WantedBy", "multi-user.target"}}})
}

// section is one section of a unit file: its name and its settings in order.
type section struct {
	name     string
	settings [][2]string
}

// unitFile writes the sections in systemd's syntax. Every value is one line: a setting
// value is written whole, and a command line through line.
func unitFile(ss ...section) []byte {
	var b bytes.Buffer
	for _, s := range ss {
		fmt.Fprintf(&b, "[%s]\n", s.name)
		for _, kv := range s.settings {
			fmt.Fprintf(&b, "%s=%s\n", kv[0], kv[1])
		}
	}
	return b.Bytes()
}

// line writes a command line of systemd (systemd.service(5), "Command lines";
// systemd.syntax(7), "Quoting"): each word as it stands where it holds only letters,
// digits and _ . / - : = @ , +, and otherwise in double quotes, in which \ and " are
// escaped with \ and a control character as \xNN; in every word $ is written $$ and %
// is written %%, so no variable and no specifier is substituted (ADR-048 decision 41).
// The first word is a bare program, which systemd finds by its search path.
func line(words ...string) string {
	out := make([]string, len(words))
	for i, w := range words {
		w = strings.NewReplacer("$", "$$", "%", "%%").Replace(w)
		plain := w != "" && strings.IndexFunc(w, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./-:=@,+", r))
		}) < 0
		if plain {
			out[i] = w
			continue
		}
		var q strings.Builder
		q.WriteByte('"')
		for _, c := range []byte(w) {
			switch {
			case c == '\\' || c == '"':
				q.WriteByte('\\')
				q.WriteByte(c)
			case c < 0x20 || c == 0x7f:
				fmt.Fprintf(&q, `\x%02x`, c)
			default:
				q.WriteByte(c)
			}
		}
		q.WriteByte('"')
		out[i] = q.String()
	}
	return strings.Join(out, " ")
}
