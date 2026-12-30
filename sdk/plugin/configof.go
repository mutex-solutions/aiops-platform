// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// withConfig attaches the config of a running row to the context of its Apply, from which
// tenants.ConfigFor reads it.
func withConfig[C any](c *kernel.Context, d *described, cfg *C, validate func(*C) error) *kernel.Context {
	return c.Intercept(tenants.Key, rowConfig[C]{d: d, cfg: cfg, validate: validate})
}

// rowConfig is the tenants.RowConfig of a row whose Apply received cfg.
type rowConfig[C any] struct {
	d        *described
	cfg      *C
	validate func(*C) error
}

// With puts the fields of the overlay into a copy of the config, which shares with it every
// other Volatile field, so those read the values committed last.
func (r rowConfig[C]) With(overlay map[string]any) (any, error) {
	if len(overlay) == 0 {
		return r.cfg, nil
	}
	cfg := *r.cfg
	err := (&decoder{described: r.d, cells: map[string]volatileCell{}}).overlay(nil, overlay, reflect.ValueOf(&cfg).Elem(), false)
	if err == nil && r.validate != nil {
		err = r.validate(&cfg)
	}
	if err != nil {
		return nil, fmt.Errorf("invalid config for the tenant: %w", err)
	}
	return &cfg, nil
}

const overlayShape = "a tenant keeps the length of a list and the keys of a map"

// overlay sets in out, a copy that shares its lists, its maps and its cells with the config
// it was made from, the tenant-writable fields that tree holds, and changes none of the
// three. writable says that out is such a field: tree is then its whole value. A tree that
// reaches any other value is refused. A list is as long as in the config and a map has no
// key more, as in a commit in place (loader.VolatileOnly).
func (d *decoder) overlay(path []string, tree any, out reflect.Value, writable bool) error {
	t := out.Type()
	if writable {
		return d.decode(path, tree, out)
	}
	if isVolatile(t) {
		now := out.MethodByName("Get").Call(nil)[0]
		in := d.alloc(path, out)
		in.Set(now)
		return d.overlay(path, tree, in, false)
	}
	switch k := t.Kind(); {
	case k == reflect.Struct:
		m, ok := tree.(map[string]any)
		if !ok {
			return pathErr(path, "want a map, got %s", showValue(tree))
		}
		for _, key := range slices.Sorted(maps.Keys(m)) {
			i := slices.IndexFunc(d.fields[t], func(f field) bool { return f.key == key })
			if i < 0 {
				return pathErr(with(path, key), "unknown field")
			}
			at := d.fields[t][i].index
			if err := d.overlay(with(path, key), m[key], out.Field(at), strings.HasPrefix(t.Field(at).Tag.Get("aiops"), "tenant")); err != nil {
				return err
			}
		}
	case k == reflect.Map:
		m, ok := tree.(map[string]any)
		if !ok {
			return pathErr(path, "want a map, got %s", showValue(tree))
		}
		own := reflect.MakeMapWithSize(t, out.Len())
		for it := out.MapRange(); it.Next(); {
			own.SetMapIndex(it.Key(), it.Value())
		}
		for _, key := range slices.Sorted(maps.Keys(m)) {
			name := reflect.ValueOf(key).Convert(t.Key())
			if !out.MapIndex(name).IsValid() {
				return pathErr(with(path, key), overlayShape)
			}
			e := reflect.New(t.Elem()).Elem()
			e.Set(out.MapIndex(name))
			if err := d.overlay(with(path, key), m[key], e, false); err != nil {
				return err
			}
			own.SetMapIndex(name, e)
		}
		out.Set(own)
	case k == reflect.Slice:
		l, ok := tree.([]any)
		if !ok || len(l) != out.Len() {
			return pathErr(path, overlayShape)
		}
		own := reflect.MakeSlice(t, len(l), len(l))
		reflect.Copy(own, out)
		for i, e := range l {
			if err := d.overlay(with(path, fmt.Sprint(i)), e, own.Index(i), false); err != nil {
				return err
			}
		}
		out.Set(own)
	default:
		return pathErr(path, "a tenant does not set this field")
	}
	return nil
}
