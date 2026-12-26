// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"fmt"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

func (v view) Open(ctx context.Context, o incidents.Opening) (id string, err error) {
	err = v.ask(ctx, "Open", o.Key.String(), func(tenant string) error {
		if err := o.Check(); err != nil {
			return err
		}
		in := v.f.find(tenant, func(k *Kept) bool { return k.Key == o.Key })
		if in == nil {
			in = &Kept{Incident: incidents.Incident{ID: fmt.Sprintf("%s-%d", tenant, len(v.f.kept[tenant])+1), Key: o.Key}, Opening: o}
			v.f.kept[tenant] = append(v.f.kept[tenant], in)
		}
		in.Priority = correlator.Higher(in.Priority, o.Priority)
		id = in.ID
		return nil
	})
	return id, err
}

func (v view) Resolve(ctx context.Context, key entity.Ref, reason string) error {
	return v.ask(ctx, "Resolve", key.String(), func(tenant string) error {
		if in := v.f.find(tenant, func(k *Kept) bool { return k.Key == key }); in != nil {
			in.Resolved, in.Reason = true, reason
		}
		return nil
	})
}
