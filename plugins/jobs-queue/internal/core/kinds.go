// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// cohort is the one cohort of a site of one process, and platform stands in its place for
// the jobs of the platform, which have no tenant and so no cohort.
const cohort, platform = "stable", "platform"

// classes are the queue classes of 03-c3-kernel.md section 8.2, one queue of the cohort
// and of the platform each. The queue <cohort>.<class> is <cohort>_<class> in River, which
// refuses a dot: a cohort is kebab-case and a class one word, so the name can be read back.
func classes() []sd.QueueClass {
	return []sd.QueueClass{sd.QueueIngest, sd.QueueNotify, sd.QueueInvestigate, sd.QueueRemediate,
		sd.QueueReconcile, sd.QueueCompliance, sd.QueueDeliver, sd.QueueReport}
}

// queueOf is the queue of a class for the jobs of a tenant, "" for those of the platform.
func queueOf(class sd.QueueClass, tenant string) string {
	if tenant == "" {
		return platform + "_" + string(class)
	}
	return cohort + "_" + string(class)
}

// kind is a job kind of a plugin as River stores it.
type kind struct {
	name   string // the bare name
	river  string // <derived name of the plugin>.<name>
	class  sd.QueueClass
	plugin string // the scope of its jobs: a job kind is the plugin's, not an artifact's
}

// kindsOf lists what a module declares, by bare name.
func kindsOf(info launch.ModuleInfo) (map[string]kind, error) {
	out := map[string]kind{}
	for _, e := range info.Durable.Entries {
		m, _ := e.(map[string]any)
		if m["kind"] != "jobKind" {
			continue
		}
		prefix, err := driver.DerivedName(info.ID)
		if err != nil {
			return nil, err
		}
		name, _ := m["name"].(string)
		class, _ := m["class"].(string)
		out[name] = kind{name, prefix + "." + name, sd.QueueClass(class), info.ID}
	}
	return out, nil
}

// caller returns the module of the row that a view was made for.
func (r *row) caller(c *kernel.Context) (launch.ModuleInfo, error) {
	entry, _ := kernel.EntryOf(c)
	origin, _ := loader.OriginScope.From(c)
	info, ok := r.modules.Lookup(entry, origin)
	if !ok {
		return info, fmt.Errorf("%w: the module table does not know the caller", jobs.ErrKindUndeclared)
	}
	return info, nil
}

// kindOf resolves the bare name of a kind of the caller.
func (r *row) kindOf(c *kernel.Context, name string) (kind, error) {
	info, err := r.caller(c)
	if err != nil {
		return kind{}, err
	}
	kinds, err := kindsOf(info)
	if err != nil {
		return kind{}, err
	}
	k, ok := kinds[name]
	if !ok {
		return kind{}, fmt.Errorf("%w: plugin %q, kind %q", jobs.ErrKindUndeclared, info.ID, name)
	}
	return k, nil
}

// linked returns the kinds of every module linked in the process, by their names in River.
func (r *row) linked() (map[string]kind, error) {
	out := map[string]kind{}
	for _, info := range r.modules.Modules() {
		kinds, err := kindsOf(info)
		if err != nil {
			return nil, err
		}
		for _, k := range kinds {
			out[k.river] = k
		}
	}
	return out, nil
}
