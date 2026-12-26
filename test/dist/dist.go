// SPDX-License-Identifier: Apache-2.0

// Package testdist is the test distribution: the release module table of dist plus
// the toy plugins, the ten fault plugins, the two test-only control rows and the toy
// plugins of the S2a test release under examples/ (ADR-060 decision 38), with
// the bundles, profiles and layer 4 patches that the loader smoke test and the
// failure matrix run on. test/dist/cmd/aiops-test is its binary.
//
// It is the only place that links a test plugin into a server. The production binary
// (cmd/aiops) links dist and never this package, and no shipped distribution holds
// the control rows (ADR-059 decision 9; 07-c4-plugin-sdk.md:47, :564; 08-profiles-
// roadmap-adrs.md:1238). The tests of test/loader-smoke build and run the binary.
package testdist

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing/fstest"
	"time"

	aiops "github.com/mutex-solutions/aiops-platform"
	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/examples"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	commandharness "github.com/mutex-solutions/aiops-platform/plugins/command-harness"
	harnessexternal "github.com/mutex-solutions/aiops-platform/plugins/harness-external"
	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	toolsmcpfacade "github.com/mutex-solutions/aiops-platform/plugins/tools-mcp-facade"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/dist/def"
	annotationsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/annotations-probe"
	approvalprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/approval-probe"
	auditprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/audit-probe"
	audittest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/audit-test"
	badconfig "github.com/mutex-solutions/aiops-platform/test/dist/plugins/bad-config"
	blobprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/blob-probe"
	changesprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/changes-probe"
	chatprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/chat-probe"
	complianceprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/compliance-probe"
	createlistener "github.com/mutex-solutions/aiops-platform/test/dist/plugins/create-listener"
	dialerprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/dialer-probe"
	durabletoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/durable-toy"
	eventspoll "github.com/mutex-solutions/aiops-platform/test/dist/plugins/events-poll"
	eventsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/events-probe"
	eventssubscriber "github.com/mutex-solutions/aiops-platform/test/dist/plugins/events-subscriber"
	eventstest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/events-test"
	executornoop "github.com/mutex-solutions/aiops-platform/test/dist/plugins/executor-noop"
	failapply "github.com/mutex-solutions/aiops-platform/test/dist/plugins/fail-apply"
	fleetprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/fleet-probe"
	foreignattestation "github.com/mutex-solutions/aiops-platform/test/dist/plugins/foreign-attestation"
	freezetoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/freeze-toy"
	freezetree "github.com/mutex-solutions/aiops-platform/test/dist/plugins/freeze-tree"
	gatewayprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/gateway-probe"
	harnesstoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/harness-toy"
	httpprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/http-probe"
	indexprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/index-probe"
	inventoryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/inventory-probe"
	jobsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/jobs-probe"
	jobstest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/jobs-test"
	kvprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/kv-probe"
	kvtest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/kv-test"
	leakygoroutine "github.com/mutex-solutions/aiops-platform/test/dist/plugins/leaky-goroutine"
	leasestatic "github.com/mutex-solutions/aiops-platform/test/dist/plugins/lease-static"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	ledgertwo "github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger-two"
	limiterprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/limiter-probe"
	llmprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/llm-probe"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/load"
	loaddriver "github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver"
	managerprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/manager-probe"
	notifiersprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/notifiers-probe"
	pagesprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/pages-probe"
	panicapply "github.com/mutex-solutions/aiops-platform/test/dist/plugins/panic-apply"
	probeprovider "github.com/mutex-solutions/aiops-platform/test/dist/plugins/probe-provider"
	queryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/query-probe"
	rogueagent "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-agent"
	rogueapproval "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-approval"
	rogueconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-consumer"
	rogueprovider "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-provider"
	secretsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/secrets-probe"
	slowapply "github.com/mutex-solutions/aiops-platform/test/dist/plugins/slow-apply"
	slowdispose "github.com/mutex-solutions/aiops-platform/test/dist/plugins/slow-dispose"
	sqlprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/sql-probe"
	telemetryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/telemetry-probe"
	tenantprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenant-probe"
	tenantrogue "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenant-rogue"
	tenanttoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenant-toy"
	tenantstest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenants-test"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/testsubmit"
	tokensprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tokens-probe"
	toolsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tools-probe"
	toyconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/toy-consumer"
	toyprovider "github.com/mutex-solutions/aiops-platform/test/dist/plugins/toy-provider"
	toyspine "github.com/mutex-solutions/aiops-platform/test/dist/plugins/toy-spine"
	unservedversion "github.com/mutex-solutions/aiops-platform/test/dist/plugins/unserved-version"
	unsignedrow "github.com/mutex-solutions/aiops-platform/test/dist/plugins/unsigned-row"
)

// shipped is what the test binary carries: limits.yaml and the bundles and profiles of
// the test distribution, so that the binary and its fixtures cannot drift; Distribution
// ships them over the release's, as the test release does (ADR-060 decision 27). The
// layer 4 patches in patches/ are not embedded: --patch reads a file by path, and the
// harness names the files of this directory.
//
//go:embed limits.yaml all:bundles all:profiles
var shipped embed.FS

// Signed is the signed distribution manifest that the test binary embeds:
// go run ./tools/plugingen --write . writes it from dist.yaml, the bindings and the
// required set of the test distribution, and from the binary's package graph (ADR-060
// decisions 20 and 28). The suites trust it with a throwaway key (test/trusted).
//
//go:embed distribution.yaml
var Signed []byte

// manifests holds the plugin.yaml of each test plugin, which the table reads
// (ADR-048 decision 18).
//
//go:embed plugins/*/plugin.yaml
var manifests embed.FS

// FailPolicy is the environment variable that names the directory of the triggers of the policy
// providers in the test binary, a file for each, by the name of its plugin. While the file exists the
// row is FAILED, and with FailNext behind the name its next activation alone fails and takes the file
// away. So the real floor fails in a running process (test/policy-bypass, attempt 7), and each of the
// five in every column of the failure matrix. Unset, the rows are those of the release.
const (
	FailPolicy = "AIOPS_TEST_FAIL_POLICY"
	FailNext   = ".next"
)

// PolicyProviders are the plugins that FailPolicy reaches: those of approval, changes, credentials,
// audit and pii (08-profiles-roadmap-adrs.md section 1.6).
func PolicyProviders() []string {
	return []string{"approval", "change-hub", "credential-lease", "audit-chain", "pii-pseudonym"}
}

// Modules is the test table: the modules of the release distribution, then the test
// ones, each with the manifest beside its package, then the toy plugins of examples/,
// whose rows an installed pack instantiates. The count of fail-apply is per plugin
// value, so each call makes new values.
func Modules() []dist.Module {
	m := func(p kernel.Plugin, dir string) dist.Module {
		return dist.Module{Plugin: p, Manifest: dist.Manifest(manifests, "plugins/"+dir)}
	}
	release := dist.Modules()
	if dir := os.Getenv(FailPolicy); dir != "" {
		for i, r := range release {
			if owner, name, _ := strings.Cut(r.Plugin.ID, "/"); owner == "aiops" && slices.Contains(PolicyProviders(), name) {
				release[i].Plugin = failing(r.Plugin, filepath.Join(dir, name))
			}
		}
	}
	// The external harness, which the release does not ship yet (dist.Withheld).
	held := func(p kernel.Plugin, dir string) dist.Module {
		return dist.Module{Plugin: p, Manifest: dist.Manifest(aiops.Manifests, "plugins/"+dir)}
	}
	mods := append(release,
		held(harnessexternal.Plugin, "harness-external"),
		held(toolsmcpfacade.Plugin, "tools-mcp-facade"),
		held(commandharness.Plugin, "command-harness"),
		m(durabletoy.Plugin, "durable-toy"),
		m(tenantprobe.Plugin, "tenant-probe"),
		m(tenantrogue.Plugin, "tenant-rogue"),
		m(kvtest.Plugin, "kv-test"),
		m(kvprobe.Plugin, "kv-probe"),
		m(fleetprobe.Plugin, "fleet-probe"),
		m(secretsprobe.Plugin, "secrets-probe"),
		m(limiterprobe.Plugin, "limiter-probe"),
		m(dialerprobe.Plugin, "dialer-probe"),
		m(annotationsprobe.Plugin, "annotations-probe"),
		m(queryprobe.Plugin, "query-probe"),
		m(telemetryprobe.Plugin, "telemetry-probe"),
		m(inventoryprobe.Plugin, "inventory-probe"),
		m(managerprobe.Plugin, "manager-probe"),
		m(indexprobe.Plugin, "index-probe"),
		m(blobprobe.Plugin, "blob-probe"),
		m(jobstest.Plugin, "jobs-test"),
		m(jobsprobe.Plugin, "jobs-probe"),
		m(eventstest.Plugin, "events-test"),
		m(eventsprobe.Plugin, "events-probe"),
		m(eventspoll.Plugin, "events-poll"),
		m(eventssubscriber.Plugin, "events-subscriber"),
		m(load.Plugin, "load"),
		m(loaddriver.Plugin, "load-driver"),
		m(ledger.Plugin, "ledger"),
		m(ledgertwo.Plugin, "ledger-two"),
		m(audittest.Plugin, "audit-test"),
		m(auditprobe.Plugin, "audit-probe"),
		m(createlistener.Plugin, "create-listener"),
		m(tenantstest.Plugin, "tenants-test"),
		m(tenanttoy.Plugin, "tenant-toy"),
		m(sqlprobe.Plugin, "sql-probe"),
		m(httpprobe.Plugin, "http-probe"),
		m(gatewayprobe.Plugin, "gateway-probe"),
		m(tokensprobe.Plugin, "tokens-probe"),
		m(llmprobe.Plugin, "llm-probe"),
		m(notifiersprobe.Plugin, "notifiers-probe"),
		m(harnesstoy.Plugin, "harness-toy"),
		m(rogueagent.Plugin, "rogue-agent"),
		m(leasestatic.Plugin, "lease-static"),
		m(executornoop.Plugin, "executor-noop"),
		m(complianceprobe.Plugin, "compliance-probe"),
		m(pagesprobe.Plugin, "pages-probe"),
		m(toolsprobe.Plugin, "tools-probe"),
		m(chatprobe.Plugin, "chat-probe"),
		m(changesprobe.Plugin, "changes-probe"),
		m(approvalprobe.Plugin, "approval-probe"),
		m(freezetoy.Plugin, "freeze-toy"),
		m(freezetree.Plugin, "freeze-tree"),
		m(rogueapproval.Plugin, "rogue-approval"),
		m(rogueconsumer.Plugin, "rogue-consumer"),
		m(toyprovider.New(), "toy-provider"),
		m(toyconsumer.New(), "toy-consumer"),
		m(toyspine.New(), "toy-spine"),
		m(failapply.New(), "fail-apply"),
		m(panicapply.New(), "panic-apply"),
		m(slowapply.New(), "slow-apply"),
		m(badconfig.New(), "bad-config"),
		m(rogueprovider.New(), "rogue-provider"),
		m(leakygoroutine.New(), "leaky-goroutine"),
		m(slowdispose.New(), "slow-dispose"),
		m(unservedversion.New(), "unserved-version"),
		m(unsignedrow.New(), "unsigned-row"),
		m(foreignattestation.New(), "foreign-attestation"),
		m(teststate.New(), "teststate"),
		m(testsubmit.New(), "testsubmit"),
		m(probeprovider.New(), "probe-provider"),
	)
	for _, p := range examples.Plugins() {
		_, name, _ := strings.Cut(p.ID, "/example-")
		mods = append(mods, dist.Module{Plugin: p, Manifest: dist.Manifest(examples.Manifests, name)})
	}
	return mods
}

// failing returns p as a provider that fails while it runs, as a row of fail-apply with a trigger does:
// while the file trigger exists its activation fails, and once it is gone the next retry succeeds.
func failing(p kernel.Plugin, trigger string) kernel.Plugin {
	real, broken := p.Apply, errors.New(p.ID+" fails on purpose")
	p.Apply = func(c *kernel.Context, cfg any) error {
		if _, err := os.Stat(trigger); err == nil || os.Remove(trigger+FailNext) == nil {
			return broken
		}
		c.Go("the trigger of "+p.ID, func(ctx context.Context) error {
			if !def.AwaitFile(trigger, ctx.Done()) {
				return nil
			}
			return broken
		})
		return real(c, cfg)
	}
	return p
}

// ReconnectBudget is the reconnect budget of the proxy of the test distribution.
const ReconnectBudget = 5 * time.Second

// timings are the Timings of the proxy of the test distribution, shorter than those of a
// release so that they fit its limits.yaml, a load deadline and a dispose deadline of 1 s
// each (ADR-041 decision 16; the owner answers of 2026-12-05 on group 2, answer G2-Q12).
var timings = aiopsremote.Timings{Handshake: 700 * time.Millisecond, UpdateConfig: 500 * time.Millisecond, Ping: time.Second,
	Pong: time.Second, Deactivate: 400 * time.Millisecond, Budget: ReconnectBudget, FirstWait: 50 * time.Millisecond,
	LastWait: 500 * time.Millisecond, Held: 5 * time.Second}

// Distribution returns what the test binary links: the table of Modules, whose proxy is
// the factory of plugins/remote with the timings above, which may serve the test
// definition probe through its provider (answers G2-Q12 and G2-QA). Boot gives
// that factory the load deadline after --limits, not the default read here.
func Distribution() (serve.Distribution, error) {
	reg, err := dist.Table(aiopsremote.Factory(timings, []aiopsremote.Callback{probeprovider.Served()}), Modules()...)
	if err != nil {
		return serve.Distribution{}, fmt.Errorf("testdist: %w", err)
	}
	reg.Keys = map[string]kernel.AnyKey{}
	for _, k := range def.Keys() {
		reg.Keys[k.Name()] = k
	}
	ld, err := fs.ReadFile(shipped, "limits.yaml")
	if err != nil {
		return serve.Distribution{}, err
	}
	lim, err := boot.ParseLimits("limits.yaml", ld)
	if err != nil {
		return serve.Distribution{}, fmt.Errorf("testdist: %w", err)
	}
	// One file system whose walk lists both, as the launcher's toolbox walks it.
	files := fstest.MapFS{}
	for _, fsys := range []fs.FS{dist.Shipped(), dist.Withheld(), shipped} {
		err := fs.WalkDir(fsys, ".", func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				f := &fstest.MapFile{}
				f.Data, err = fs.ReadFile(fsys, p)
				files[p] = f
			}
			return err
		})
		if err != nil {
			return serve.Distribution{}, err
		}
	}
	return serve.Distribution{Registry: reg, Signed: Signed, Limits: lim, Shipped: files, Kernel: teststate.RecordKernel}, nil
}
