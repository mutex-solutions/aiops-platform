// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"slices"
	"time"

	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

type keys struct{ v view }

func (k keys) List(ctx context.Context) ([]tokens.SigningKey, error) {
	leave, err := k.v.enter(ctx, "Keys.List")
	if err != nil {
		return nil, err
	}
	defer leave()
	out := k.v.f.states()
	slices.Reverse(out)
	return out, nil
}

func (k keys) Next(ctx context.Context, p tokens.Purpose) (string, error) {
	leave, err := k.v.enter(ctx, "Keys.Next")
	if err != nil {
		return "", err
	}
	defer leave()
	switch {
	case p != tokens.Edge && p != tokens.Admins:
		return "", tokens.ErrInvalid
	case p == tokens.Admins && k.v.f.edgeRole:
		return "", tokens.ErrRole
	}
	for _, s := range k.v.f.keys {
		if s.Purpose == p && s.Published.IsZero() {
			return s.Kid, nil
		}
	}
	return k.v.f.make(p).Kid, nil
}

func (k keys) Rendered(ctx context.Context, kid string) error {
	leave, err := k.v.enter(ctx, "Keys.Rendered")
	if err != nil {
		return err
	}
	defer leave()
	s := k.v.f.of(kid)
	if s == nil {
		return tokens.ErrNotFound
	}
	if s.Rendered.IsZero() {
		s.Rendered = k.v.f.now
	}
	return nil
}

func (k keys) Publish(ctx context.Context, kid string, margin time.Duration) error {
	leave, err := k.v.enter(ctx, "Keys.Publish")
	if err != nil {
		return err
	}
	defer leave()
	changed, err := tokens.PublishKey(k.v.f.states(), kid, k.v.f.now, margin)
	for _, s := range changed {
		k.v.f.of(s.Kid).SigningKey = s
	}
	return err
}

func (k keys) Retire(ctx context.Context) (gone []string, err error) {
	leave, err := k.v.enter(ctx, "Keys.Retire")
	if err != nil {
		return nil, err
	}
	defer leave()
	for _, s := range tokens.Ended(k.v.f.states(), k.v.f.now) {
		gone = append(gone, s.Kid)
	}
	k.v.f.keys = slices.DeleteFunc(k.v.f.keys, func(s *signing) bool { return slices.Contains(gone, s.Kid) })
	return gone, nil
}

func (k keys) Drop(ctx context.Context, kid string) error {
	leave, err := k.v.enter(ctx, "Keys.Drop")
	if err != nil {
		return err
	}
	defer leave()
	changed, ok, err := tokens.DropKey(k.v.f.states(), kid, k.v.f.now)
	if err != nil {
		return err
	}
	if ok {
		k.v.f.of(changed.Kid).SigningKey = changed
	}
	k.v.f.keys = slices.DeleteFunc(k.v.f.keys, func(s *signing) bool { return s.Kid == kid })
	return nil
}
