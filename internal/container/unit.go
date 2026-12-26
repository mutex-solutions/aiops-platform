// SPDX-License-Identifier: Apache-2.0

package container

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The part Unit of the toolbox (ADR-061 decisions 47 and 48; ADR-047 decisions 30 to 33,
// 36 to 38, 45, 50 to 52 and 68 to 73; G3-D10, G3-D39): one action on the unit that
// install rendered under remote/units/<id>/ of a home. state reports facts and judges
// nothing; start makes the checks of ADR-047 decision 36 in the order of its decision 33
// before it attaches the kernel container, and returns a *launch.UnitRefusal for a check
// that fails; stop stops and removes the instance, detaches the kernel container and
// removes the network; pull pulls the image by its digest.

const (
	identity   = "/aiops/identity" // where a unit binds the directory of its instance
	unitUser   = "65532:65532"     // the user of every unit (ADR-047 decision 30)
	podmanName = "Podman Engine"   // the component that the server of Podman reports
	// unitBound is how long start waits for the service manager to run the container.
	unitBound = 2 * time.Minute
)

// spec is what the rendered fragment fixes, as docker compose config reads it: the
// unit name, which names the project, the container and the network; the image by
// digest; the user; and the one bind; and proxy, the network allow-list of a unit whose
// manifest lists network entries, nil for none (ADR-047, addition of 2026-12-23). odd says
// how a fragment is not of the shape that install renders, nil where it is.
type spec struct {
	file, name, image, digest, user, source string
	proxy                                   *proxySpec
	odd                                     error
}

// proxySpec is the second service of a fragment, aiops egress: its image by digest and the
// command that it runs, its entrypoint first.
type proxySpec struct {
	image   string
	command []string
}

// routed names the container of the allow-list of the unit and the one routed network,
// which holds that container alone.
func (s spec) routed() string { return s.name + "-egress" }

// spec reads the fragment of the plugin id of home through docker compose config, the
// reader of the program that runs it; no Compose is ErrNoRuntime. A fragment of another
// shape than install renders is read as far as it goes and noted in odd, which the
// actions that run the fragment refuse and state, which judges nothing, does not.
func (r Runtime) spec(ctx context.Context, home, id string) (spec, error) {
	s := spec{
		file:   filepath.Join(home, "remote", "units", filepath.FromSlash(id), "compose.yaml"),
		source: filepath.Join(home, filepath.FromSlash("remote/instances/"+id)),
	}
	if _, err := os.Stat(s.file); err != nil {
		return s, err
	}
	out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"compose", "-f", s.file, "config", "--format", "json"}})
	if err != nil {
		if _, verr := r.run(ctx, Cmd{Name: "docker", Args: []string{"compose", "version"}}); verr != nil {
			return s, fmt.Errorf("%w: docker compose: %v", launch.ErrNoRuntime, verr)
		}
		return s, fmt.Errorf("docker compose config of %s: %w", s.file, err)
	}
	var c struct {
		Name     string
		Services map[string]struct {
			ContainerName string `json:"container_name"`
			Image, User   string
			Entrypoint    []string
			Command       []string
			Networks      map[string]any
			Ports         []any
			Volumes       []struct {
				Type, Source, Target string
				ReadOnly             bool `json:"read_only"`
			}
		}
		Networks map[string]struct{ Name string }
	}
	if err := json.Unmarshal(out, &c); err != nil {
		return s, fmt.Errorf("docker compose config of %s: %w", s.file, err)
	}
	in, ok := c.Services["instance"]
	eg, two := c.Services["egress"]
	if two {
		s.proxy = &proxySpec{image: unescape(eg.Image), command: append(eg.Entrypoint, eg.Command...)}
		_, unit := eg.Networks["unit"]
		if _, on := eg.Networks["routed"]; len(c.Services) != 2 || eg.ContainerName != c.Name+"-egress" || eg.User != unitUser || len(eg.Volumes)+len(eg.Ports) > 0 ||
			len(eg.Networks) != 2 || !unit || !on || c.Networks["routed"].Name != eg.ContainerName || len(in.Networks) != 1 {
			s.odd = fmt.Errorf("%s is not the fragment that install renders", s.file)
		}
	}
	if !ok || !two && len(c.Services) != 1 || len(in.Volumes) != 1 || in.ContainerName != c.Name || c.Name != unitName(id) ||
		in.User != unitUser || in.Volumes[0].Type != "bind" || unescape(in.Volumes[0].Source) != s.source ||
		unescape(in.Volumes[0].Target) != identity || !in.Volumes[0].ReadOnly {
		s.odd = fmt.Errorf("%s is not the fragment that install renders", s.file)
	}
	s.name, s.image, s.user = c.Name, unescape(in.Image), in.User
	_, s.digest, _ = strings.Cut(s.image, "@")
	return s, nil
}

// unitName is the unit name of a plugin id (ADR-047 decision 46): remote-plugin-, then
// <owner>--<name> cut to its first 32 bytes with any hyphen at its end removed, then -
// and the first 16 hexadecimal digits of the SHA-256 of the id. It reads the convention
// that the renderer of install writes without importing the internal package of a plugin.
func unitName(id string) string {
	base := strings.Replace(id, "/", "--", 1)
	if len(base) > 32 {
		base = base[:32]
	}
	sum := sha256.Sum256([]byte(id))
	return "remote-plugin-" + strings.TrimRight(base, "-") + "-" + hex.EncodeToString(sum[:])[:16]
}

// unescape is a value of the fragment as the runtime reads it: docker compose config
// writes a $ that the renderer escaped as $$, the form of compose.yaml, and the run of
// the fragment mounts and pulls the single $ (ADR-048 decision 41; ADR-047 decision 33,
// its note of 2026-12-11).
func unescape(v string) string { return strings.ReplaceAll(v, "$$", "$") }

// inspected is what docker inspect reports of a container, in the fields that Unit
// reads.
type inspected struct {
	Name  string
	Image string
	State struct {
		Running  bool
		Pid      int
		ExitCode int
	}
	Config struct {
		Image, User     string
		Entrypoint, Cmd []string
		Labels          map[string]string
	}
	Mounts []struct {
		Type, Source, Destination string
		RW                        bool
	}
	NetworkSettings struct {
		Networks map[string]struct{ IPAddress string }
		Ports    map[string][]struct{ HostIP, HostPort string }
	}
	HostConfig struct {
		// AutoRemove is the --rm of the docker run that made the container, which the unit
		// file of a fragment writes and compose.yaml does not: a stopped container of the
		// unit name that binds the instance and carries it is removed before the service
		// manager starts the unit, and it does not tell a container of the unit file from
		// an operator's, since docker create --rm writes it too (ADR-047 decision 52, its
		// note of 2026-12-10, corrected 2026-12-11).
		AutoRemove bool
	}
}

// inspect returns what the runtime reports of the containers named, those that it holds.
func (r Runtime) inspect(ctx context.Context, names ...string) ([]inspected, error) {
	var all []inspected
	for _, n := range names {
		out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"container", "inspect", n}})
		if err != nil {
			if strings.Contains(err.Error(), "No such") || strings.Contains(err.Error(), "no such") {
				continue
			}
			return nil, fmt.Errorf("docker container inspect %s: %w", n, err)
		}
		var c []inspected
		if err := json.Unmarshal(out, &c); err != nil {
			return nil, fmt.Errorf("docker container inspect %s: %w", n, err)
		}
		all = append(all, c...)
	}
	return all, nil
}

// facts is what one read of the runtime found.
type facts struct {
	podman    bool
	report    launch.UnitReport
	c, proxy  *inspected
	proxied   *launch.UnitContainer // what is reported of proxy
	out       *launch.UnitNetwork   // the routed network of proxy
	kernels   []inspected
	subnets   []netip.Prefix
	madeByFrg bool
	unitMade  bool
}

// engine reads the runtime facts that do not require a unit fragment.
func (r Runtime) engine(ctx context.Context) (facts, error) {
	srv, err := r.server(ctx)
	if err != nil {
		return facts{}, err
	}
	f := facts{podman: srv.podman()}
	rep := &f.report
	if len(srv.Components) > 0 {
		rep.Runtime.Engine = srv.Components[0].Name
	}
	if f.podman {
		out, err := r.run(ctx, Cmd{Name: "podman", Args: []string{"info", "--format", "{{.Host.Security.Rootless}} {{.Host.NetworkBackend}}"}})
		if err != nil {
			return f, fmt.Errorf("%w: podman: %v", launch.ErrNoRuntime, err)
		}
		rootless, backend, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		sock, err := r.socketRootless(ctx)
		if err != nil {
			return f, err
		}
		rep.Runtime.Rootless, rep.Runtime.Backend = rootless == "true" && sock, backend
	} else {
		rep.Runtime.Rootless = slices.ContainsFunc(srv.Components, func(c struct{ Name string }) bool { return c.Name == "rootlesskit" })
	}
	return f, nil
}

// read reads the runtime, the target and the unit of s in home, as facts (ADR-047
// decision 38, its note of 2026-12-07).
func (r Runtime) read(ctx context.Context, home string, s spec) (facts, error) {
	f, err := r.engine(ctx)
	if err != nil {
		return f, err
	}
	rep := &f.report
	rep.Target = r.target(ctx, s.name)
	if f.podman && !rep.Runtime.Rootless {
		return f, nil
	}
	// The kernel containers: the running containers with a read-write bind of <home>/run
	// at the same path (ADR-047 decision 33).
	out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"ps", "-q", "--no-trunc"}})
	if err != nil {
		return f, fmt.Errorf("docker ps: %w", err)
	}
	all, err := r.inspect(ctx, strings.Fields(string(out))...)
	if err != nil {
		return f, err
	}
	for _, c := range all {
		if c.State.Running && kernelOf(c, home) {
			f.kernels = append(f.kernels, c)
			rep.Kernels = append(rep.Kernels, strings.TrimPrefix(c.Name, "/"))
		}
	}
	cs, err := r.inspect(ctx, s.name)
	if err != nil {
		return f, err
	}
	if len(cs) == 1 {
		c := cs[0]
		// Every home's fragment names its project by the unit name, which the id alone
		// gives, so the fragment of this home made the container only where it binds the
		// instance of this home too (ADR-047 decision 33).
		f.c, f.madeByFrg = &c, c.Config.Labels["com.docker.compose.project"] == s.name && r.binds(c, s)
		// The unit file that install renders from the fragment runs its instance through a
		// docker run --rm, which docker reports as HostConfig.AutoRemove: the container of
		// that file is told so from one that the fragment did not make (ADR-047 decision
		// 52, its note of 2026-12-10).
		f.unitMade = c.HostConfig.AutoRemove
		if rep.Container, err = r.reported(ctx, f.podman, s.name, s.image, c); err != nil {
			return f, err
		}
	}
	if rep.Network, f.subnets, err = r.network(ctx, s.name, f.podman, all); err != nil {
		return f, err
	}
	if rep.Network != nil {
		for _, k := range rep.Kernels {
			rep.Attached = rep.Attached || slices.Contains(rep.Network.Members, k)
		}
	}
	if s.proxy == nil {
		return f, nil
	}
	if cs, err = r.inspect(ctx, s.routed()); err == nil && len(cs) == 1 {
		f.proxy = &cs[0]
		f.proxied, err = r.reported(ctx, f.podman, s.routed(), s.proxy.image, cs[0])
	}
	if err == nil {
		f.out, _, err = r.network(ctx, s.routed(), f.podman, all)
	}
	return f, err
}

// reported is what the runtime reports of the container c of name, with its address on the
// network of that name, and with image in the place of the reference by digest that names
// the same repository.
func (r Runtime) reported(ctx context.Context, podman bool, name, image string, c inspected) (*launch.UnitContainer, error) {
	uc := &launch.UnitContainer{Name: strings.TrimPrefix(c.Name, "/"), Running: c.State.Running, Image: c.Config.Image, Digest: c.Image, User: c.Config.User, HostUID: -1}
	for _, m := range c.Mounts {
		uc.Binds = append(uc.Binds, launch.Bind{Source: m.Source, Target: m.Destination, ReadOnly: !m.RW})
	}
	for n, nw := range c.NetworkSettings.Networks {
		uc.Networks = append(uc.Networks, n)
		if n == name {
			uc.Address = nw.IPAddress
		}
	}
	slices.Sort(uc.Networks)
	for p, bs := range c.NetworkSettings.Ports {
		if slices.ContainsFunc(bs, func(b struct{ HostIP, HostPort string }) bool { return b.HostPort != "" }) {
			uc.Ports = append(uc.Ports, p)
		}
	}
	if podman {
		var err error
		if uc.Digest, uc.Digests, err = r.podmanImage(ctx, name); err != nil {
			return nil, err
		}
	} else { // the classic store of Docker reports the id of the image as .Image
		uc.Digests, _ = r.repoDigests(ctx, "docker", c.Image)
	}
	for i, x := range uc.Digests {
		if fullName(untagged(x)) == fullName(untagged(image)) {
			uc.Digests[i] = image
		}
	}
	if c.State.Running && c.State.Pid > 0 {
		if uid, err := r.hostUID(c.State.Pid); err == nil {
			uc.HostUID = uid
		}
	}
	return uc, nil
}

// kernelOf reports whether the container c is a kernel container of home, by its
// read-write bind of <home>/run at the same path (ADR-047 decision 33).
func kernelOf(c inspected, home string) bool {
	run := filepath.Join(home, "run")
	return slices.ContainsFunc(c.Mounts, func(m struct {
		Type, Source, Destination string
		RW                        bool
	}) bool {
		return m.Type == "bind" && m.RW && m.Source == run && m.Destination == run
	})
}

// target is systemd where the service manager holds a unit of the name, and compose
// otherwise, a host with no systemctl among them (ADR-061 decision 48).
func (r Runtime) target(ctx context.Context, name string) string {
	out, err := r.run(ctx, Cmd{Name: "systemctl", Args: []string{"show", name + ".service", "--property", "LoadState", "--value"}})
	if err == nil && strings.TrimSpace(string(out)) == "loaded" {
		return "systemd"
	}
	return "compose"
}

// podmanImage reads the manifest digest of the image of the container name and the
// references by digest under which Podman holds it (ADR-047 decision 73).
func (r Runtime) podmanImage(ctx context.Context, name string) (string, []string, error) {
	out, err := r.run(ctx, Cmd{Name: "podman", Args: []string{"container", "inspect", "--format", "{{.ImageDigest}} {{.Image}}", name}})
	if err != nil {
		return "", nil, fmt.Errorf("podman container inspect %s: %w", name, err)
	}
	digest, image, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	refs, err := r.repoDigests(ctx, "podman", image)
	return digest, refs, err
}

// repoDigests reads the references by digest under which the runtime prog holds image.
func (r Runtime) repoDigests(ctx context.Context, prog, image string) ([]string, error) {
	out, err := r.run(ctx, Cmd{Name: prog, Args: []string{"image", "inspect", "--format", "{{json .RepoDigests}}", image}})
	var refs []string
	if err == nil {
		err = json.Unmarshal(out, &refs)
	}
	if err != nil {
		return nil, fmt.Errorf("%s image inspect %s: %w", prog, image, err)
	}
	return refs, nil
}

// hostUID is the uid of the process pid as the host sees it, from /proc, or the seam
// of a test.
func (r Runtime) hostUID(pid int) (int, error) {
	if r.UID != nil {
		return r.UID(pid)
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return -1, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "Uid:"); ok && len(strings.Fields(v)) > 0 {
			return strconv.Atoi(strings.Fields(v)[0])
		}
	}
	return -1, errors.New("no Uid line")
}

// network reports the network name, nil where the runtime holds none: whether it is
// internal, an address of the host in one of its subnets, its members, and on Podman
// the fields of ADR-047 decision 68, read with podman, whose compatible API answers no
// inspect of a network with no gateway. On Podman the members are the running containers
// of all that the network names.
func (r Runtime) network(ctx context.Context, name string, podman bool, all []inspected) (*launch.UnitNetwork, []netip.Prefix, error) {
	absent := func(err error) bool {
		e := err.Error()
		return strings.Contains(e, "not found") || strings.Contains(e, "No such") || strings.Contains(e, "no such") || strings.Contains(e, "unable to find")
	}
	var u *launch.UnitNetwork
	var subnets []netip.Prefix
	if podman {
		out, err := r.run(ctx, Cmd{Name: "podman", Args: []string{"network", "inspect", name}})
		if err != nil && absent(err) {
			return nil, nil, nil
		}
		var raw []map[string]any
		if err == nil {
			err = json.Unmarshal(out, &raw)
		}
		if err != nil || len(raw) != 1 {
			return nil, nil, fmt.Errorf("podman network inspect %s: %v", name, err)
		}
		m := raw[0]
		u = &launch.UnitNetwork{Name: name, Options: map[string]string{}}
		u.Driver, _ = m["driver"].(string)
		u.Internal, _ = m["internal"].(bool)
		u.IPv6, _ = m["ipv6_enabled"].(bool)
		u.Resolver, _ = m["dns_enabled"].(bool)
		sub, _ := m["subnets"].([]any)
		u.Subnets = len(sub)
		for _, s := range sub {
			if sm, ok := s.(map[string]any); ok {
				if p, err := netip.ParsePrefix(fmt.Sprint(sm["subnet"])); err == nil {
					subnets = append(subnets, p)
				}
			}
		}
		if o, ok := m["options"].(map[string]any); ok {
			for k, v := range o {
				u.Options[k] = fmt.Sprint(v)
			}
		}
		for _, c := range all {
			if _, on := c.NetworkSettings.Networks[name]; on && c.State.Running {
				u.Members = append(u.Members, strings.TrimPrefix(c.Name, "/"))
			}
		}
	} else {
		out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"network", "inspect", name}})
		if err != nil && absent(err) {
			return nil, nil, nil
		}
		var ns []struct {
			Name, Driver         string
			Internal, EnableIPv6 bool
			Options              map[string]string
			IPAM                 struct{ Config []struct{ Subnet string } }
			Containers           map[string]struct{ Name string }
		}
		if err == nil {
			err = json.Unmarshal(out, &ns)
		}
		if err != nil || len(ns) != 1 {
			return nil, nil, fmt.Errorf("docker network inspect %s: %v", name, err)
		}
		n := ns[0]
		u = &launch.UnitNetwork{Name: n.Name, Internal: n.Internal, Driver: n.Driver, IPv6: n.EnableIPv6, Resolver: true, Options: n.Options}
		for _, c := range n.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil {
				subnets = append(subnets, p)
			}
		}
		u.Subnets = len(subnets)
		for _, c := range n.Containers {
			u.Members = append(u.Members, c.Name)
		}
	}
	slices.Sort(u.Members)
	addrs, err := r.addrs()
	if err != nil {
		return nil, nil, err
	}
	for _, a := range addrs {
		if slices.ContainsFunc(subnets, func(p netip.Prefix) bool { return p.Contains(a) }) {
			u.HostAddress = a.String()
		}
	}
	return u, subnets, nil
}

// addrs are the addresses of the interfaces of the host, or the seam of a test.
func (r Runtime) addrs() ([]netip.Addr, error) {
	if r.Addrs != nil {
		return r.Addrs()
	}
	as, err := net.InterfaceAddrs()
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out, err
}

// Unit runs one action on the unit of q.ID in q.Home (ADR-061 decision 47). A read of
// the fragment or of the runtime that fails reports the target with its error, for the
// unit name of the fragment, or of the unit file that install rendered beside it where
// the fragment does not read, so that the commands name the stop and the restart of
// that target (decisions 48, 49 and 73).
func (r Runtime) Unit(ctx context.Context, q launch.UnitRequest) (launch.UnitReport, error) {
	s, err := r.spec(ctx, q.Home, q.ID)
	// Start reads state before checking that a unit exists. Preserve a
	// missing runtime's refusal even when there is no fragment to parse.
	if errors.Is(err, os.ErrNotExist) {
		if _, e := r.run(ctx, Cmd{Name: "docker", Args: []string{"compose", "version"}}); e != nil {
			err = fmt.Errorf("%w: docker compose: %v", launch.ErrNoRuntime, e)
		} else if f, e := r.engine(ctx); e != nil {
			err = e
		} else if q.Action == "state" {
			return f.report, nil
		} else if f.podman && !f.report.Runtime.Rootless {
			err = fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)
		}
	}
	if err == nil && q.Action != "state" {
		err = s.odd
	}
	if err != nil {
		var target string
		files, _ := fs.Glob(os.DirFS(filepath.Dir(s.file)), "*.service")
		files = slices.DeleteFunc(files, func(f string) bool { return strings.HasSuffix(f, "-egress.service") })
		if len(files) == 1 {
			target = r.target(ctx, strings.TrimSuffix(files[0], ".service"))
		}
		return launch.UnitReport{Target: target}, err
	}
	f, err := r.read(ctx, q.Home, s)
	if err != nil {
		return launch.UnitReport{Target: r.target(ctx, s.name)}, err
	}
	if q.Action != "state" && f.podman && !f.report.Runtime.Rootless {
		return f.report, fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)
	}
	switch q.Action {
	case "state":
		return f.report, nil
	case "pull":
		return r.pull(ctx, s, f)
	case "stop":
		return r.stop(ctx, q, s, f)
	case "start":
		return r.start(ctx, q, s, f)
	}
	return launch.UnitReport{}, fmt.Errorf("Unit has no action %q", q.Action)
}

// stop stops and removes the container of the unit name that binds the directory of the
// instance of this home, detaches each kernel container of the home, a stopped one too,
// and removes the network: on the systemd target the service manager stops the unit
// first, where the file that it loads is the one that install rendered, as start asks
// (ADR-047 decision 37, its decision 46). Every container that names the network is read before
// anything is stopped, and another container than the instance and the kernel containers
// keeps the network and the instance as they are, which stop names. A container of the
// name that binds no directory of the instance of this home is the instance of another
// home, which it leaves with its network: no unit of this home runs, which is no error
// (decision 33).
func (r Runtime) stop(ctx context.Context, q launch.UnitRequest, s spec, f facts) (launch.UnitReport, error) {
	if f.c != nil && !slices.ContainsFunc(f.report.Container.Binds, func(b launch.Bind) bool { return b.Source == s.source }) {
		return f.report, r.removeImage(ctx, q, s, f.podman)
	}
	nets := map[string][]string{} // the kernel containers on each network that is there
	for _, n := range []*launch.UnitNetwork{f.report.Network, f.out} {
		if n == nil {
			continue
		}
		// Every container that names the network, a stopped one too, which the members of
		// the network do not list: a stopped kernel container that still names a network
		// that is gone does not start again.
		out, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"ps", "-aq", "--no-trunc", "--filter", "network=" + n.Name}})
		if err != nil {
			return f.report, fmt.Errorf("docker ps -a of the network %s: %w", n.Name, err)
		}
		named, err := r.inspect(ctx, strings.Fields(string(out))...)
		if err != nil {
			return f.report, err
		}
		nets[n.Name] = nil
		for _, c := range named {
			switch k := strings.TrimPrefix(c.Name, "/"); {
			case k == s.name || s.proxy != nil && k == s.routed(): // the unit, removed below
			case !kernelOf(c, q.Home):
				return f.report, fmt.Errorf("the container %s names the network %s and is neither the instance nor a kernel container of %s: nothing was stopped", k, n.Name, q.Home)
			default:
				nets[n.Name] = append(nets[n.Name], k)
			}
		}
	}
	if f.report.Target == "systemd" {
		// The service manager stops the unit of this home; where the file that it loads is
		// another file, the unit of another site of the same id, that one command is skipped
		// and the stop goes on with the instance and the network, since no container outlives
		// the files that describe it (ADR-047 decision 37, its decision 46).
		if err := r.loaded(ctx, s, f.podman, "stopped"); err == nil {
			if _, err := r.run(ctx, Cmd{Name: "systemctl", Args: []string{"stop", s.name + ".service"}}); err != nil {
				return f.report, fmt.Errorf("systemctl stop %s.service: %w", s.name, err)
			}
		}
	}
	for name, c := range map[string]*inspected{s.name: f.c, s.routed(): f.proxy} {
		if c == nil {
			continue
		}
		if _, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"rm", "-f", name}}); err != nil && !strings.Contains(err.Error(), "No such") {
			return f.report, fmt.Errorf("docker rm -f %s: %w", name, err)
		}
	}
	for n, kernels := range nets {
		for _, k := range kernels {
			if _, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"network", "disconnect", n, k}}); err != nil {
				return f.report, fmt.Errorf("docker network disconnect %s %s: %w", n, k, err)
			}
		}
		if _, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"network", "rm", n}}); err != nil {
			return f.report, fmt.Errorf("docker network rm %s: %w", n, err)
		}
	}
	if err := r.removeImage(ctx, q, s, f.podman); err != nil {
		return f.report, err
	}
	f, err := r.read(ctx, q.Home, s)
	return f.report, err
}

// removeImage removes the image of the unit where q asks it, the image that a run pulled,
// whether or not the container of the unit name was this home's: an image that the
// runtime does not hold, or that another container uses, stays, which is no error.
func (r Runtime) removeImage(ctx context.Context, q launch.UnitRequest, s spec, podman bool) error {
	if !q.RemoveImage {
		return nil
	}
	prog := "docker"
	if podman {
		prog = "podman"
	}
	_, err := r.run(ctx, Cmd{Name: prog, Args: []string{"image", "rm", s.image}})
	if err == nil || slices.ContainsFunc([]string{"No such", "not known", "conflict", "in use"}, func(w string) bool { return strings.Contains(err.Error(), w) }) {
		return nil
	}
	return fmt.Errorf("%s image rm %s: %w", prog, s.image, err)
}

// pull pulls the image of the unit by its digest where the runtime does not hold it
// under that reference, and then holds that it does: Held says whether it did before
// (ADR-061 decision 54, the step image).
func (r Runtime) pull(ctx context.Context, s spec, f facts) (launch.UnitReport, error) {
	held, _, err := r.held(ctx, f.podman, s.image)
	if err != nil {
		return f.report, err
	}
	f.report.Held = held
	if !held {
		if err := r.pullImage(ctx, "docker", s.image, Stale); err != nil {
			return f.report, fmt.Errorf("docker pull %s: %w", s.image, err)
		}
	}
	if ok, _, err := r.held(ctx, f.podman, s.image); err != nil || !ok {
		after := fmt.Errorf("after the pull the container runtime holds no image under %s, the pinned digest %s: %v", s.image, s.digest, err)
		if !held {
			cleanup, cancel := detached(ctx)
			defer cancel()
			prog := "docker"
			if f.podman {
				prog = "podman"
			}
			if _, rerr := r.run(cleanup, Cmd{Name: prog, Args: []string{"image", "rm", s.image}}); rerr != nil {
				after = errors.Join(after, fmt.Errorf("%s image rm %s: %w", prog, s.image, rerr))
			}
		}
		return f.report, after
	}
	return f.report, nil
}

// binds reports whether c binds the directory of the instance of the unit, and nothing
// else, read-only at /aiops/identity.
func (r Runtime) binds(c inspected, s spec) bool {
	return len(c.Mounts) == 1 && c.Mounts[0].Type == "bind" && c.Mounts[0].Source == s.source && c.Mounts[0].Destination == identity && !c.Mounts[0].RW
}

// refusal is a check of start that failed.
func refusal(point, object string, found ...string) *launch.UnitRefusal {
	return &launch.UnitRefusal{Point: point, Object: object, Found: found}
}

// judgeNetwork makes the network checks of ADR-047 decision 36 on n, with the list of its
// decision 68 on Podman: the members may be the instance, its proxy and the kernel
// containers.
func judgeNetwork(f facts, s spec) *launch.UnitRefusal {
	n, name := f.report.Network, s.name
	if f.podman {
		rt := f.report.Runtime
		switch {
		case rt.Backend != "netavark":
			return refusal(launch.PointBackend, name, rt.Backend)
		case n.Driver != "bridge":
			return refusal(launch.PointDriver, name, n.Driver)
		case !n.Internal:
			return refusal(launch.PointInternal, name)
		case n.IPv6:
			return refusal(launch.PointIPv6, name)
		case !n.Resolver:
			return refusal(launch.PointResolver, name)
		case n.Subnets != 1:
			return refusal(launch.PointSubnets, name, strconv.Itoa(n.Subnets))
		case len(n.Options) > 0:
			var o []string
			for k, v := range n.Options {
				o = append(o, k+"="+v)
			}
			slices.Sort(o)
			return refusal(launch.PointOptions, name, o...)
		}
	} else {
		switch {
		case !n.Internal:
			return refusal(launch.PointInternal, name)
		case n.HostAddress != "":
			return refusal(launch.PointHostAddress, name, n.HostAddress)
		case len(f.subnets) == 0:
			return &launch.UnitRefusal{Point: launch.PointHostAddress, Object: name, Unreported: true}
		}
	}
	for _, m := range n.Members {
		if m != name && !slices.Contains(f.report.Kernels, m) && (s.proxy == nil || m != s.routed()) {
			return refusal(launch.PointMember, name, m)
		}
	}
	return nil
}

// judgeContainer makes the checks of the instance of ADR-047 decisions 30, 36 and 73. On
// Docker the image is the pinned one where the container reports the pinned digest, or,
// on the classic store, which reports the id of the image, where the runtime holds its
// image under the reference of the unit.
func (r Runtime) judgeContainer(f facts, s spec) *launch.UnitRefusal {
	return judge(f.podman, f.report.Container, f.c, s.name, s.image, []string{s.name}, func() *launch.UnitRefusal {
		if r.binds(*f.c, s) {
			return nil
		}
		var b []string
		for _, x := range f.report.Container.Binds {
			b = append(b, x.Source)
		}
		return refusal(launch.PointBinds, s.name, b...)
	})
}

// judge makes the checks of the container c, raw of the runtime, that the two containers of
// a unit share; own are those of one alone.
func judge(podman bool, c *launch.UnitContainer, raw *inspected, name, image string, networks []string, own func() *launch.UnitRefusal) *launch.UnitRefusal {
	if c == nil {
		return refusal(launch.PointNotUnit, name, "not running")
	}
	if !c.Running {
		return refusal(launch.PointNotUnit, name, "not running", "exit status "+strconv.Itoa(raw.State.ExitCode))
	}
	_, digest, _ := strings.Cut(image, "@")
	pinned, held := c.Digest == digest, slices.Contains(c.Digests, image)
	switch {
	case podman && !(pinned && held):
		return refusal(launch.PointImage, name, append([]string{c.Digest}, c.Digests...)...)
	case !podman && !pinned && !held:
		return refusal(launch.PointImage, name, c.Digest)
	case c.User != unitUser:
		return refusal(launch.PointUser, name, c.User)
	}
	if x := own(); x != nil {
		return x
	}
	switch {
	case !slices.Equal(c.Networks, networks) || len(c.Ports) > 0:
		return refusal(launch.PointNotUnit, name, append(c.Networks, c.Ports...)...)
	case c.HostUID < 0:
		return &launch.UnitRefusal{Point: launch.PointUID, Object: name, Unreported: true}
	case c.HostUID == 0 || c.HostUID == os.Getuid():
		return refusal(launch.PointUID, name, strconv.Itoa(c.HostUID))
	}
	return nil
}

// judgeRouted holds the routed network of the allow-list to a bridge that is not internal,
// has no IPv6 and holds the proxy alone, so that no other container has a route through it.
func judgeRouted(f facts, s spec) *launch.UnitRefusal {
	const point = "routed network"
	switch n := f.out; {
	case n == nil:
		return refusal(point, s.routed(), "absent")
	case n.Driver != "bridge" || n.Internal || n.IPv6:
		return refusal(point, s.routed(), "driver "+n.Driver, fmt.Sprintf("internal %t", n.Internal), fmt.Sprintf("IPv6 %t", n.IPv6))
	}
	for _, m := range f.out.Members {
		if m != s.routed() {
			return refusal(launch.PointMember, s.routed(), m)
		}
	}
	return nil
}

// judgeProxy makes the checks of the allow-list of a unit, nil for a unit with none: its
// routed network, and its container as that of the instance, which binds nothing and runs
// the command of the fragment.
func judgeProxy(f facts, s spec) *launch.UnitRefusal {
	if s.proxy == nil {
		return nil
	}
	if x := judgeRouted(f, s); x != nil {
		return x
	}
	return judge(f.podman, f.proxied, f.proxy, s.routed(), s.proxy.image, []string{s.name, s.routed()}, func() *launch.UnitRefusal {
		switch ran := slices.Concat(f.proxy.Config.Entrypoint, f.proxy.Config.Cmd); {
		case len(f.proxy.Mounts) > 0:
			return refusal(launch.PointBinds, s.routed(), f.proxy.Mounts[0].Source)
		case !slices.Equal(ran, s.proxy.command):
			return refusal(launch.PointNotUnit, s.routed(), "another command: "+strings.Join(ran, " "))
		}
		return nil
	})
}

// start runs the unit and attaches the kernel container in the order of ADR-047
// decision 33 with the checks of its decision 36 (G3-D39): the kernel containers of the
// home and a network of the unit name that exists are read first, and a refusal there
// starts nothing; then a container of the unit name that binds another directory is
// refused, one that agrees with the fragment is left running, one that a run of the
// fragment made, in the compose form of that file or in the form of the unit file that
// install renders from it, is made again, and any other is refused with the difference
// named; then the fragment runs, or on the systemd target the service manager, once the
// container that its docker run --name holds is removed (decision 52); then the
// network and the container are checked, and a refusal stops the instance that this run
// started and leaves the kernel container unattached; only then is the kernel container
// attached by a connect on both Docker and rootless Podman, with no detach: the kernel
// starts on the store network (ADR-047 decision 45 and decision 69, as amended by the
// ADR-064 decision 36 addition of 2026-12-19), and the members are read again. Any error
// once the fragment ran stops the instance that this run started.
func (r Runtime) start(ctx context.Context, q launch.UnitRequest, s spec, f facts) (_ launch.UnitReport, err error) {
	var made []string // the containers that this run started
	defer func() {
		var x *launch.UnitRefusal
		if len(made) == 0 || err == nil {
			return
		}
		dctx, cancel := detached(ctx)
		defer cancel()
		for _, n := range made {
			_, _ = r.run(dctx, Cmd{Name: "docker", Args: []string{"rm", "-f", n}})
		}
		if !slices.Contains(made, s.name) {
			return
		}
		if errors.As(err, &x) {
			x.Stopped = true
		} else {
			err = fmt.Errorf("%w: the instance that this run started was stopped", err)
		}
	}()
	if len(f.report.Kernels) > 1 {
		return f.report, refusal(launch.PointKernels, filepath.Join(q.Home, "run"), f.report.Kernels...)
	}
	if f.report.Network != nil {
		if x := judgeNetwork(f, s); x != nil {
			return f.report, x
		}
	}
	if f.out != nil {
		if x := judgeRouted(f, s); x != nil {
			return f.report, x
		}
	}
	instance, replace := "started", false
	if f.c != nil {
		x := r.judgeContainer(f, s)
		switch {
		case !r.binds(*f.c, s):
			return f.report, refusal(launch.PointNotUnit, s.name, "another bind")
		case x == nil:
			instance = "running"
		case f.madeByFrg: // the fragment makes it again
			replace = true
		case !f.c.State.Running && f.report.Target == "systemd" && f.unitMade:
			// The unit file that install renders from the fragment makes it again: its
			// docker run --rm holds the name, which docker reports as AutoRemove.
			replace = true
		default: // a container that the fragment did not make
			return f.report, x
		}
	}
	// A proxy that is absent, stopped or not that of the fragment, as after a change of the
	// allow-list, runs again: Compose replaces it alone, and the service manager restarts it
	// with the instance.
	x := judgeProxy(f, s)
	if p := f.proxy; x != nil && p != nil && p.Config.Labels["com.docker.compose.project"] != s.name && !(f.report.Target == "systemd" && p.HostConfig.AutoRemove) {
		return f.report, x
	}
	if instance == "started" || x != nil {
		var run, old []string // what this run starts, and what holds a name that it needs
		if x != nil {
			run = append(run, s.routed())
		}
		if f.report.Target == "systemd" {
			verb := "start"
			if instance == "running" {
				instance, verb, replace = "started", "restart", f.madeByFrg
			}
			if replace {
				old = append(old, s.name)
			}
			if x != nil && f.proxy != nil {
				old = append(old, s.routed())
			}
			var started bool
			if started, err = r.systemdStart(ctx, s, f.podman, verb, old); started {
				made = append(run, s.name)
			}
		} else {
			if made = run; instance == "started" {
				made = append(made, s.name)
			}
			if _, err = r.run(ctx, Cmd{Name: "docker", Args: []string{"compose", "-f", s.file, "up", "-d"}}); err != nil {
				err = fmt.Errorf("docker compose -f %s up -d: %w", s.file, err)
			}
		}
		if err != nil {
			return f.report, err
		}
	}
	if f, err = r.read(ctx, q.Home, s); err != nil {
		return f.report, err
	}
	if f.report.Network == nil {
		return f.report, refusal(launch.PointNotUnit, s.name, "no network")
	}
	if x := judgeNetwork(f, s); x != nil {
		return f.report, x
	}
	if x := cmp.Or(r.judgeContainer(f, s), judgeProxy(f, s)); x != nil {
		return f.report, x
	}
	st := &launch.UnitStarted{Instance: instance, Kernel: "none"}
	if len(f.kernels) == 1 {
		k := f.kernels[0]
		kname := strings.TrimPrefix(k.Name, "/")
		if f.report.Attached {
			st.Kernel = "already-attached"
		} else {
			prog := "docker"
			if f.podman {
				prog = "podman"
			}
			if _, err := r.run(ctx, Cmd{Name: prog, Args: []string{"network", "connect", s.name, kname}}); err != nil {
				return f.report, fmt.Errorf("%s network connect %s %s: %w", prog, s.name, kname, err)
			}
			st.Kernel = "attached"
			disconnect := func(cause error) error {
				cleanup, cancel := detached(ctx)
				defer cancel()
				if _, err := r.run(cleanup, Cmd{Name: prog, Args: []string{"network", "disconnect", s.name, kname}}); err != nil {
					return errors.Join(cause, fmt.Errorf("%s network disconnect %s %s: %w", prog, s.name, kname, err))
				}
				return cause
			}
			if f, err = r.read(ctx, q.Home, s); err != nil {
				return f.report, disconnect(err)
			}
			if x := judgeNetwork(f, s); x != nil {
				return f.report, disconnect(x)
			}
		}
	}
	f.report.Started = st
	return f.report, nil
}

// loaded holds the unit that the service manager loads for s to the file that install
// rendered beside the fragment, on Podman its podman/ form: the unit name is a function
// of the id alone, and another is the unit of a site of the same id, whose unit this home
// neither starts nor stops (ADR-047 decision 46). what names the action in the words of a
// refusal.
func (r Runtime) loaded(ctx context.Context, s spec, podman bool, what string) error {
	dir := filepath.Dir(s.file)
	if podman {
		dir = filepath.Join(dir, "podman")
	}
	units := []string{s.name}
	if s.proxy != nil {
		units = append(units, s.routed())
	}
	for _, u := range units {
		mine := filepath.Join(dir, u+".service")
		out, err := r.run(ctx, Cmd{Name: "systemctl", Args: []string{"show", u + ".service", "--property", "FragmentPath", "--value"}})
		loaded := strings.TrimSpace(string(out))
		a, aerr := os.ReadFile(loaded)
		b, berr := os.ReadFile(mine)
		if err = errors.Join(err, aerr, berr); err == nil && !bytes.Equal(a, b) {
			err = errors.New("the files differ")
		}
		if err != nil {
			return fmt.Errorf("the service manager loads %s.service from %q, which is not the unit that install rendered at %s: nothing was %s: %w", u, loaded, mine, what, err)
		}
	}
	return nil
}

// systemdStart asks the service manager to start the unit, where the file that it loaded
// is the one that install rendered beside the fragment, on Podman its podman/ form: the
// unit name is a function of the id alone, and another is the unit of a site of the same
// id, which would run on that site's home (ADR-047 decision 46). It first removes the
// containers old, which hold a name of the unit and which a run of the fragment of this
// home made, in the compose form or in the form of that file: the docker run of the unit
// fails on its name once systemctl start has returned. Then it waits for its containers to
// run, within unitBound. verb is start, or restart for an instance that runs. It reports
// whether it started the unit, from the systemctl start on.
func (r Runtime) systemdStart(ctx context.Context, s spec, podman bool, verb string, old []string) (started bool, err error) {
	if err := r.loaded(ctx, s, podman, "started"); err != nil {
		return false, err
	}
	for _, n := range old {
		if _, err := r.run(ctx, Cmd{Name: "docker", Args: []string{"rm", "-f", n}}); err != nil && !strings.Contains(err.Error(), "No such") {
			return false, fmt.Errorf("docker rm -f %s, the container that the fragment made: %w", n, err)
		}
	}
	if _, err := r.run(ctx, Cmd{Name: "systemctl", Args: []string{verb, s.name + ".service"}}); err != nil {
		return true, fmt.Errorf("systemctl %s %s.service: %w", verb, s.name, err)
	}
	names := []string{s.name}
	if s.proxy != nil {
		names = append(names, s.routed())
	}
	ctx, cancel := context.WithTimeout(ctx, unitBound)
	defer cancel()
	for {
		cs, err := r.inspect(ctx, names...)
		if err == nil && len(cs) == len(names) && !slices.ContainsFunc(cs, func(c inspected) bool { return !c.State.Running }) {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return true, fmt.Errorf("the service manager started %s.service, and no container %s ran within %v", s.name, strings.Join(names, " or "), unitBound)
		case <-time.After(time.Second):
		}
	}
}
