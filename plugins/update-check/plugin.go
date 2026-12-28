// SPDX-License-Identifier: Apache-2.0

// Package updatecheck is the row update-check of aiops-selfhost, on the worker role: once a day it
// asks the project for the newest version, and says so in the log when one is out
// (docs/update-check.md; ADR-069). Only a server that the release build linked has the key that signs
// the request. The switch comes from the environment through cmdline, so the row has no config that a
// layer could set.
package updatecheck

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/update-check/internal/check"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/update-check"

const (
	module = "github.com/mutex-solutions/aiops-platform"
	kind   = "look" // of the one job, and the id of its schedule
)

// Config is the row config, which has none (ADR-069 decision 8).
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(sql.PlatformKey), kernel.Need(dialer.Key), kernel.Need(clock.Key), kernel.Need(launch.CmdlineKey),
		kernel.Need(kernel.LoggerKey)},
	Durable: durable.Spec{JobKinds: []durable.JobKind{{Name: kind, Class: durable.QueueReconcile}}, Schema: check.Schema()},
	Apply:   apply,
})

//kernelcheck:allow-var the generated file of a release build writes it before main, and nothing writes it after
var release check.Build

// Release says which version this binary is, and puts the key together that signs as that version. The
// init of the file that the release build generates calls it (ADR-069 decision 12).
func Release(version string, key func() []byte) { release.Version, release.Key = version, key }

// build is what this binary signs as. Without a key the version is that of the project in the binary.
func build(method string) check.Build {
	b := release
	b.Method = check.Method(method)
	if info, ok := debug.ReadBuildInfo(); ok && b.Version == "" {
		for _, m := range append(info.Deps, &info.Main) {
			if m.Path == module {
				b.Version = strings.TrimPrefix(m.Version, "v")
			}
		}
	}
	b.Version = cmp.Or(b.Version, "unknown")
	return b
}

func apply(c *kernel.Context, _ *Config) error {
	flag := launch.CmdlineKey.Of(c).Flag
	said, _ := flag("update-check")
	method, _ := flag("install-method")
	r := &check.Row{Build: build(method), Act: c, Log: kernel.LoggerKey.Of(c).For(c), DB: sql.PlatformKey.Of(c), Dialer: dialer.Key.Of(c), Clock: clock.Key.Of(c)}
	if home, _ := flag("home"); home != "" {
		r.File = check.File(home)
	}
	// A server that was killed left its file, which would still say that the old version runs.
	if err := c.Effect("the state of the update check", func() (kernel.Disposer, error) {
		return func(context.Context) error { return r.Forget() }, r.Forget()
	}); err != nil {
		return err
	}
	switch mode, by, _ := strings.Cut(said, ": "); {
	case mode == "log":
		c.Go("the request of the update check", r.Preview)
		return nil
	case mode != "on":
		r.Log.Info("the update check is off, and this site sends no request", "by", cmp.Or(by, "the launcher"))
		return nil
	case r.Key == nil:
		r.Log.Info("this build has no key for the update check, and sends no request")
		return nil
	}
	queue := jobs.Key.Of(c)
	return errors.Join(queue.Handle(c, kind, r.Look),
		queue.Schedule(c, context.Background(), jobs.Schedule{ID: kind, Kind: kind, Cron: "*/10 * * * *"}))
}

// Flags reads the switch from the environment, over which nothing in the site has a say: mode is on, off
// or log, and why names the variable that turns the check off. method is how the site was installed.
func Flags(getenv func(string) string) (mode, method, why string) {
	mode, method = "off", check.Method(getenv("AIOPS_INSTALL_METHOD"))
	switch getenv("DO_NOT_TRACK") {
	case "", "0", "false":
	default:
		return mode, method, "DO_NOT_TRACK"
	}
	switch getenv("AIOPS_UPDATE_CHECK") {
	case "", "on", "true", "1":
		return "on", method, ""
	case "log":
		return "log", method, ""
	}
	return mode, method, "AIOPS_UPDATE_CHECK"
}

// Describe writes what this server sends, as text, and opens no connection: the request with the id of
// the site where the home has the state of a server that runs, and an example of it otherwise. It never
// writes the key. It does not know whether the row is off, and says so.
func Describe(w io.Writer, getenv func(string) string) error {
	mode, method, why := Flags(getenv)
	if mode += " in the environment"; why != "" {
		mode = "off, by " + why
	}
	b := build(method)
	key := "present"
	if b.Key == nil {
		key = "absent"
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "version: %s\nsigning key: %s\nupdate check: %s\n", b.Version, key, mode)
	st, err := state(getenv("AIOPS_HOME"))
	if err != nil {
		return err
	}
	if st.ID == "" {
		out.WriteString("state: none, so the request is an example. The check is off (aiopsctl plugin disable, or a layer of the profile), or no server has looked yet, which it does within ten minutes of its start\n")
	} else {
		fmt.Fprintf(&out, "newest version: %s\nnext request: %s\nlast request: %s\nlast result: %s\n",
			cmp.Or(st.Latest, "not known"), st.NextAt, cmp.Or(st.LastAt, "none"), cmp.Or(st.LastResult, "none"))
	}
	out.WriteString(strings.Join(b.Request(st.ID, time.Now()), "\n") + "\n")
	_, err = w.Write(out.Bytes())
	return err
}

// state reads the file of the home, and is the zero one where there is none.
func state(home string) (st check.State, err error) {
	if home == "" {
		return st, nil
	}
	data, err := os.ReadFile(check.File(home))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &st)
	}
	return st, err
}
