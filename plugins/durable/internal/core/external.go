// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"slices"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// performed records an external step that a plugin performed for the tenant of ctx (ADR-042
// decision 11). entry and origin are those of the consumer that resolved durable, as for
// declare.
func (a *activation) performed(ctx context.Context, by kernel.Entry, origin string, op sd.Operation, names []string) error {
	_, done, err := a.turn(ctx)
	if err != nil {
		return err
	}
	defer done()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" || op != sd.OpCreate && op != sd.OpPurge {
		return fmt.Errorf("%w: Performed needs a tenant, and create or purge", sd.ErrSpec)
	}
	info, ok := a.modules.Lookup(by, origin)
	if !ok {
		return fmt.Errorf("%w: the module of the caller is not in moduleTable", sd.ErrSpec)
	}
	d, err := ParseDeclarations(info.ID, origin, info.Scope, a.prefix, info.Durable.Entries)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !slices.Contains(d.External, name) {
			return fmt.Errorf("%w: %s declares no external namespace %q", sd.ErrSpec, info.ID, name)
		}
	}
	if op == sd.OpPurge {
		return a.memory.PurgedExternal(info.ID, h.Tenant(), "", names)
	}
	for _, name := range names {
		if err := a.memory.RecordNamespace(info.ID, info.ID, h.Tenant(), sd.KindExternal, name); err != nil {
			return err
		}
	}
	return nil
}

// cleared records what an operator cleared by hand in place of a plugin that is gone (ADR-042
// decision 11). The platform cannot see whether it is clear, so the record says who said so.
func (a *activation) cleared(ctx context.Context, scope, tenant, by string, names []string) error {
	_, done, err := a.turn(ctx)
	if err != nil {
		return err
	}
	defer done()
	if scope == "" || tenant == "" || by == "" || len(names) == 0 {
		return fmt.Errorf("%w: Cleared needs a scope, a tenant, who cleared it and a name", sd.ErrSpec)
	}
	if err := a.unused(scope); err != nil {
		return err
	}
	held := a.memory.Namespaces(scope, tenant)
	for _, name := range names {
		if !slices.ContainsFunc(held, func(ns Namespace) bool { return ns.Kind == sd.KindExternal && ns.Name == name }) {
			return fmt.Errorf("%w: external %q of %s", sd.ErrNotRecorded, name, scope)
		}
	}
	if err := a.memory.PurgedExternal(scope, tenant, by, names); err != nil {
		return fmt.Errorf("durable: record what was cleared of %s: %w", scope, err)
	}
	a.log.Info("durable: external namespaces are recorded as cleared by hand", "plugin", scope, "tenant", tenant, "names", names, "by", by)
	return nil
}
