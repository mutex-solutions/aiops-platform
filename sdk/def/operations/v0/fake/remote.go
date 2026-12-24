// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// remoteID is what a home holds of a remote plugin id of 0.5: its unit files, whether they
// are what install renders, its line of the endpoint table and the fingerprint of its pin.
type remoteID struct {
	unit, tampered bool
	endpoint, pin  string
}

// runtime is the container runtime of the fake, which Runtime sets.
type runtime struct {
	Runtime
	running, attached map[string]bool
	units             []string // the actions of Unit, "<action> <id>"
}

// SetRuntime sets what the container runtime answers from then on: the units of Running
// run, every other unit is stopped, and the kernel container is attached to none.
func (f *Fake) SetRuntime(r Runtime) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.run = runtime{Runtime: r, running: map[string]bool{}, attached: map[string]bool{}, units: f.run.units}
	for _, id := range r.Running {
		f.run.running[id] = true
	}
}

// Units returns the actions of the container runtime so far, "<action> <id>", in order.
func (f *Fake) Units() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.run.units)
}

// A failed stop leaves the original instance running. Record the stage
// with the error rather than consulting the mutable runtime a second time.
type restartStopError struct{ error }

// unit is one action of Unit on the unit of id, or a restart, its stop and its start:
// the instance and the kernel outcome of a start, the failures that Runtime names, and
// ErrNoRuntime where it is none.
func (f *Fake) unit(action, id string) (instance, kernel string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rt, restart := &f.run, action == "restart"
	if restart {
		rt.units = append(rt.units, "stop "+id)
		if !rt.None && rt.StopFails {
			return "", "", restartStopError{fmt.Errorf("the stop of %s fails", id)}
		}
		action = "start"
	}
	rt.units = append(rt.units, action+" "+id)
	switch {
	case rt.None:
		return "", "", fmt.Errorf("%w: the fake holds none", launch.ErrNoRuntime)
	case action == "stop" && rt.StopFails:
		return "", "", fmt.Errorf("the stop of %s fails", id)
	case action == "stop" || restart: // the stop detaches the kernel container
		delete(rt.running, id)
		delete(rt.attached, id)
	}
	switch {
	case action != "start":
		return "", "", nil
	case restart && rt.RestartFails:
		return "", "", fmt.Errorf("the start of %s fails", id)
	}
	instance, kernel = "running", "none"
	if !rt.running[id] {
		instance, rt.running[id] = "started", true
	}
	switch {
	case rt.Kernel == "":
	case rt.attached[id]:
		kernel = "already-attached"
	default:
		kernel, rt.attached[id] = "attached", true
	}
	return instance, kernel, nil
}

func (f *Fake) runtime() runtime {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.run
	r.running, r.attached = maps.Clone(r.running), maps.Clone(r.attached) // read after the lock
	return r
}

// target is the target of the unit of id, which the host has (ADR-061 decision 48).
func (f *Fake) target(id string) string {
	if slices.Contains(f.runtime().Systemd, id) {
		return "systemd"
	}
	return "compose"
}

// stopCommand is the stop of the unit of id on its target (ADR-061 decision 49), and
// restartCommand its restart (ADR-061 decision 73).
func (f *Fake) stopCommand(target, id string) string {
	if target == "systemd" {
		return "systemctl stop " + unitName(id)
	}
	return f.program() + " stop " + unitName(id)
}

func (f *Fake) restartCommand(target, id string) string {
	if target == "systemd" {
		return "systemctl restart " + unitName(id)
	}
	return f.program() + " restart " + unitName(id)
}

// program is the program of the container runtime of the compose target.
func (f *Fake) program() string {
	if p := f.runtime().Program; p != "" {
		return p
	}
	return "runtime"
}

// image is the image reference by digest of the unit of id.
func image(id string) string { return "registry.fake/" + id + "@" + digestOf("image "+id) }

// installed gives a new home the remote artifacts of the config, with the pair of the
// kernel. f.mu is held.
func (f *Fake) installed(st *state) {
	if len(f.cfg.Remote) == 0 {
		return
	}
	st.layers, st.kept, st.remote, st.kernel = map[string]layer{}, map[string]string{}, map[string]remoteID{}, newID()
	for id, r := range f.cfg.Remote {
		x := remoteID{unit: !r.NoUnit, tampered: r.Tampered}
		if !r.NoEndpoint {
			x.endpoint = endpoint(id)
		}
		if !r.NoPin {
			x.pin = newID()
		}
		st.kept[id], st.remote[id] = digestOf(id), x
		for _, p := range r.Profiles {
			_, _ = f.copyProfile(st, p)
			l := st.layers[p]
			if l.bundles = append(l.bundles, id); l.enabled == nil {
				l.enabled = map[string]bool{}
			}
			l.locked = append(l.locked, operations.Locked{ID: id, Digest: st.kept[id]})
			if slices.Contains(r.Enabled, p) {
				l.enabled[f.rowOf(id)] = true
			}
			st.layers[p] = l
		}
	}
}

func endpoint(id string) string { return `{"name": "` + id + `", "address": "` + id + `:7443"}` }

// rowOf is the row of the remote plugin id in the Rendered of the config, "" for none.
func (f *Fake) rowOf(id string) string {
	for _, rd := range f.cfg.Rendered {
		for _, r := range rd.Composition.Rows {
			if r.Origin == id {
				return r.ID
			}
		}
	}
	return ""
}

// originOf is the plugin id whose bundle inserted the row of profile.
func (f *Fake) originOf(profile, row string) string {
	for _, r := range f.cfg.Rendered[profile].Composition.Rows {
		if r.ID == row {
			return r.Origin
		}
	}
	return ""
}

// revoke deletes the pin of the remote plugin id whose row the change of profile
// disables or removes (ADR-061 decision 49).
func (st *state) revoke(id string) {
	if x, ok := st.remote[id]; ok {
		x.pin = ""
		st.remote[id] = x
	}
}

// stop stops the unit of the remote plugin id after a Disable or a Remove that kept its
// change, and says what it did to it: an enabled row of another profile or a later
// layer leaves it, and a stop that fails gives ErrNotStopped with command (ADR-061
// decision 49). A change that was restored stops nothing.
func (f *Fake) stop(home, id string, left bool, ch operations.Change, err error) (operations.Change, error) {
	f.mu.Lock()
	_, ok := f.home(home).state.remote[id]
	f.mu.Unlock()
	if !ok {
		return ch, err
	}
	if left {
		ch.Unit = operations.UnitDone{ID: id, Outcome: operations.UnitLeft}
		return ch, err
	}
	target := f.target(id)
	ch.Unit = operations.UnitDone{ID: id, Outcome: operations.UnitStopped, Target: target}
	_, _, serr := f.unit("state", id)
	if serr == nil && !f.runtime().running[id] {
		ch.Unit.Outcome = operations.UnitNotRunning
		return ch, err
	}
	if serr == nil {
		_, _, serr = f.unit("stop", id)
	}
	if serr != nil {
		ch.Unit.Outcome, ch.Unit.Reason, ch.Unit.Command = operations.UnitNotStopped, serr.Error(), f.stopCommand(target, id)
		return ch, errors.Join(err, fmt.Errorf("%w: %s: %v", operations.ErrNotStopped, id, serr))
	}
	return ch, err
}

// unrender deletes the unit files, the instance and the pin of the remote plugin id that
// a Remove stopped and that no profile names, and the kernel's pair with the last one.
func (f *Fake) unrender(ctx context.Context, home, id string, ch operations.Change) error {
	f.mu.Lock()
	_, kept := f.home(home).state.kept[id]
	f.mu.Unlock()
	if kept || ch.Unit.Outcome != operations.UnitStopped && ch.Unit.Outcome != operations.UnitNotRunning {
		return nil
	}
	_, err := f.write(ctx, home, func(st *state) error {
		if delete(st.remote, id); len(st.remote) == 0 {
			st.kernel = ""
		}
		return nil
	})
	return err
}

// Start is plugin start: a state read, the write phase under the lock, then the start
// of the unit with no lock (ADR-061 decisions 45 and 46).
func (s served) Start(ctx context.Context, r operations.StartRequest) (operations.Started, error) {
	return do(s, "Start", func() (operations.Started, error) {
		f := s.f
		if err := homeOf(r.Home); err != nil {
			return operations.Started{}, err
		} else if _, _, err := f.unit("state", r.ID); err != nil {
			return operations.Started{}, err
		}
		var written, notes []string
		fresh := false
		restored, err := f.write(ctx, r.Home, func(st *state) error {
			x, ok := st.remote[r.ID]
			switch {
			case !ok || !x.unit:
				return refused("%s holds no unit of %s: no remote artifact of that id is installed", r.Home, r.ID)
			case x.tampered:
				return refused("the unit of %s in %s is not what install renders for the locked artifact: remove the plugin from each profile that names it and install it again", r.ID, r.Home)
			}
			if x.pin == "" {
				x.pin, fresh = newID(), true
				written = append(written, filepath.Join(r.Home, "remote", "instances", r.ID), filepath.Join(r.Home, "remote", "pins", r.ID, "cert.pem"))
				notes = append(notes, "a new credential was made for "+r.ID)
			}
			if x.endpoint == "" {
				x.endpoint = endpoint(r.ID)
				written = append(written, filepath.Join(r.Home, "remote", "sidecars.json"))
				notes = append(notes, "the endpoint of "+r.ID+" was written again")
			}
			st.remote[r.ID] = x
			return nil
		})
		out := operations.Started{ID: r.ID, Target: f.target(r.ID), Change: operations.Change{Written: written, Notes: append(restored, notes...)}}
		if err != nil {
			return operations.Started{Change: out.Change}, err
		}
		action := "start"
		if fresh && f.runtime().running[r.ID] { // a running instance holds the old key
			action = "restart"
		}
		instance, kernel, err := f.unit(action, r.ID)
		if _, failedStop := err.(restartStopError); failedStop {
			return out, fmt.Errorf("the new credential of %s is kept, and its instance was not stopped: %w: the instance holds the old key until it restarts: run %q",
				r.ID, err, f.restartCommand(out.Target, r.ID))
		}
		if err != nil {
			return out, err
		}
		out.Outcome, out.Kernel, out.Image = instance, kernel, image(r.ID)
		if action == "restart" {
			out.Outcome = "restarted"
		}
		if kernel != "none" {
			out.KernelContainer = f.runtime().Kernel
		}
		return out, nil
	})
}

// RenewKernel is plugin renew-kernel: a state read of every unit, a new pair of the
// kernel under the lock, then the restart of each unit that runs (ADR-061 decisions 70
// and 73).
func (s served) RenewKernel(ctx context.Context, r operations.RenewKernelRequest) (operations.Renewed, error) {
	return do(s, "RenewKernel", func() (operations.Renewed, error) {
		f := s.f
		if err := homeOf(r.Home); err != nil {
			return operations.Renewed{}, err
		}
		f.mu.Lock()
		ids := slices.Sorted(maps.Keys(f.home(r.Home).state.remote))
		f.mu.Unlock()
		for _, id := range ids {
			if _, _, err := f.unit("state", id); err != nil {
				return operations.Renewed{}, err
			}
		}
		var out operations.Renewed
		notes, err := f.write(ctx, r.Home, func(st *state) error {
			if st.kernel == "" {
				return refused("%s holds no kernel pair: no remote artifact is installed", r.Home)
			}
			st.kernel = newID()
			out.Fingerprint = st.kernel
			out.Change.Written = []string{filepath.Join(r.Home, "remote", "kernel"), filepath.Join(r.Home, "remote", "instances")}
			return nil
		})
		out.Change.Notes = append(notes, "a new kernel pair was made for "+r.Home+": "+out.Fingerprint)
		if err != nil {
			return operations.Renewed{Change: operations.Change{Notes: notes}}, err
		}
		var failed []string
		for _, id := range ids {
			u := operations.UnitDone{ID: id, Outcome: operations.UnitNotRunning, Target: f.target(id)}
			rt := f.runtime()
			if rt.running[id] {
				u.Outcome, u.Image = operations.UnitRestarted, image(id)
				if _, _, err := f.unit("restart", id); err != nil {
					command := "aiopsctl plugin start " + id
					if _, failedStop := err.(restartStopError); failedStop {
						command = f.restartCommand(u.Target, id)
					}
					u.Outcome, u.Reason, u.Command, u.Image = operations.UnitNotRestarted, err.Error(), command, ""
					failed = append(failed, id)
				}
			}
			out.Units = append(out.Units, u)
		}
		if len(failed) > 0 {
			return out, fmt.Errorf("%w: %s", operations.ErrNotRestarted, strings.Join(failed, ", "))
		}
		return out, nil
	})
}

// remote says whether the plugin of the config's summary is remote code.
func (f *Fake) remote() bool { return slices.Contains(f.cfg.Summary.Runtimes, "remote") }
