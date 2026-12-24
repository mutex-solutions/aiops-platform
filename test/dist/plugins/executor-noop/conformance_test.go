// SPDX-License-Identifier: Apache-2.0

package executornoop_test

import (
	"encoding/json"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	executornoop "github.com/mutex-solutions/aiops-platform/test/dist/plugins/executor-noop"
)

// The obligations half of the suite runs on the executor with its far end, on two workloads of each
// action.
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
		far, p := executornoop.New()
		var gave string
		far.Admits = func(_, _ string, _ bool, l credentials.Lease) bool { return string(l.Value()) == gave }
		return conformance.Contribution(root.Plugin(p, nil), conformance.World{
			Requests: []executors.PlanRequest{request(executornoop.Mark, "workload:prod/shop/Deployment/web", `{"mark":"a"}`), request(executornoop.Mark, "workload:prod/shop/Deployment/db", `{"mark":"b"}`),
				request(executornoop.Poke, "workload:prod/shop/Deployment/cart", `{}`), request(executornoop.Poke, "workload:prod/shop/Deployment/mail", ``)},
			Unfit: []executors.PlanRequest{request(executornoop.Mark, "workload:prod/shop/Deployment/web", `{}`), request(executornoop.Mark, "workload:prod/shop/Deployment/web", `{"mark":3}`),
				request(executornoop.Mark, "workload:prod/shop/Deployment/web", `{"mark":"a","more":1}`), request(executornoop.Poke, "workload:prod/shop/Deployment/web", `{"mark":"a"}`)},
			Traffic: far.Traffic, Break: far.Break, Blind: far.Blind, Stall: far.Stall,
			Lease: func(c changes.Claims) credentials.Lease {
				gave = "lease of " + c.ChangeID
				return credentials.Bare([]byte(gave), time.Now().Add(time.Minute))
			}}), root
	})
}

func TestConfigIsChecked(t *testing.T) {
	for deadline, good := range map[string]bool{"1s": true, "5m": true, "6m": false, "0s": false} {
		if _, err := executornoop.Plugin.Decode(map[string]any{"deadline": deadline}); (err == nil) != good {
			t.Errorf("a deadline of %s: %v", deadline, err)
		}
	}
}
