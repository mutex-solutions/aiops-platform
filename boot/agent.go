// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Agent profiles (00-decisions.md section 6.3; 08-profiles-roadmap-adrs.md section 1.4;
// ADR-061 decision 89): a profile.yaml with kind: agent composes what an agent gets. No
// process of ours is an agent, so none boots one, and Toolbox.Run runs one inside aiopsctl.

// runnable refuses an agent profile for a process, and for Toolbox.Run any other one, whose
// rows open stores and listeners.
func runnable(c Composition, guest bool) error {
	switch {
	case c.Agent && !guest:
		return errors.New("the profile is an agent profile (kind: agent), which no process runs: aiopsctl agent render composes it (ADR-061 decision 89)")
	case !c.Agent && guest:
		return errors.New("the profile is no agent profile (kind: agent), and only such a one runs inside aiopsctl (ADR-061 decision 89)")
	}
	return nil
}

// guest is the one call of RunRequest.Use, on a run in place of the life of a process.
type guest struct {
	needs []kernel.Dep
	use   func(ctx context.Context, c *kernel.Context) error
	left  []Warning // the rows of the site layer that the composition left out
	err   error
}

// run mounts a fiber with the needs of g and calls use with its context, under a lease.
func (g *guest) run(ctx context.Context, r *run) {
	var c atomic.Pointer[kernel.Context]
	r.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/boot-guest", Inject: g.needs, Apply: func(fc *kernel.Context, _ any) error {
		c.Store(fc)
		return nil
	}}), nil)
	bctx, cancel := r.bound(ctx, r.o.Limits.settleBound())
	err := r.root.Settle(bctx)
	cancel()
	var leave func()
	ok := false
	if c.Load() != nil { // nil while the fiber is PENDING on a key
		leave, ok = c.Load().Enter()
	}
	if !ok {
		g.err = errors.Join(errors.New("the profile does not serve what the call needs"), err)
		return
	}
	defer leave()
	g.err = g.use(ctx, c.Load())
}

// Run implements launch.Toolbox: a run of its own of the profile, from the layers that
// Render composes, with the module table, the manifest and the limits of this process, every
// role, and no signal, since the end of ctx stops it. What it says on stderr reaches the
// stderr of the process only where that run failed: the lines of trust and of the
// layers are those that the process said of itself. A row of the site layer that was left out is
// named in each case, since the process has it.
func (t *toolbox) Run(ctx context.Context, q launch.RunRequest) error {
	if err := t.ready(ctx); err != nil {
		return err
	}
	if !t.o.Command {
		return launch.ErrNotCarried
	}
	src, err := t.sources(launch.RenderRequest{Home: q.Home, Profile: q.Profile}, t.p.signed.Digest)
	if err != nil {
		return err
	}
	var said bytes.Buffer
	o := t.o
	o.Profile, o.Role, o.Args, o.Home, o.Bundles, o.Patches = q.Profile, launch.RoleAll, nil, src.Home, src.Bundles, nil
	o.Signals, o.Publish, o.Kernel = nil, nil, nil
	o.Stdout, o.Stderr, o.Stdio = io.Discard, &said, Stdio{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}
	r := newRun(o)
	r.guest = &guest{needs: q.Needs, use: q.Use}
	code := r.main(ctx)
	if code == ExitOK {
		for _, w := range r.guest.left {
			fmt.Fprintf(&syncWriter{w: t.o.Stderr}, "warning: %s\n", w)
		}
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case r.guest.err != nil:
		return r.guest.err
	case code != ExitOK:
		_, _ = (&syncWriter{w: t.o.Stderr}).Write(said.Bytes())
		return fmt.Errorf("the run of the profile %s ended with the code %d of the launcher", q.Profile, code)
	}
	return nil
}
