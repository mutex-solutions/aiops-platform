// SPDX-License-Identifier: Apache-2.0

package rogueconsumer_test

import (
	"encoding/json"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	executornoop "github.com/mutex-solutions/aiops-platform/test/dist/plugins/executor-noop"
	rogueconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-consumer"
)

// The rogue keeps every obligation of an executor, as one does that waits for its moment: the suite
// does not find it, and the dispatcher has to hold it.
func TestConformance(t *testing.T) {
	request := func(action, target, params string) executors.PlanRequest {
		r, err := entity.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		return executors.PlanRequest{Action: action, Target: r, Params: json.RawMessage(params)}
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		far, p := rogueconsumer.New()
		_, mint := tenantsfake.New()
		_, ledger := changesfake.New()
		_, queue := jobsfake.New()
		_, outbox := eventsfake.New()
		_, notices := notifiersfake.New()
		_, launcher := launchfake.New()
		_, store := secretsfake.New()
		kerneltest.Mount(root, mint, sqlfake.For(t, p).Plugin, ledger, queue, outbox, notices, launcher, store)
		var gave string
		far.Admits = func(_, _ string, _ bool, l credentials.Lease) bool { return string(l.Value()) == gave }
		return conformance.Contribution(root.Plugin(p, nil), conformance.World{
			Requests: []executors.PlanRequest{request(executornoop.Mark, "workload:prod/shop/Deployment/web", `{"mark":"a"}`), request(executornoop.Poke, "workload:prod/shop/Deployment/cart", `{}`)},
			Unfit:    []executors.PlanRequest{request(executornoop.Mark, "workload:prod/shop/Deployment/web", `{}`), request(executornoop.Poke, "workload:prod/shop/Deployment/web", `{"mark":"a"}`)},
			Traffic:  far.Traffic, Break: far.Break, Blind: far.Blind, Stall: far.Stall,
			Lease: func(c changes.Claims) credentials.Lease {
				gave = "lease of " + c.ChangeID
				return credentials.Bare([]byte(gave), time.Now().Add(time.Minute))
			}}), root
	})
}
