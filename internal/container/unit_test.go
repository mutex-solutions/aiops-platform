// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The part Unit of the toolbox (ADR-061 decisions 47 and 48; ADR-047 decisions 30, 33,
// 36 to 38, 45, 50, 52 and 68 to 73; G3-D39). The T1 cases run Unit on a runtime that
// answers each program as Docker Engine 29.10.0 with Compose v5.8.1 and the rootless
// Podman 6.1.3 of the runs of ADR-047 answered it, in the fields that Unit reads: docker
// compose config of the fragment, docker container inspect and docker network inspect
// in their JSON forms, and on Podman the reads of podman info, podman container inspect,
// podman image inspect and podman network inspect.

const (
	caseID     = "acme/echo-remote"
	caseUnit   = "remote-plugin-acme--echo-remote-1076b3611030feea"
	caseDigest = "sha256:abababababababababababababababababababababababababababababababab"
	caseRef    = "registry.test/acme/echo-remote@" + caseDigest
	// classicID is the id of the image of caseRef, which the classic image store of Docker
	// reports as the image of a container in place of its manifest digest.
	classicID = "sha256:60562901533333ece430c3a23f941f1ff1f389503808ce499cf70816093b43b4"
)

// mount is a mount of a container as docker inspect reports it.
type mount struct {
	Type, Source, Destination string
	RW                        bool
}

// box is a container of the fake runtime.
type box struct {
	name, image, digest, user, project string
	// autoRemove is HostConfig.AutoRemove, the --rm that the docker run of a unit file
	// writes and the run of the fragment does not.
	autoRemove bool
	mounts     []mount
	networks   []string
	running    bool
	pid        int
	exitCode   int
	command    []string // Config.Cmd after its entrypoint /aiops, for the proxy of an allow-list
}

// net is a network of the fake runtime.
type fnet struct {
	internal, ipv6, dns bool
	driver, subnet      string
	options             map[string]string
}

// world is the fake runtime of a case: its containers and networks, what the service
// manager holds, and the commands that Unit ran.
type world struct {
	t        testing.TB
	home     string
	podman   bool
	rootful  bool
	systemd  bool // the service manager holds a unit of the unit name
	compose  bool // docker compose answers
	none     bool // no engine answers
	upUser   string
	boxes    []*box
	nets     map[string]*fnet
	calls    []string
	uid      int
	failStop bool
	held     bool // the runtime holds the image of the unit under its reference
	extra    bool // the fragment holds a second volume, which install does not render
	// fragBad: a value of the fragment that install does not render: "user", "type",
	// "source", "target" or "readonly"
	fragBad string
	// wrongName: the fragment names another unit for both its project and its container;
	// extraService: the fragment holds a second service, which install does not render
	wrongName, extraService bool
	// elsewhere: the unit that the service manager loads is another file than the one
	// that install rendered in the home, a site's of the same id
	elsewhere bool
	// sockRootful: the socket that docker and compose reach is rootful Podman, while
	// podman info, which reads the store of the user that runs it, reports rootless
	sockRootful bool
	// classic: Docker keeps the classic image store, whose container inspect reports the
	// id of the image and not its manifest digest
	classic bool
	// breakAfterUp: every read of a network fails once the fragment has run;
	// breakAfterConnect: it fails once the kernel container is connected;
	// failConnect: the connect of the kernel container fails
	breakAfterUp, breakAfterConnect, broken, failConnect bool
	// pullUnheld: docker pull leaves the image unheld, as a pull whose second check fails;
	// failImageRm: image rm fails
	pullUnheld, failImageRm bool
	// badFragment: docker compose config refuses the fragment, as it refuses a key that
	// its schema lacks
	badFragment bool
	// exitAfterUp: the exit status of the instance that the fragment starts, 0 for one
	// that keeps running
	exitAfterUp int
	// failUp, failStart: docker compose up or the service manager creates the instance of
	// the unit and then returns an error
	failUp, failStart bool
	ctx               context.Context // the context of Unit, the case's where nil
	// egress is the command of the second service of the fragment, the allow-list of a unit
	// whose manifest lists network entries, nil for none; proxyExit is the exit status with
	// which it ends at once, proxyBad edits the container that a run of it makes, and
	// fragProxy edits the service in the fragment
	egress    []string
	proxyExit int
	proxyBad  func(b *box)
	fragProxy func(s map[string]any)
	noProxy   bool // the service manager runs the instance and not its proxy
}

func newWorld(t testing.TB) *world { return newWorldIn(t, t.TempDir()) }

// newWorldIn is newWorld on the home named, which a case gives where the path matters,
// as one that holds a $.
func newWorldIn(t testing.TB, home string) *world {
	dir := filepath.Join(home, "remote", "units", "acme", "echo-remote")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "podman"), 0o700); err != nil {
		t.Fatal(err)
	}
	for f, text := range map[string]string{"compose.yaml": "name: " + caseUnit + "\n", caseUnit + ".service": "[Unit]\n", "podman/" + caseUnit + ".service": "[Unit]\nRequires=podman.socket\n"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(f)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &world{t: t, home: home, compose: true, nets: map[string]*fnet{}, uid: 165531, upUser: "65532:65532"}
}

// instance is the directory of the instance of the case.
func (w *world) instance() string {
	return filepath.Join(w.home, "remote", "instances", "acme", "echo-remote")
}

// kernel adds a running kernel container of the home on its store network, as the
// kernel starts on Docker and rootless Podman (ADR-064 decision 36 addition).
func (w *world) kernel(name string) *box {
	run := filepath.Join(w.home, "run")
	b := &box{name: name, image: "aiops", running: true, pid: 9, mounts: []mount{{"bind", w.home, w.home, false}, {"bind", run, run, true}}, networks: []string{"aiops-store-net"}}
	w.boxes = append(w.boxes, b)
	return b
}

func (w *world) box(name string) *box {
	i := slices.IndexFunc(w.boxes, func(b *box) bool { return b.name == name })
	if i < 0 {
		return nil
	}
	return w.boxes[i]
}

// unitNet is the network that the fragment makes.
func (w *world) unitNet() *fnet {
	if w.podman {
		return &fnet{internal: true, dns: true, driver: "bridge", subnet: "198.51.100.0/24", options: map[string]string{}}
	}
	return &fnet{internal: true, driver: "bridge", subnet: "203.0.113.0/24", options: map[string]string{
		"com.docker.network.bridge.gateway_mode_ipv4": "isolated", "com.docker.network.bridge.gateway_mode_ipv6": "isolated"}}
}

// members are the endpoints of the network n, as docker network inspect reports them:
// the running containers on it alone.
func (w *world) members(n string) map[string]any {
	m := map[string]any{}
	for i, b := range w.boxes {
		if b.running && slices.Contains(b.networks, n) {
			m[fmt.Sprintf("id%d", i)] = map[string]string{"Name": b.name}
		}
	}
	return m
}

func (w *world) exec(_ context.Context, c Cmd) ([]byte, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	w.calls = append(w.calls, line)
	a := c.Args
	switch {
	case w.none && c.Name == "docker":
		return nil, errors.New("exit status 1: Cannot connect to the Docker daemon at unix:///var/run/docker.sock")
	case line == "docker version --format {{json .Server}}":
		if w.podman {
			return []byte(podmanServer), nil
		}
		return []byte(dockerServer), nil
	case c.Name == "docker" && a[0] == "compose" && !w.compose:
		return nil, errors.New(`exit status 1: docker: 'compose' is not a docker command.`)
	case line == "docker compose version":
		return []byte("Docker Compose version v5.8.1\n"), nil
	case c.Name == "docker" && a[0] == "compose" && a[3] == "config" && w.badFragment:
		return nil, errors.New("exit status 15: validating compose.yaml: services.instance.usr false schema")
	case c.Name == "docker" && a[0] == "compose" && a[3] == "config":
		extra := ""
		if w.extra {
			extra = `,{"type":"bind","source":"/etc","target":"/host-etc"}`
		}
		// docker compose config writes every $ of the fragment as $$, the form that the
		// renderer escaped it to (ADR-048 decision 41).
		esc := func(v string) string { return strings.ReplaceAll(v, "$", "$$") }
		name, container := caseUnit, caseUnit
		if w.wrongName {
			name, container = "remote-plugin-acme--echo-remote-0000000000000000", "remote-plugin-acme--echo-remote-0000000000000000"
		}
		user, typ, source, target, ro := "65532:65532", "bind", esc(w.instance()), "/aiops/identity", "true"
		switch w.fragBad {
		case "user":
			user = "0:0"
		case "type":
			typ = "volume"
		case "source":
			source = esc(filepath.Join(filepath.Dir(w.home), "another-home", "remote", "instances", "acme", "echo-remote"))
		case "target":
			target = "/aiops/other"
		case "readonly":
			ro = "false"
		}
		services := fmt.Sprintf(`"instance":{"container_name":%q,"image":%q,"user":%q,"volumes":[{"type":%q,"source":%q,"target":%q,"read_only":%s}%s]}`,
			container, esc(caseRef), user, typ, source, target, ro, extra)
		if w.extraService {
			services += fmt.Sprintf(`,"extra":{"container_name":"extra","image":%q,"user":"65532:65532","volumes":[{"type":"bind","source":%q,"target":"/aiops/other","read_only":true}]}`,
				esc(caseRef), esc(w.instance()))
		}
		if w.egress != nil {
			services = strings.TrimSuffix(services, "}") + `,"networks":{"unit":null}}`
			x := map[string]any{"container_name": caseProxy, "image": caseProxyRef, "user": "65532:65532", "entrypoint": []string{"/aiops"},
				"command": w.egress, "networks": map[string]any{"unit": nil, "routed": nil}, "sysctls": map[string]string{"net.ipv4.ip_forward": "0"}}
			if w.fragProxy != nil {
				w.fragProxy(x)
			}
			b, _ := json.Marshal(x)
			return fmt.Appendf(nil, `{"name":%q,"services":{%s,"egress":%s},"networks":{"unit":{"name":%q},"routed":{"name":%q}}}`, name, services, b, name, caseProxy), nil
		}
		return fmt.Appendf(nil, `{"name":%q,"services":{%s}}`, name, services), nil
	case c.Name == "docker" && a[0] == "compose" && a[3] == "up":
		w.broken = w.breakAfterUp
		if w.nets[caseUnit] == nil {
			w.nets[caseUnit] = w.unitNet()
		}
		if b := w.box(caseUnit); b != nil && b.project == caseUnit {
			b.running, b.exitCode = w.exitAfterUp == 0, w.exitAfterUp
		} else {
			w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: w.upUser, project: caseUnit, running: w.exitAfterUp == 0, pid: 42,
				exitCode: w.exitAfterUp,
				mounts:   []mount{{"bind", w.instance(), "/aiops/identity", false}}, networks: []string{caseUnit}})
		}
		w.runProxy(caseUnit, false)
		if w.failUp {
			return nil, errors.New("exit status 1: failed to start the services of the fragment")
		}
		return nil, nil
	case line == "docker info --format {{json .SecurityOptions}}":
		if w.podman && !w.rootful && !w.sockRootful {
			return []byte(`["name=seccomp,profile=default","name=rootless"]` + "\n"), nil
		}
		return []byte(`["name=seccomp,profile=default"]` + "\n"), nil
	case line == "podman info --format {{.Host.Security.Rootless}} {{.Host.NetworkBackend}}":
		return []byte(fmt.Sprintf("%t netavark\n", !w.rootful)), nil
	case c.Name == "systemctl" && a[0] == "show" && a[3] == "FragmentPath":
		f := filepath.Join(w.home, "remote", "units", "acme", "echo-remote", a[1])
		if w.podman {
			f = filepath.Join(filepath.Dir(f), "podman", a[1])
		}
		if w.elsewhere {
			f = filepath.Join(w.t.TempDir(), caseUnit+".service")
			if err := os.WriteFile(f, []byte("[Unit]\nDescription=the unit of a site\n"), 0o644); err != nil {
				return nil, err
			}
		}
		return []byte(f + "\n"), nil
	case c.Name == "systemctl" && a[0] == "show":
		if w.systemd {
			return []byte("loaded\n"), nil
		}
		return []byte("not-found\n"), nil
	case c.Name == "systemctl" && (a[0] == "start" || a[0] == "restart"):
		if a[0] == "restart" { // docker run --rm: what the units ran goes
			w.boxes = slices.DeleteFunc(w.boxes, func(b *box) bool { return b.autoRemove })
		}
		if w.box(caseUnit) == nil { // docker run --rm --name of the unit fails on the name once systemctl has returned
			w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", autoRemove: true, running: true, pid: 42,
				mounts: []mount{{"bind", w.instance(), "/aiops/identity", false}}, networks: []string{caseUnit}})
			w.nets[caseUnit] = w.unitNet()
		}
		if !w.noProxy {
			w.runProxy("", true)
		}
		if w.failStart {
			return nil, errors.New("exit status 1: Failed to start the unit")
		}
		return nil, nil
	case c.Name == "systemctl" && a[0] == "stop":
		if b := w.box(caseUnit); b != nil {
			b.running = false
		}
		return nil, nil
	case c.Name == "docker" && a[0] == "ps" && a[1] == "-aq":
		var ids []string
		for _, b := range w.boxes {
			if slices.Contains(b.networks, strings.TrimPrefix(a[4], "network=")) {
				ids = append(ids, b.name)
			}
		}
		return []byte(strings.Join(ids, "\n")), nil
	case line == "docker ps -q --no-trunc":
		var ids []string
		for _, b := range w.boxes {
			if b.running {
				ids = append(ids, b.name)
			}
		}
		return []byte(strings.Join(ids, "\n")), nil
	case c.Name == "docker" && a[0] == "container" && a[1] == "inspect":
		b := w.box(a[2])
		if b == nil {
			return nil, fmt.Errorf("exit status 1: Error: No such container: %s", a[2])
		}
		nets := map[string]any{}
		for _, n := range b.networks {
			nets[n] = map[string]string{"IPAddress": "203.0.113.2"}
		}
		image := b.digest
		if w.podman {
			image = "sha256:" + strings.Repeat("c", 64) // the id of the image, not its manifest digest
		}
		if w.classic { // the id of the image too, as the classic store of Docker reports it
			image = "sha256:" + strings.Repeat("7", 64)
			if b.digest == caseDigest {
				image = classicID
			}
		}
		return json.Marshal([]any{map[string]any{"Name": "/" + b.name, "Image": image, "State": map[string]any{"Running": b.running, "Pid": b.pid, "ExitCode": b.exitCode},
			"Config":     map[string]any{"Image": b.image, "User": b.user, "Entrypoint": b.entrypoint(), "Cmd": b.command, "Labels": map[string]string{"com.docker.compose.project": b.project}},
			"HostConfig": map[string]any{"AutoRemove": b.autoRemove},
			"Mounts":     b.mounts, "NetworkSettings": map[string]any{"Networks": nets, "Ports": map[string]any{"7443/tcp": nil}}}})
	case c.Name == "podman" && a[0] == "container":
		b := w.box(a[4])
		return []byte(b.digest + " " + strings.Repeat("c", 64) + "\n"), nil
	case c.Name == "podman" && a[0] == "image":
		if w.egress != nil {
			return []byte(`["` + caseRef + `","` + caseProxyRef + `"]`), nil
		}
		return []byte(`["` + caseRef + `"]`), nil
	case c.Name == "docker" && a[0] == "image" && a[1] == "inspect" && a[3] == "{{json .RepoDigests}}":
		if a[4] == classicID || a[4] == caseDigest {
			return []byte(`["` + caseRef + `"]` + "\n"), nil
		}
		return []byte("[]\n"), nil
	case c.Name == "docker" && a[0] == "network" && a[1] == "inspect" && w.broken:
		return nil, errors.New("exit status 1: permission denied while trying to connect to the Docker daemon socket")
	case c.Name == "docker" && a[0] == "network" && a[1] == "inspect":
		n := w.nets[a[2]]
		if n == nil {
			return nil, fmt.Errorf("exit status 1: Error response from daemon: network %s not found", a[2])
		}
		return json.Marshal([]any{map[string]any{"Name": a[2], "Driver": n.driver, "Internal": n.internal, "EnableIPv6": n.ipv6, "Options": n.options,
			"IPAM": map[string]any{"Config": []any{map[string]string{"Subnet": n.subnet}}}, "Containers": w.members(a[2])}})
	case c.Name == "podman" && a[0] == "network" && a[1] == "inspect" && w.broken:
		return nil, errors.New("exit status 1: permission denied while trying to connect to the Docker daemon socket")
	case c.Name == "podman" && a[0] == "network" && a[1] == "inspect":
		n := w.nets[a[2]]
		if n == nil {
			return nil, fmt.Errorf("exit status 125: Error: unable to find network with name or ID %s: network not found", a[2])
		}
		return json.Marshal([]any{map[string]any{"name": a[2], "driver": n.driver, "internal": n.internal, "ipv6_enabled": n.ipv6, "dns_enabled": n.dns,
			"subnets": []any{map[string]string{"subnet": n.subnet}}, "options": n.options}})
	case a[0] == "network" && a[1] == "connect":
		if w.failConnect {
			return nil, errors.New("exit status 1: Error response from daemon: network connect failed")
		}
		w.box(a[3]).networks = append(w.box(a[3]).networks, a[2])
		if w.breakAfterConnect {
			w.broken = true
		}
		return nil, nil
	case a[0] == "network" && a[1] == "disconnect":
		b := w.box(a[3])
		b.networks = slices.DeleteFunc(b.networks, func(n string) bool { return n == a[2] })
		return nil, nil
	case c.Name == "docker" && a[0] == "network" && a[1] == "rm":
		delete(w.nets, a[2])
		return nil, nil
	case c.Name == "docker" && a[0] == "rm":
		if w.failStop {
			return nil, errors.New("exit status 1: Error response from daemon: cannot stop container")
		}
		w.boxes = slices.DeleteFunc(w.boxes, func(b *box) bool { return b.name == a[2] })
		return nil, nil
	case c.Name == "docker" && a[0] == "pull":
		if !w.pullUnheld {
			w.held = true
		}
		return nil, nil
	case a[0] == "image" && a[1] == "inspect":
		if !w.held {
			return nil, fmt.Errorf("exit status 1: Error response from daemon: No such image: %s", a[len(a)-1])
		}
		return []byte(`["` + caseRef + `"] linux/amd64` + "\n"), nil
	case a[0] == "image" && a[1] == "rm":
		if w.failImageRm {
			return nil, errors.New("exit status 1: Error response from daemon: image is in use")
		}
		w.held = false
		return nil, nil
	}
	return nil, fmt.Errorf("the fake runtime runs no %s", line)
}

// unit runs one action of Unit on the world.
func (w *world) unit(action string) (launch.UnitReport, error) {
	r := Runtime{Exec: w.exec, UID: func(int) (int, error) { return w.uid, nil },
		Addrs: func() ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("198.18.0.1")}, nil
		}}
	ctx := w.ctx
	if ctx == nil {
		ctx = w.t.Context()
	}
	return r.Unit(ctx, launch.UnitRequest{Home: w.home, ID: caseID, Action: action})
}

// ran reports whether the world ran a command that begins with prefix.
func (w *world) ran(prefix string) bool {
	return slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
}

// state reports facts and judges nothing: the target, the runtime, the container with
// its image, user, bind, networks, published ports, address and the uid that the host
// sees, the network with its members and an address of the host in it, and the kernel
// containers of the home by their bind of run/ (ADR-047 decision 38).
func TestUnitState(t *testing.T) {
	w := newWorld(t)
	w.kernel("aiops-kernel")
	w.boxes = append(w.boxes, &box{name: "other-kernel", running: true, mounts: []mount{{"bind", "/elsewhere/run", "/elsewhere/run", true}}})
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.nets[caseUnit].subnet = "192.0.2.0/24"
	r, err := w.unit("state")
	c := r.Container
	if err != nil || r.Target != "compose" || r.Runtime.Engine != "Engine" || r.Runtime.Rootless || c == nil || !c.Running || c.Image != caseRef || c.Digest != caseDigest ||
		c.User != "65532:65532" || c.HostUID != 165531 || !slices.Equal(c.Networks, []string{caseUnit}) || len(c.Ports) != 0 || c.Address != "203.0.113.2" ||
		!slices.Equal(c.Binds, []launch.Bind{{Source: w.instance(), Target: "/aiops/identity", ReadOnly: true}}) {
		t.Fatalf("state = %+v %+v, %v", r, c, err)
	}
	if n := r.Network; n == nil || !n.Internal || n.HostAddress != "192.0.2.7" || !slices.Equal(n.Members, []string{"aiops-kernel", caseUnit}) ||
		!slices.Equal(r.Kernels, []string{"aiops-kernel"}) || !r.Attached || r.Started != nil {
		t.Errorf("state = %+v, the network %+v; want the host address, both members and the one kernel container, attached", r, n)
	}
	if w.ran("docker compose -f "+filepath.Join(w.home, "remote", "units", "acme", "echo-remote", "compose.yaml")+" up") && slices.ContainsFunc(w.calls[len(w.calls)-12:], func(c string) bool { return strings.Contains(c, " up ") }) {
		t.Errorf("state ran %q", w.calls)
	}
	w.systemd, w.podman = true, true
	r, err = w.unit("state")
	if err != nil || r.Target != "systemd" || r.Runtime.Engine != "Podman Engine" || !r.Runtime.Rootless || r.Runtime.Backend != "netavark" ||
		r.Container.Digest != caseDigest || !slices.Equal(r.Container.Digests, []string{caseRef}) || r.Network.Driver != "bridge" || r.Network.Subnets != 1 {
		t.Errorf("state on Podman = %+v %+v %+v, %v; want ImageDigest with RepoDigests and the fields of decision 68", r, r.Container, r.Network, err)
	}
}

// start runs the fragment, checks, and only then connects the kernel container to the
// network of the unit, on Docker and on rootless Podman alike, with no detach from none
// and no wait: the kernel starts on the store network (ADR-064 decision 36 addition;
// ADR-047 decisions 33, 45, 52, 69 and 72; ADR-061 decision 48). A second start starts
// and attaches nothing; on the systemd target the service manager starts the unit and no
// fragment runs.
func TestUnitStart(t *testing.T) {
	w := newWorld(t)
	k := w.kernel("aiops-kernel")
	r, err := w.unit("start")
	if err != nil || r.Started == nil || *r.Started != (launch.UnitStarted{Instance: "started", Kernel: "attached"}) || !r.Attached {
		t.Fatalf("start = %+v, %v; want started, attached", r, err)
	}
	up := slices.IndexFunc(w.calls, func(c string) bool { return strings.HasSuffix(c, " up -d") })
	conn := slices.Index(w.calls, "docker network connect "+caseUnit+" aiops-kernel")
	if up < 0 || conn < up || w.ran("docker network disconnect") {
		t.Errorf("start ran %q; want the fragment, then the attach and no detach", w.calls)
	}
	if !slices.Contains(k.networks, "aiops-store-net") || !slices.Contains(k.networks, caseUnit) {
		t.Errorf("the kernel container is on %q; want its store network and the network of the unit", k.networks)
	}
	w.calls = nil
	r, err = w.unit("start")
	if err != nil || *r.Started != (launch.UnitStarted{Instance: "running", Kernel: "already-attached"}) || w.ran("docker compose -f") && slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasSuffix(c, " up -d") }) || w.ran("docker network connect") {
		t.Errorf("a second start = %+v, %v, ran %q; want running and already attached, with nothing run", r.Started, err, w.calls)
	}

	w = newWorld(t)
	w.podman = true
	k = w.kernel("aiops-kernel")
	r, err = w.unit("start")
	if err != nil || *r.Started != (launch.UnitStarted{Instance: "started", Kernel: "attached"}) || w.ran("network disconnect") || w.ran("docker network disconnect") || !w.ran("podman network connect "+caseUnit+" aiops-kernel") {
		t.Errorf("start on Podman = %+v, %v, ran %q; want a connect with podman and no detach", r.Started, err, w.calls)
	}
	if !slices.Contains(k.networks, "aiops-store-net") || !slices.Contains(k.networks, caseUnit) {
		t.Errorf("on Podman the kernel container is on %q; want its store network and the network of the unit", k.networks)
	}

	w = newWorld(t)
	w.systemd = true
	r, err = w.unit("start")
	if err != nil || *r.Started != (launch.UnitStarted{Instance: "started", Kernel: "none"}) || !w.ran("systemctl start "+caseUnit+".service") ||
		slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasSuffix(c, " up -d") }) {
		t.Errorf("start on the systemd target = %+v, %v, ran %q; want the service manager and no fragment", r.Started, err, w.calls)
	}

	// A container of the fragment that stopped is started again as the same container
	// (ADR-047 decision 52).
	w = newWorld(t)
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.box(caseUnit).running = false
	if r, err := w.unit("start"); err != nil || r.Started.Instance != "started" || len(w.boxes) != 1 || !w.box(caseUnit).running {
		t.Errorf("start of a stopped container of the fragment = %+v, %v; want it started again", r.Started, err)
	}
}

// Each check of start refuses with its point and object, and no text: a network that
// exists and fails a check before the fragment runs, with nothing started; the checks
// of the instance after it, with the instance that the run started stopped and the
// kernel container left unattached; two kernel containers; a container of the unit name
// that the fragment did not make; a uid that the runtime does not report; on Podman each
// point of ADR-047 decision 68 and the image by both references; and rootful Podman by
// name (ADR-047 decisions 30, 33, 36, 50, 68 and 73; G3-D39).
func TestUnitStartRefusals(t *testing.T) {
	type refusal struct {
		point      string
		found      []string
		stopped    bool
		unreported bool
	}
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  refusal
	}{
		{"not internal", func(w *world) { w.nets[caseUnit] = w.unitNet(); w.nets[caseUnit].internal = false }, refusal{point: launch.PointInternal}},
		{"a host address", func(w *world) { w.nets[caseUnit] = w.unitNet(); w.nets[caseUnit].subnet = "192.0.2.0/24" }, refusal{point: launch.PointHostAddress, found: []string{"192.0.2.7"}}},
		{"a third member", func(w *world) {
			w.nets[caseUnit] = w.unitNet()
			w.boxes = append(w.boxes, &box{name: "web", running: true, networks: []string{caseUnit}})
		}, refusal{point: launch.PointMember, found: []string{"web"}}},
		{"two kernel containers", func(w *world) { w.kernel("k1"); w.kernel("k2") }, refusal{point: launch.PointKernels, found: []string{"k1", "k2"}}},
		{"a container of another home", func(w *world) {
			w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", running: true, pid: 3,
				mounts: []mount{{"bind", "/another-site/remote/instances/acme/echo-remote", "/aiops/identity", false}}, networks: []string{caseUnit}})
		}, refusal{point: launch.PointNotUnit, found: []string{"another bind"}}},
		{"the uid of root", func(w *world) { w.kernel("aiops-kernel"); w.uid = 0 }, refusal{point: launch.PointUID, found: []string{"0"}, stopped: true}},
		{"the uid of the site user", func(w *world) { w.uid = os.Getuid() }, refusal{point: launch.PointUID, found: []string{fmt.Sprint(os.Getuid())}, stopped: true}},
		{"a uid not reported", func(w *world) { w.uid = -1 }, refusal{point: launch.PointUID, stopped: true, unreported: true}},
		{"another user", func(w *world) { w.upUser = "0:0" }, refusal{point: launch.PointUser, found: []string{"0:0"}, stopped: true}},
		{"podman: another driver", func(w *world) { w.podman = true; w.nets[caseUnit] = w.unitNet(); w.nets[caseUnit].driver = "macvlan" }, refusal{point: launch.PointDriver, found: []string{"macvlan"}}},
		{"podman: IPv6", func(w *world) { w.podman = true; w.nets[caseUnit] = w.unitNet(); w.nets[caseUnit].ipv6 = true }, refusal{point: launch.PointIPv6}},
		{"podman: no resolver", func(w *world) { w.podman = true; w.nets[caseUnit] = w.unitNet(); w.nets[caseUnit].dns = false }, refusal{point: launch.PointResolver}},
		{"podman: an option", func(w *world) {
			w.podman = true
			w.nets[caseUnit] = w.unitNet()
			w.nets[caseUnit].options = map[string]string{"isolate": "false"}
		}, refusal{point: launch.PointOptions, found: []string{"isolate=false"}}},
	} {
		w := newWorld(t)
		c.setup(w)
		_, err := w.unit("start")
		var x *launch.UnitRefusal
		if !errors.As(err, &x) || x.Point != c.want.point || !slices.Equal(x.Found, c.want.found) || x.Stopped != c.want.stopped || x.Unreported != c.want.unreported {
			t.Errorf("%s: %v; want the refusal %+v", c.name, err, c.want)
			continue
		}
		if up := slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasSuffix(c, " up -d") }); up != c.want.stopped {
			t.Errorf("%s: the fragment ran %t; want %t", c.name, up, c.want.stopped)
		}
		if c.want.stopped && (w.box(caseUnit) != nil || w.ran("docker network connect")) {
			t.Errorf("%s: ran %q; want the instance of the run stopped and the kernel container unattached", c.name, w.calls)
		}
	}
	w := newWorld(t)
	w.podman, w.rootful = true, true
	if _, err := w.unit("start"); !errors.Is(err, launch.ErrNoRuntime) || err.Error() != "no container runtime: podman: rootful Podman runs no unit of remote code" {
		t.Errorf("start on rootful Podman: %v", err)
	}
	w = newWorld(t)
	w.podman = true
	w.upUser = "65532:65532"
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.box(caseUnit).digest = "sha256:" + strings.Repeat("d", 64)
	w.box(caseUnit).running = true
	var x *launch.UnitRefusal
	if _, err := w.unit("start"); !errors.As(err, &x) || x.Point != launch.PointImage || !slices.Contains(x.Found, caseRef) || !slices.Contains(x.Found, "sha256:"+strings.Repeat("d", 64)) {
		t.Errorf("start on Podman of another image: %v; want the image refused with both references", err)
	}
}

// A running container of the unit name that this home's fragment did not make is not
// this site's instance, and start starts and stops nothing, on both targets: one that
// Compose made from the fragment of another home, whose project has the same name, since
// the unit name is a function of the id alone; and on the systemd target one that
// differs from the rendering. stop, on either target, stops, removes and asks the service
// manager for nothing while the container of the name binds another home, which is no
// error, since no unit of this home runs (ADR-047 decisions 33 and 37; ADR-061 decision
// 45, row 4).
func TestUnitStartLeavesWhatItDidNotMake(t *testing.T) {
	other := &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", project: caseUnit, running: true, pid: 3,
		mounts: []mount{{"bind", "/another-site/remote/instances/acme/echo-remote", "/aiops/identity", false}}, networks: []string{caseUnit}}
	for _, systemd := range []bool{false, true} {
		w := newWorld(t)
		w.systemd = systemd
		b := *other
		w.boxes = append(w.boxes, &b)
		_, err := w.unit("start")
		var x *launch.UnitRefusal
		if !errors.As(err, &x) || x.Point != launch.PointNotUnit || !slices.Equal(x.Found, []string{"another bind"}) || x.Stopped ||
			slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasSuffix(c, " up -d") }) || w.ran("systemctl start") || w.ran("docker rm") ||
			w.box(caseUnit) != &b || !b.running {
			t.Errorf("start on the systemd target %t over the instance of another home: %v, ran %q; want it refused with nothing started or stopped", systemd, err, w.calls)
		}
		w.calls = nil
		if _, err := w.unit("stop"); err != nil || w.ran("systemctl stop") || w.ran("docker rm") || w.ran("docker network rm") || w.ran("docker network disconnect") || !b.running {
			t.Errorf("stop on the systemd target %t of the instance of another home: %v, ran %q; want nothing of this home stopped, which is no error, and nothing run", systemd, err, w.calls)
		}
	}
	w := newWorld(t)
	w.systemd = true
	w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: "sha256:" + strings.Repeat("e", 64), user: "65532:65532", running: true, pid: 42,
		mounts: []mount{{"bind", w.instance(), "/aiops/identity", false}}, networks: []string{caseUnit}})
	w.nets[caseUnit] = w.unitNet()
	_, err := w.unit("start")
	var x *launch.UnitRefusal
	if !errors.As(err, &x) || x.Point != launch.PointImage || x.Stopped || w.ran("systemctl start") || w.ran("docker rm") || w.box(caseUnit) == nil {
		t.Errorf("start on the systemd target over a running container of another image: %v, ran %q; want the image refused with nothing started or stopped", err, w.calls)
	}
}

// state reads a fragment that install does not render and judges nothing, so that plugin
// start reaches its own refusal of the unit files and renew-kernel goes on to the next
// unit; start, stop and pull, which run the fragment, refuse it (ADR-061 decisions 45
// and 73).
func TestUnitStateJudgesNoFragment(t *testing.T) {
	w := newWorld(t)
	w.extra = true
	if r, err := w.unit("state"); err != nil || r.Target != "compose" || r.Container != nil {
		t.Errorf("state of a fragment with an added mount: %+v, %v; want the facts and no error", r, err)
	}
	for _, action := range []string{"start", "stop", "pull"} {
		w.calls = nil
		if _, err := w.unit(action); err == nil || !strings.Contains(err.Error(), "is not the fragment that install renders") || w.ran("docker compose -f "+filepath.Join(w.home, "remote", "units", "acme", "echo-remote", "compose.yaml")+" up") {
			t.Errorf("%s of a fragment with an added mount: %v, ran %q; want it refused with nothing run", action, err, w.calls)
		}
	}
}

// A refusal may read the service target to name the operator's command.
func onlyComposeConfig(calls []string) bool {
	if len(calls) == 2 && calls[1] == "systemctl show "+caseUnit+".service --property LoadState --value" {
		calls = calls[:1]
	}
	return len(calls) == 1 && strings.HasPrefix(calls[0], "docker compose -f ") && strings.HasSuffix(calls[0], " config --format json")
}

// A fragment whose unit name is another unit's, even where its project and its container
// both carry that name, is not the fragment that install renders: start, stop and pull
// refuse it with nothing run, while state reports the facts and judges nothing (ADR-047
// decision 38; S2b report §4 (ch)).
func TestUnitRefusesAFragmentOfAnotherUnitName(t *testing.T) {
	w := newWorld(t)
	w.wrongName = true
	if r, err := w.unit("state"); err != nil || r.Target != "compose" {
		t.Errorf("state of a fragment of another unit name: %+v, %v; want the facts and no error", r, err)
	}
	for _, action := range []string{"start", "stop", "pull"} {
		w.calls = nil
		if _, err := w.unit(action); err == nil || !strings.Contains(err.Error(), "is not the fragment that install renders") || !onlyComposeConfig(w.calls) {
			t.Errorf("%s of a fragment of another unit name: %v, ran %q; want it refused with nothing run", action, err, w.calls)
		}
	}
}

// A fragment with a second service is not the fragment that install renders: start, stop
// and pull refuse it with nothing run, while state reports the facts and judges nothing
// (ADR-047 decision 38; S2b report §4 (ch)).
func TestUnitRefusesAFragmentWithASecondService(t *testing.T) {
	w := newWorld(t)
	w.extraService = true
	if r, err := w.unit("state"); err != nil || r.Target != "compose" {
		t.Errorf("state of a fragment with a second service: %+v, %v; want the facts and no error", r, err)
	}
	for _, action := range []string{"start", "stop", "pull"} {
		w.calls = nil
		if _, err := w.unit(action); err == nil || !strings.Contains(err.Error(), "is not the fragment that install renders") || !onlyComposeConfig(w.calls) {
			t.Errorf("%s of a fragment with a second service: %v, ran %q; want it refused with nothing run", action, err, w.calls)
		}
	}
}

// A fragment whose user is not the user of the unit, or whose identity mount is not the
// one bind of the instance directory at /aiops/identity read-only, is not the fragment
// that install renders: start, stop and pull refuse it with nothing run, while state
// reports the facts and judges nothing. A fragment whose source names another home does
// not make the container of that home this home's (ADR-047 decisions 30 and 36 to 38;
// S2b report §4 (cj) 1).
func TestUnitRefusesAFragmentWithAWrongUserOrIdentityMount(t *testing.T) {
	for _, c := range []struct {
		name, bad string
		foreign   bool
	}{
		{"another user", "user", false},
		{"a mount that is not a bind", "type", false},
		{"a source of another home", "source", true},
		{"another target", "target", false},
		{"a read-write mount", "readonly", false},
	} {
		w := newWorld(t)
		w.fragBad = c.bad
		other := filepath.Join(filepath.Dir(w.home), "another-home", "remote", "instances", "acme", "echo-remote")
		if c.foreign {
			w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", project: caseUnit, running: true, pid: 3,
				mounts: []mount{{"bind", other, "/aiops/identity", false}}, networks: []string{caseUnit}})
		}
		r, err := w.unit("state")
		if err != nil || r.Target != "compose" ||
			c.foreign && (r.Container == nil || len(r.Container.Binds) != 1 || r.Container.Binds[0].Source != other) {
			t.Errorf("state of a fragment with %s: %+v, %v; want the facts and no error", c.name, r, err)
		}
		for _, action := range []string{"start", "stop", "pull"} {
			w.calls = nil
			if _, err := w.unit(action); err == nil || !strings.Contains(err.Error(), "is not the fragment that install renders") || !onlyComposeConfig(w.calls) {
				t.Errorf("%s of a fragment with %s: %v, ran %q; want it refused with nothing run", action, c.name, err, w.calls)
			}
			if c.foreign && (w.box(caseUnit) == nil || !w.box(caseUnit).running) {
				t.Errorf("%s of a fragment with %s changed the instance of another home", action, c.name)
			}
		}
	}
}

// On the systemd target start asks the service manager to start the unit of the name only
// where the file that it loaded is the one that install rendered in this home, on Podman
// its podman/ form: one of a site of the same id would run on that site's home, and start
// asks it for nothing and removes nothing (ADR-047 decisions 33 and 46; ADR-061
// decision 48).
func TestUnitStartRunsNoServiceOfAnotherHome(t *testing.T) {
	for _, podman := range []bool{false, true} {
		w := newWorld(t)
		w.systemd, w.podman = true, podman
		if _, err := w.unit("start"); err != nil || !w.ran("systemctl start") {
			t.Fatalf("start on the systemd target of the unit of this home, on Podman %t: %v, ran %q", podman, err, w.calls)
		}
		w = newWorld(t)
		w.systemd, w.podman, w.elsewhere = true, podman, true
		if _, err := w.unit("start"); err == nil || !strings.Contains(err.Error(), "is not the unit that install rendered") || w.ran("systemctl start") || w.ran("docker rm") {
			t.Errorf("start on the systemd target of a unit of another home, on Podman %t: %v, ran %q; want a refusal with nothing started or removed", podman, err, w.calls)
		}
		w.calls = nil
		if _, err := w.unit("stop"); err != nil || w.ran("systemctl stop") {
			t.Errorf("stop on the systemd target of a unit of another home, on Podman %t: %v, ran %q; want the unit left and no error", podman, err, w.calls)
		}
	}
}

// stop stops and removes the instance, detaches the kernel container and removes the
// network, in that order, on the systemd target through the service manager first; a
// stop that the runtime refuses is an error that names it (ADR-047 decision 37).
func TestUnitStop(t *testing.T) {
	w := newWorld(t)
	w.kernel("aiops-kernel")
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.calls = nil
	r, err := w.unit("stop")
	rm, disc, nrm := slices.Index(w.calls, "docker rm -f "+caseUnit), slices.Index(w.calls, "docker network disconnect "+caseUnit+" aiops-kernel"), slices.Index(w.calls, "docker network rm "+caseUnit)
	if err != nil || rm < 0 || disc < rm || nrm < disc || r.Container != nil || r.Network != nil || r.Attached {
		t.Errorf("stop = %+v, %v, ran %q; want the instance removed, then the detach, then the network removed", r, err, w.calls)
	}
	w = newWorld(t)
	w.systemd = true
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.calls = nil
	if _, err := w.unit("stop"); err != nil || !strings.HasPrefix(w.calls[len(w.calls)-7], "systemctl stop "+caseUnit+".service") && !w.ran("systemctl stop") {
		t.Errorf("stop on the systemd target: %v, ran %q", err, w.calls)
	}
	w = newWorld(t)
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.failStop = true
	if _, err := w.unit("stop"); err == nil || !strings.Contains(err.Error(), "docker rm -f "+caseUnit) {
		t.Errorf("a stop that the runtime refuses: %v", err)
	}
}

// The project of the fragment is the unit name that its top-level name gives, whatever
// the environment of aiopsctl holds: Compose ranks COMPOSE_PROJECT_NAME above that name,
// so no variable of Compose reaches a program that Unit runs (G3-D19; ADR-047 decision
// 31). The case runs a docker of its own on PATH that answers docker compose config as
// Compose does, with the project that the variable names where it is set.
func TestUnitReadsTheFragmentWithNoVariableOfCompose(t *testing.T) {
	w := newWorld(t)
	bin := t.TempDir()
	script := "#!/bin/sh\n" + `printf '{"name":"%s","services":{"instance":{"container_name":"` + caseUnit + `","image":"` + caseRef +
		`","user":"65532:65532","volumes":[{"type":"bind","source":"` + w.instance() + `","target":"/aiops/identity","read_only":true}]}}}' "${COMPOSE_PROJECT_NAME:-` + caseUnit + `}"` + "\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("COMPOSE_PROJECT_NAME", "dev")
	if s, err := (Runtime{}).spec(t.Context(), w.home, caseID); err != nil || s.name != caseUnit {
		t.Errorf("the fragment under COMPOSE_PROJECT_NAME=dev: name %q, %v; want the unit name %s", s.name, err, caseUnit)
	}
}

// stop detaches the kernel container of the home from the network of the unit before the
// network goes, a stopped one too, which docker network inspect does not list: a stopped
// container that still names a network that is gone does not start again. A container
// that is neither the instance nor a kernel container of the home and still names the
// network keeps it, and stop says so (ADR-047 decision 37).
func TestUnitStopWithTheKernelContainerStopped(t *testing.T) {
	w := newWorld(t)
	k := w.kernel("aiops-kernel")
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	k.running = false
	w.calls = nil
	_, err := w.unit("stop")
	disc, nrm := slices.Index(w.calls, "docker network disconnect "+caseUnit+" aiops-kernel"), slices.Index(w.calls, "docker network rm "+caseUnit)
	if err != nil || disc < 0 || nrm < disc || slices.Contains(k.networks, caseUnit) {
		t.Errorf("stop with the kernel container stopped: %v, ran %q, the kernel on %q; want it detached, then the network removed", err, w.calls, k.networks)
	}
	w = newWorld(t)
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.boxes = append(w.boxes, &box{name: "third", networks: []string{caseUnit}})
	if _, err := w.unit("stop"); err == nil || !strings.Contains(err.Error(), "third") || w.ran("docker network rm") || w.nets[caseUnit] == nil {
		t.Errorf("stop with a stopped third container on the network: %v, ran %q; want the network kept and the container named", err, w.calls)
	}
}

// With no engine Unit answers ErrNoRuntime naming docker, and with no Compose naming
// docker compose (ADR-061 decision 47).
func TestUnitWithNoRuntime(t *testing.T) {
	w := newWorld(t)
	w.none = true
	if _, err := w.unit("state"); !errors.Is(err, launch.ErrNoRuntime) || !strings.HasPrefix(err.Error(), "no container runtime: docker") {
		t.Errorf("no engine: %v", err)
	}
	w = newWorld(t)
	w.compose = false
	if _, err := w.unit("state"); !errors.Is(err, launch.ErrNoRuntime) || !strings.HasPrefix(err.Error(), "no container runtime: docker compose: ") {
		t.Errorf("no Compose: %v", err)
	}
}

// Every fact of Podman is the engine's that docker and compose act on: podman info reads
// the store of the user that runs it, which may be another engine than the socket's. On a
// rootful socket that the site user reaches, while podman info reports its rootless
// store, state reports the runtime rootful, and start refuses it by name with nothing run
// (ADR-047 decisions 36 and 68; ADR-061 decision 45, its note of 2026-12-07).
func TestUnitReadsPodmanAtTheSocket(t *testing.T) {
	w := newWorld(t)
	w.podman, w.sockRootful = true, true
	if r, err := w.unit("state"); err != nil || r.Runtime.Rootless {
		t.Errorf("state on a rootful socket: %+v, %v; want the runtime rootful", r.Runtime, err)
	}
	w.calls = nil
	if _, err := w.unit("start"); !errors.Is(err, launch.ErrNoRuntime) || err.Error() != "no container runtime: podman: rootful Podman runs no unit of remote code" ||
		slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasSuffix(c, " up -d") }) || w.box(caseUnit) != nil {
		t.Errorf("start on a rootful socket: %v, ran %q; want rootful Podman refused with nothing started", err, w.calls)
	}
	f := newRunner(t)
	f.podman, f.sockRootful = true, true
	if _, err := (Runtime{Exec: f.exec}).Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke"}); !errors.Is(err, launch.ErrNoRuntime) {
		t.Errorf("Boot on a rootful socket: %v; want ErrNoRuntime", err)
	}
}

// An error of a read after the fragment ran stops the instance that this run started, as
// a refusal does (ADR-047 decision 36).
func TestUnitStartStopsWhatItStartedOnAnyError(t *testing.T) {
	w := newWorld(t)
	w.breakAfterUp = true
	_, err := w.unit("start")
	if err == nil || !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), "the instance that this run started was stopped") ||
		!w.ran("docker rm -f "+caseUnit) || w.box(caseUnit) != nil {
		t.Errorf("start with a read that fails after the fragment: %v, ran %q; want the error and the instance stopped", err, w.calls)
	}
}

// An error of a read after the kernel container is connected stops the instance that
// this run started and disconnects the kernel container from the network of the unit,
// with the program of the runtime, as a refusal after the attach does (ADR-047 decision
// 36; s2b report §4 (bx) O6).
func TestUnitStartDisconnectsTheKernelOnAReadErrorAfterAttach(t *testing.T) {
	for _, podman := range []bool{false, true} {
		w := newWorld(t)
		w.podman = podman
		w.kernel("aiops-kernel")
		w.breakAfterConnect = true
		_, err := w.unit("start")
		prog := "docker"
		if podman {
			prog = "podman"
		}
		conn := slices.Index(w.calls, prog+" network connect "+caseUnit+" aiops-kernel")
		disc := slices.Index(w.calls, prog+" network disconnect "+caseUnit+" aiops-kernel")
		k := w.box("aiops-kernel")
		if err == nil || !strings.Contains(err.Error(), "permission denied") || conn < 0 || disc < conn || k == nil || slices.Contains(k.networks, caseUnit) {
			t.Errorf("start on Podman %t with a read that fails after the attach: %v, ran %q, the kernel on %v; want the error and the kernel detached with %s", podman, err, w.calls, k.networks, prog)
		}
	}
}

// A refused connect of the kernel container stops the instance that this run started,
// on both runtimes, and runs no detach: nothing was attached to undo, and the kernel
// keeps its store network (ADR-064 decision 36 addition; ADR-047 decision 36).
func TestUnitStartStopsTheInstanceWhenConnectFails(t *testing.T) {
	for _, podman := range []bool{false, true} {
		w := newWorld(t)
		w.podman, w.failConnect = podman, true
		k := w.kernel("aiops-kernel")
		_, err := w.unit("start")
		prog := "docker"
		if podman {
			prog = "podman"
		}
		if err == nil || !strings.Contains(err.Error(), prog+" network connect "+caseUnit+" aiops-kernel") ||
			!strings.Contains(err.Error(), "the instance that this run started was stopped") ||
			w.box(caseUnit) != nil || w.ran("network disconnect") || slices.Contains(k.networks, caseUnit) || !slices.Contains(k.networks, "aiops-store-net") {
			t.Errorf("start on Podman %t with a refused connect: %v, ran %q, the kernel on %q; want the instance stopped, no detach and the store network kept", podman, err, w.calls, k.networks)
		}
	}
}

// An error of the fragment after it created the instance stops what this run started,
// whether docker compose up or the service manager returned it: the deferred removal
// runs and the error says the instance was stopped (ADR-047 decision 36; s2b report
// §4 (bv)).
func TestUnitStartStopsTheInstanceWhenTheFragmentFailsAfterCreatingIt(t *testing.T) {
	for _, c := range []struct {
		name                     string
		systemd, failUp, failStr bool
	}{
		{"docker compose up", false, true, false},
		{"the systemd target", true, false, true},
	} {
		w := newWorld(t)
		w.systemd, w.failUp, w.failStart = c.systemd, c.failUp, c.failStr
		_, err := w.unit("start")
		if err == nil || !strings.Contains(err.Error(), "the instance that this run started was stopped") ||
			!w.ran("docker rm -f "+caseUnit) || w.box(caseUnit) != nil {
			t.Errorf("%s: start = %v, ran %q; want the error saying the instance that this run started was stopped and the container removed", c.name, err, w.calls)
		}
	}
}

// On the classic image store of Docker, container inspect reports the id of the image and
// not its manifest digest: the container runs the pinned image where the runtime holds its
// image under the reference of the unit by digest, which state reports, and start passes;
// an image held under no such reference is refused (ADR-047 decision 73).
func TestUnitOnTheClassicImageStore(t *testing.T) {
	w := newWorld(t)
	w.classic = true
	r, err := w.unit("start")
	if err != nil || r.Container == nil || r.Container.Digest != classicID || !slices.Equal(r.Container.Digests, []string{caseRef}) {
		t.Errorf("start on the classic store: %+v, %v; want started, with the reference of the unit among the references of its image", r.Container, err)
	}
	w = newWorld(t)
	w.classic = true
	w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: "sha256:" + strings.Repeat("e", 64), user: "65532:65532", autoRemove: true, running: true, pid: 42,
		mounts: []mount{{"bind", w.instance(), "/aiops/identity", false}}, networks: []string{caseUnit}})
	w.nets[caseUnit] = w.unitNet()
	w.systemd = true
	var x *launch.UnitRefusal
	if _, err := w.unit("start"); !errors.As(err, &x) || x.Point != launch.PointImage {
		t.Errorf("start on the classic store over a container of another image: %v; want the image refused", err)
	}
}

// stop reads every container that names the network before it removes anything: a
// container that is neither the instance nor a kernel container of the home refuses the
// stop with the instance left running, so that the outcome and the command of the library
// hold (ADR-047 decision 37; ADR-061 decisions 49 and 73).
func TestUnitStopRemovesNothingBesideAForeignMember(t *testing.T) {
	w := newWorld(t)
	w.kernel("aiops-kernel")
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.boxes = append(w.boxes, &box{name: "foreign", running: true, networks: []string{caseUnit}})
	w.calls = nil
	_, err := w.unit("stop")
	if err == nil || !strings.Contains(err.Error(), "foreign") || w.ran("docker rm") || w.ran("docker network disconnect") || w.ran("docker network rm") || w.box(caseUnit) == nil || !w.box(caseUnit).running {
		t.Errorf("stop beside a foreign member: %v, ran %q; want it refused with the instance running and nothing removed", err, w.calls)
	}
}

// On the systemd target a stopped container of the unit name that the fragment of this
// home made, as a reboot leaves the unit of the compose target, is replaced: start
// removes it before it asks the service manager to start the unit, whose docker run
// --name would fail on that name once systemctl has returned (ADR-047 decisions 33 and
// 52; ADR-061 decision 48).
func TestUnitStartOnTheSystemdTargetReplacesAStoppedContainerOfTheFragment(t *testing.T) {
	w := newWorld(t)
	w.kernel("aiops-kernel")
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.box(caseUnit).running = false
	w.systemd, w.calls = true, nil
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w.ctx = ctx
	r, err := w.unit("start")
	rm, start := slices.Index(w.calls, "docker rm -f "+caseUnit), slices.IndexFunc(w.calls, func(c string) bool { return strings.HasPrefix(c, "systemctl start ") })
	if b := w.box(caseUnit); err != nil || rm < 0 || start < rm || r.Started == nil || b == nil || !b.running || b.project != "" {
		t.Errorf("start on the systemd target beside a stopped container of the fragment: %+v, %v, ran %q; want it removed, then the unit started", r.Started, err, w.calls)
	}
}

// On the systemd target a stopped container of the unit name that the unit file of the
// fragment ran is replaced as the one that Compose made is: the docker run of that file
// writes --rm, which Docker reports as HostConfig.AutoRemove, so the container is the
// one of this fragment in the form that the service manager runs, and start removes it
// before the service manager starts the unit (ADR-047 decisions 33 and 52, their notes
// of 2026-12-10).
func TestUnitStartOnTheSystemdTargetReplacesAStoppedContainerOfItsUnit(t *testing.T) {
	w := newWorld(t)
	w.kernel("aiops-kernel")
	w.systemd = true
	w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", autoRemove: true,
		mounts: []mount{{"bind", w.instance(), "/aiops/identity", false}}, networks: []string{caseUnit}})
	w.nets[caseUnit] = w.unitNet()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w.ctx = ctx
	r, err := w.unit("start")
	rm, start := slices.Index(w.calls, "docker rm -f "+caseUnit), slices.IndexFunc(w.calls, func(c string) bool { return strings.HasPrefix(c, "systemctl start ") })
	if b := w.box(caseUnit); err != nil || rm < 0 || start < rm || r.Started == nil || b == nil || !b.running {
		t.Errorf("start on the systemd target beside a stopped container of the unit file of the fragment: %+v, %v, ran %q; want it removed, then the unit started", r.Started, err, w.calls)
	}
}

// On the systemd target a stopped container of the unit name that neither the fragment
// nor the unit file of the fragment ran carries no HostConfig.AutoRemove, and start
// refuses it with the difference named, as on the compose target, before it asks the
// service manager: the docker run of the unit fails on its name and leaves every later
// start the same (ADR-047 decisions 33 and 52; ADR-061 decision 45, row 4).
func TestUnitStartOnTheSystemdTargetRefusesAStoppedContainerItDidNotMake(t *testing.T) {
	w := newWorld(t)
	w.systemd = true
	w.boxes = append(w.boxes, &box{name: caseUnit, image: caseRef, digest: caseDigest, user: "65532:65532", running: false,
		mounts: []mount{{"bind", w.instance(), "/aiops/identity", false}}, networks: []string{caseUnit}})
	w.nets[caseUnit] = w.unitNet()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w.ctx = ctx
	_, err := w.unit("start")
	var x *launch.UnitRefusal
	if !errors.As(err, &x) || x.Point != launch.PointNotUnit || !slices.Equal(x.Found, []string{"not running", "exit status 0"}) || w.ran("docker rm") || w.ran("systemctl start") || w.box(caseUnit) == nil {
		t.Errorf("start on the systemd target beside a stopped container that the fragment did not make: %v, ran %q; want the refusal of the container with nothing started or removed", err, w.calls)
	}
}

// An instance that exits at once is refused with its exit status as a number, before
// the container is removed (s2b-report §4 (aq) 7).
func TestUnitStartRefusesAnInstanceThatExitsAtOnceWithItsExitStatus(t *testing.T) {
	w := newWorld(t)
	w.exitAfterUp = 7
	_, err := w.unit("start")
	var x *launch.UnitRefusal
	if !errors.As(err, &x) || x.Point != launch.PointNotUnit || !slices.Equal(x.Found, []string{"not running", "exit status 7"}) ||
		!x.Stopped || w.box(caseUnit) != nil {
		t.Errorf("start of an instance that exits at once: %v, %+v, ran %q; want the refusal with the exit status, stopped, and the container removed", err, x, w.calls)
	}
}

// A state read that fails still reports the target, from the unit file that install
// rendered beside the fragment: systemd where the service manager holds a unit of its
// name, so that the commands print the stop and the restart of that target, for a
// fragment that docker compose config refuses and on a host with no engine (ADR-061
// decisions 48, 49 and 73).
func TestUnitStateThatFailsReportsTheTarget(t *testing.T) {
	for _, c := range []struct {
		name          string
		systemd, none bool
		want          string
	}{{"a fragment that does not read, compose", false, false, "compose"}, {"a fragment that does not read, systemd", true, false, "systemd"}, {"no engine, systemd", true, true, "systemd"}} {
		w := newWorld(t)
		w.systemd, w.none, w.badFragment = c.systemd, c.none, !c.none
		if r, err := w.unit("state"); err == nil || r.Target != c.want {
			t.Errorf("%s: state = %+v, %v; want the error and the target %s", c.name, r, err, c.want)
		}
	}
}

// A home whose path holds a $: the renderer escapes it as $$ in compose.yaml, docker
// compose config writes that form back, and the runtime mounts the single $ of the
// path. Unit reads the values of the fragment as the runtime mounts them, so the bind
// of the fragment's own container is the bind of this home and start and stop find it
// (ADR-048 decision 41; ADR-047 decision 33, its note of 2026-12-11).
func TestUnitOfAHomeThatHoldsADollar(t *testing.T) {
	home := filepath.Join(t.TempDir(), "d$e")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	w := newWorldIn(t, home)
	r, err := w.unit("start")
	if err != nil || r.Started == nil || r.Started.Instance != "started" || w.box(caseUnit) == nil || !w.box(caseUnit).running {
		t.Fatalf("start of the unit of a home at %s: %+v, %v; want the fragment started", home, r.Started, err)
	}
	if _, err := w.unit("stop"); err != nil || w.box(caseUnit) != nil && w.box(caseUnit).running {
		t.Errorf("stop of the unit of a home at %s: %v; want the instance stopped and removed", home, err)
	}
}

// On the systemd target a unit that the service manager loads from another file is the
// unit of another site of the same id, and stop leaves that unit alone and goes on with
// every other step: this home's instance, the attachment of its kernel container and its
// network are removed as on any other stop, since no container outlives the files that
// describe it (ADR-047 decision 37, its decision 46).
func TestUnitStopOfAnotherHomesUnit(t *testing.T) {
	w := newWorld(t)
	w.kernel("aiops-kernel")
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.systemd, w.elsewhere = true, true
	w.calls = nil
	r, err := w.unit("stop")
	rm, disc := slices.Index(w.calls, "docker rm -f "+caseUnit), slices.Index(w.calls, "docker network disconnect "+caseUnit+" aiops-kernel")
	nrm := slices.Index(w.calls, "docker network rm "+caseUnit)
	if err != nil || w.ran("systemctl stop") || rm < 0 || disc < rm || nrm < disc || r.Container != nil || r.Network != nil {
		t.Errorf("stop on the systemd target beside a unit of another home: %+v, %v, ran %q; want this home's instance, attachment and network removed and no unit stopped", r, err, w.calls)
	}
}

// missingUnitWorld is a world whose home holds no unit of the case.
func missingUnitWorld(t testing.TB) *world {
	w := newWorld(t)
	if err := os.RemoveAll(filepath.Join(w.home, "remote", "units")); err != nil {
		t.Fatal(err)
	}
	return w
}

// A unit whose fragment is not in home still reads the runtime first: state reports the
// facts of the runtime and judges nothing, while start, stop and pull refuse a host
// with no runtime, no Compose or rootful Podman before the error of the missing
// fragment, and hand back that error where the runtime answers; for a fragment that
// exists, the precedence of its own errors stands (ADR-061 decisions 45 and 47; ADR-047
// decision 68; S2b report §4 (cc) round 9).
func TestUnitMissingFragmentChecksRuntime(t *testing.T) {
	w := missingUnitWorld(t)
	w.none = true
	if _, err := w.unit("state"); !errors.Is(err, launch.ErrNoRuntime) {
		t.Errorf("state of no unit with no runtime: %v; want ErrNoRuntime", err)
	}
	w = missingUnitWorld(t)
	w.compose = false
	if _, err := w.unit("state"); !errors.Is(err, launch.ErrNoRuntime) || !strings.HasPrefix(err.Error(), "no container runtime: docker compose: ") {
		t.Errorf("state of no unit with no Compose: %v; want ErrNoRuntime naming docker compose", err)
	}
	w = missingUnitWorld(t)
	w.podman, w.rootful = true, true
	if r, err := w.unit("state"); err != nil || r.Runtime.Engine != "Podman Engine" || r.Runtime.Rootless || r.Runtime.Backend != "netavark" {
		t.Errorf("state of no unit on rootful Podman = %+v, %v; want the runtime rootful and no error", r.Runtime, err)
	}
	w = missingUnitWorld(t)
	if r, err := w.unit("state"); err != nil || r.Runtime.Engine != "Engine" || r.Runtime.Rootless || r.Container != nil || r.Network != nil {
		t.Errorf("state of no unit on Docker = %+v, %v; want the engine facts and no error", r, err)
	}
	for _, action := range []string{"start", "stop", "pull"} {
		w = missingUnitWorld(t)
		w.none = true
		if _, err := w.unit(action); !errors.Is(err, launch.ErrNoRuntime) {
			t.Errorf("%s of no unit with no runtime: %v; want ErrNoRuntime", action, err)
		}
		w = missingUnitWorld(t)
		w.podman, w.rootful = true, true
		if _, err := w.unit(action); !errors.Is(err, launch.ErrNoRuntime) || err.Error() != "no container runtime: podman: rootful Podman runs no unit of remote code" {
			t.Errorf("%s of no unit on rootful Podman: %v; want the rootful Podman refusal", action, err)
		}
		w = missingUnitWorld(t)
		if _, err := w.unit(action); !errors.Is(err, os.ErrNotExist) || errors.Is(err, launch.ErrNoRuntime) {
			t.Errorf("%s of no unit on Docker: %v; want the missing fragment error", action, err)
		}
	}

	w = newWorld(t)
	w.podman, w.rootful, w.badFragment = true, true, true
	if _, err := w.unit("start"); err == nil || !strings.Contains(err.Error(), "false schema") {
		t.Errorf("start of a fragment that does not read on rootful Podman: %v; want the fragment error before the rootful refusal", err)
	}
	w = newWorld(t)
	w.podman, w.rootful, w.extra = true, true, true
	if _, err := w.unit("start"); err == nil || !strings.Contains(err.Error(), "is not the fragment that install renders") {
		t.Errorf("start of a fragment that install does not render on rootful Podman: %v; want the fragment refusal before the rootful refusal", err)
	}
}

// A home whose path holds a character of a glob pattern still reports the target from
// the unit file beside a fragment that does not read, read from the literal directory
// (ADR-061 decision 48).
func TestUnitTargetOfAHomeThatHoldsAGlobCharacter(t *testing.T) {
	home := filepath.Join(t.TempDir(), "h[1]")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	w := newWorldIn(t, home)
	w.systemd, w.badFragment = true, true
	r, err := w.unit("state")
	if err == nil || r.Target != "systemd" {
		t.Errorf("state of a fragment that does not read in home %s: %+v, %v; want the error and target systemd", home, r, err)
	}
}
