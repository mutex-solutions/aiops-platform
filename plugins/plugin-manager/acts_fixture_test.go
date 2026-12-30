// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	manager "github.com/mutex-solutions/aiops-platform/plugins/plugin-manager"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// newActSite uses the manager's declared schema and real platform transactions for the act store.
// The audit chain and the libraries around the manager are still fakes.
func newActSite(t testing.TB, flags map[string]string, less ...string) *site {
	t.Helper()
	db := sqlfake.For(t, manager.New())
	root := kerneltest.New(t)
	var platform sql.Platform
	kerneltest.Mount(root, db.Plugin, kernel.Define(kernel.Plugin{ID: manager.ID, Inject: []kernel.Dep{kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error { platform = sql.PlatformKey.Of(c); return nil }}))
	if platform == nil {
		t.Fatal("the fixture has no platform SQL")
	}
	s := newSiteWithPlatform(t, flags, platform, less...)
	s.dsn = db.DSN
	return s
}

const (
	ordinaryPlugin = "aiops/metrics-query-http"
	identityPlugin = "acme/identity"
	artifactRow    = "hours:query"
)

func (l *library) added() operations.Added {
	return operations.Added{ID: artifact, Title: "Hours", Version: "0.1.0", Digest: l.digest,
		Rows: []operations.AddedRow{{ID: artifactRow, Plugin: ordinaryPlugin, Enabled: l.enabled[artifactRow]}}}
}

func (l *library) Site(_ context.Context, q operations.SiteRequest) (operations.Site, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := operations.Site{Trust: operations.SiteTrust{File: q.Trust}, Added: []operations.Added{
		{ID: identityPlugin, Registers: []string{"identities"}, Rows: []operations.AddedRow{{ID: conformance.IdentityRow, Plugin: identityPlugin, Enabled: l.enabled[conformance.IdentityRow]}}},
		{ID: conformance.Scope, Rows: []operations.AddedRow{{ID: conformance.Row, Plugin: ordinaryPlugin, Enabled: l.enabled[conformance.Row]},
			{ID: conformance.OffRow, Plugin: ordinaryPlugin, Enabled: l.enabled[conformance.OffRow]}}},
	}}
	if l.installed {
		s.Added = slices.Insert(s.Added, 0, l.added())
	}
	return s, nil
}

// holds keeps for Site what an install or a removal of the fake below did, which then lets a person remove it.
func (l *library) holds(err error, installed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		l.installed = installed
	}
}

func (l *library) Review(_ context.Context, q operations.ReviewRequest) (operations.Review, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if q.Spec != l.spec {
		return operations.Review{}, operations.ErrUnreachable
	}
	a := l.added()
	r := operations.Review{ID: a.ID, Version: a.Version, Digest: a.Digest, Added: a, Index: q.Index}
	if l.installed {
		r.Installed = a.Digest
		r.Stops = []operations.Stop{{Cause: operations.StopInstalled, Reason: "the plugin is already installed"}}
	}
	return r, nil
}

// The script drives the pending stage, digest and multi-row contract without depending on the
// operations provider. The manager still owns every stage record and terminal classification.
func (l *library) installAct(ctx context.Context, q operations.InstallRequest) (operations.Change, error) {
	if q.Spec != l.spec {
		return operations.Change{}, operations.ErrUnreachable
	}
	a := operations.Locked{ID: artifact, Digest: l.digest}
	q.Stage(operations.StageFetched)
	if q.Digest != l.digest {
		return operations.Change{Artifact: a}, fmt.Errorf("%w: the digest is not what the person read", operations.ErrRefused)
	}
	q.Stage(operations.StageVerified)
	q.Stage(operations.StageFits)
	ch, err := submitAct(ctx, q.Caller, reload.CommandInstall)
	ch.Artifact = a
	if err == nil {
		l.mu.Lock()
		l.installed, l.enabled[artifactRow] = true, false
		l.mu.Unlock()
	}
	return ch, err
}

func (l *library) Enable(ctx context.Context, q operations.RowRequest) (operations.Change, error) {
	if q.Person && (q.Row == conformance.IdentityRow || slices.Contains(q.More, conformance.IdentityRow)) {
		return operations.Change{}, operations.ErrTwoPeople
	}
	if q.Stage == nil {
		return l.Operations.Enable(ctx, q)
	}
	return l.switchAct(ctx, q, true)
}

func (l *library) Disable(ctx context.Context, q operations.RowRequest) (operations.Change, error) {
	if q.Stage == nil {
		return l.Operations.Disable(ctx, q)
	}
	return l.switchAct(ctx, q, false)
}

func (l *library) switchAct(ctx context.Context, q operations.RowRequest, on bool) (operations.Change, error) {
	l.mu.Lock()
	rows := append([]string{q.Row}, q.More...)
	for _, row := range rows {
		switch row {
		case conformance.Row, conformance.OffRow, conformance.IdentityRow:
		case artifactRow:
			if !l.installed {
				l.mu.Unlock()
				return operations.Change{}, operations.ErrNotAdded
			}
		default:
			l.mu.Unlock()
			return operations.Change{}, operations.ErrNotAdded
		}
	}
	l.mu.Unlock()
	command := reload.CommandDisable
	if on {
		command = reload.CommandEnable
	}
	ch, err := submitAct(ctx, q.Caller, command, rows...)
	if err == nil {
		l.mu.Lock()
		for _, row := range rows {
			l.enabled[row] = on
		}
		l.mu.Unlock()
	}
	return ch, err
}

func (l *library) Remove(ctx context.Context, q operations.RemoveRequest) (operations.Change, error) {
	if q.Stage == nil {
		ch, err := l.Operations.Remove(ctx, q)
		l.holds(err, false)
		return ch, err
	}
	l.mu.Lock()
	installed := l.installed
	l.mu.Unlock()
	if q.ID != artifact || !installed {
		return operations.Change{}, operations.ErrRefused
	}
	ch, err := submitAct(ctx, q.Caller, reload.CommandRemove)
	ch.Artifact = operations.Locked{ID: artifact, Digest: l.digest}
	if err == nil {
		l.mu.Lock()
		l.installed = false
		l.mu.Unlock()
	}
	return ch, err
}

func submitAct(ctx context.Context, c operations.Caller, command string, rows ...string) (operations.Change, error) {
	c.Stage(operations.StageWritten)
	id, err := c.Reload.Submit(ctx, reload.Op{Source: reload.SourcePrefix + command, Actor: c.Actor})
	if err != nil {
		c.Stage(operations.StageRestored)
		return operations.Change{Error: wire.EncodeError(err)}, fmt.Errorf("%w: %s: %w", operations.ErrSubmission, operations.SubmitRefused, err)
	}
	c.Stage(operations.StageSubmitted)
	ch := operations.Change{IDs: []reload.ID{id}}
	if r, ok := c.Reload.Result(id); ok && !r.Status.Done() && c.Told != nil {
		c.Told(wire.EncodeResult(r))
	}
	r, err := c.Reload.Await(ctx, id)
	if err != nil {
		return ch, fmt.Errorf("%w: %s: %w", operations.ErrSubmission, operations.VerdictUnknown, err)
	}
	if r.Status == reload.Passed && command == reload.CommandEnable && len(r.Report.Rows) == 0 {
		for _, row := range rows {
			r.Report.Rows = append(r.Report.Rows, composition.RowReport{ID: row, State: kernel.Active})
		}
	}
	end := wire.EncodeResult(r)
	ch.Result, ch.Last = &end, r.Status
	if r.Status != reload.Passed {
		if r.Status == reload.RolledBack || r.Status == reload.Rejected {
			c.Stage(operations.StageRestored)
		}
		if command == "plugin configure" {
			return ch, errors.Join(operations.ErrSubmission, r.Err)
		}
		return ch, fmt.Errorf("%w: %s", operations.ErrSubmission, r.Status)
	}
	return ch, nil
}
