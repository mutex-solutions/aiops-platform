// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// call has the surface that name has for the tenant of ctx do one thing, under its guard. What the service
// puts off, a person with no link, an account that another one has and a pillar with no place are no failure of the row.
func (d *dispatcher) call(ctx context.Context, name string, do func(context.Context, surface) error) error {
	leave, ok := d.act.Enter()
	if !ok {
		return fmt.Errorf("chat after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	e, err := d.surfaces.Lookup(ctx, name)
	if err != nil {
		return err
	}
	var said error
	within, stop := guard.While(ctx, e.Std, d.act.Std())
	defer stop()
	err = d.out.Do(within, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) error {
		err := do(ctx, e.Value)
		if later := (*chatsurfaces.Later)(nil); errors.As(err, &later) || errors.Is(err, chatsurfaces.ErrNotLinked) || errors.Is(err, chatsurfaces.ErrLinked) || errors.Is(err, chatsurfaces.ErrNoPlace) {
			said, err = err, nil
		}
		return err
	}, "name", e.Name)
	return cmp.Or(err, said)
}

// Post keeps where a message stands under its key. A process that ends between the post and that entry
// posts the message once more: the surface alone could tell, by the key.
func (r registry) Post(ctx context.Context, name string, m *chatsurfaces.OutboundMessage) (ref *chatsurfaces.MessageRef, err error) {
	d := r.d
	if err := m.Check(); err != nil {
		return nil, err
	}
	leave, ok := d.act.Enter()
	if !ok {
		return nil, fmt.Errorf("chat after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if tenantOf(ctx) == "" {
		return nil, tenants.ErrNoTenant
	}
	at := "sent/" + mark(name, m.Key)
	done, err := d.posts.Take(ctx, tenantOf(ctx)+"/"+at)
	if err != nil {
		return nil, err
	}
	defer done()
	if was, found, err := read[chatsurfaces.MessageRef](ctx, d.kv, at); err != nil || found {
		if err != nil {
			return nil, err
		}
		return &was, nil
	}
	m = m.Clone()
	if err := pii.ScrubAll(ctx, d.pii, m.Texts()...); err != nil {
		return nil, err
	}
	if err := d.call(ctx, name, func(ctx context.Context, s surface) (err error) {
		if ref, err = s.Post(ctx, m); err == nil && ref == nil {
			err = errors.New("chat: the surface does not say where the message stands")
		}
		return err
	}); err != nil {
		return nil, err
	}
	ref.At.Back = ""
	if err := write(ctx, d.kv, at, ref, remember); err != nil {
		d.log.WarnContext(ctx, "a message is posted and not on record: it may be posted once more", "surface", name, "error", err)
	}
	return ref, nil
}

func (r registry) UpdateMessage(ctx context.Context, name string, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	if err := m.Check(); err != nil {
		return err
	}
	if ref == nil || ref.ID == "" {
		return fmt.Errorf("%w: it takes the place of no message", chatsurfaces.ErrMessage)
	}
	at := *ref
	m = m.Clone()
	if err := pii.ScrubAll(ctx, r.d.pii, m.Texts()...); err != nil {
		return err
	}
	return r.d.call(ctx, name, func(ctx context.Context, s surface) error { return s.UpdateMessage(ctx, &at, m) })
}

func (r registry) Session(ctx context.Context, name string, at chatsurfaces.Place, person string) (out *chatsurfaces.Session, err error) {
	err = r.d.call(ctx, name, func(ctx context.Context, s surface) (err error) {
		if out, err = s.Session(ctx, at, person); err == nil && out == nil {
			err = errors.New("chat: the surface gives no session")
		}
		return err
	})
	return out, err
}

func (r registry) SetSession(ctx context.Context, name string, at chatsurfaces.Place, person string, t chatsurfaces.Thread) error {
	if t.Title != "" {
		if err := pii.ScrubAll(ctx, r.d.pii, &t.Title); err != nil {
			return err
		}
	}
	return r.d.call(ctx, name, func(ctx context.Context, s surface) error { return s.SetSession(ctx, at, person, t) })
}

// senderKey is the key of a sender in the context of a job. Nobody outside this package can write it, and
// the dispatcher in it says which activation did.
type senderKey struct{}

type sender struct {
	d *dispatcher
	chatsurfaces.Sender
}

func (r registry) Sender(ctx context.Context) (chatsurfaces.Sender, bool) {
	s, _ := ctx.Value(senderKey{}).(sender)
	if s.d != r.d {
		return chatsurfaces.Sender{}, false
	}
	return s.Sender, true
}

func (r registry) Links(c *kernel.Context, name string) (chatsurfaces.Links, error) {
	leave, ok := r.d.act.Enter()
	if !ok {
		return nil, fmt.Errorf("chat after release: %w", kernel.ErrInactive)
	}
	defer leave()
	e, err := r.d.surfaces.LookupProcess(name)
	if err != nil {
		return nil, err
	}
	entry, _ := composition.RowOf(c)
	if e.Value.Links == nil || tenants.RowID(entry) != e.Value.LinksTo {
		return nil, fmt.Errorf("%w: %q", chatsurfaces.ErrLinks, name)
	}
	return links{r.d, name, e.Value.LinksTo}, nil
}

// links is the links of a surface for the row that it names, asked of the surface that has the name now.
type links struct {
	d         *dispatcher
	name, row string
}

func (l links) call(ctx context.Context, do func(context.Context, chatsurfaces.Links) error) error {
	return l.d.call(ctx, l.name, func(ctx context.Context, s surface) error {
		if s.Links == nil || s.LinksTo != l.row {
			return fmt.Errorf("%w: %q", chatsurfaces.ErrLinks, l.name)
		}
		return do(ctx, s.Links)
	})
}

func (l links) Link(ctx context.Context, installation, person string) (out *chatsurfaces.Link, err error) {
	err = l.call(ctx, func(ctx context.Context, s chatsurfaces.Links) (err error) {
		out, err = s.Link(ctx, installation, person)
		return err
	})
	return out, err
}

func (l links) SetLink(ctx context.Context, installation, person string, v chatsurfaces.Link) error {
	return l.call(ctx, func(ctx context.Context, s chatsurfaces.Links) error { return s.SetLink(ctx, installation, person, v) })
}

func (l links) Mail(ctx context.Context, installation, person string) (out string, err error) {
	err = l.call(ctx, func(ctx context.Context, s chatsurfaces.Links) (err error) {
		out, err = s.Mail(ctx, installation, person)
		return err
	})
	return out, err
}

func (l links) Holds(ctx context.Context, installation, group string) (is bool, err error) {
	err = l.call(ctx, func(ctx context.Context, s chatsurfaces.Links) (err error) {
		is, err = s.Holds(ctx, installation, group)
		return err
	})
	return is, err
}
