// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// jobBlock returns the lines of the named job of the workflow.
func jobBlock(t testing.TB, ci, job string) string {
	t.Helper()
	lines := strings.Split(ci, "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == job+":" && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "    ") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("ci.yml has no job %s", job)
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.HasPrefix(l, "  ") && len(l) > 2 && l[2] != ' ' && strings.TrimSpace(l) != "" {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

// stepBlocks splits a job block into its steps.
func stepBlocks(job string) []string {
	var steps []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			steps = append(steps, strings.Join(cur, "\n"))
			cur = nil
		}
	}
	for _, l := range strings.Split(job, "\n") {
		if strings.HasPrefix(l, "      - ") {
			flush()
		}
		if len(cur) > 0 || strings.HasPrefix(l, "      - ") {
			cur = append(cur, l)
		}
	}
	flush()
	return steps
}

// targetBody returns the recipe of a Makefile target, through its last continuation line.
func targetBody(t testing.TB, mk, target string) string {
	t.Helper()
	lines := strings.Split(mk, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, target+":") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("Makefile has no target %s", target)
	}
	var b []string
	for i := start + 1; i < len(lines); i++ {
		l := lines[i]
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if !strings.HasPrefix(l, "\t") {
			break
		}
		b = append(b, l)
	}
	return strings.Join(b, "\n")
}

// ADR-064 decision 55: the CI jobs test, race, race-long, plugin-check, builder, builder-image, s6a-exit,
// s1-suites, infra-suites, test-release, remote-runtime, systemd-units, s4a-exit, s5-exit, s7-exit-host, leg-a,
// charts-install and the nightly token-load start test stores after container-runtime where the job runs it.
// They append stores.env to $GITHUB_ENV and end with an always-run make test-stores-clean step.
// The S2a and S2b exits and the Compose part of S7 start none: their harness does, for the pipeline too.
// None of them adds a service container or --skip.
func TestCITestStoresWiring(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci := string(b)
	b, err = os.ReadFile("../../.github/workflows/token-load.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test", "race", "race-long", "plugin-check", "builder", "builder-image", "s6a-exit", "s1-suites", "test-release", "remote-runtime", "systemd-units", "infra-suites", "s4a-exit", "s5-exit", "s7-exit-host", "leg-a", "charts-install", "token-load"} {
		workflow := ci
		if name == "token-load" {
			workflow = string(b)
		}
		job := jobBlock(t, workflow, name)
		if name == "token-load" && !strings.Contains(job, "\n    runs-on: ubuntu-24.04\n") {
			t.Errorf("%s: runs-on is not ubuntu-24.04", name)
		}
		steps := stepBlocks(job)
		if len(steps) == 0 {
			t.Errorf("%s: no steps", name)
			continue
		}
		store := -1
		runtime := -1
		for i, st := range steps {
			if strings.Contains(st, "make test-stores") && strings.Contains(st, `cat "${RUNNER_TEMP}/aiops-runtime/stores.env" >> "$GITHUB_ENV"`) {
				store = i
			}
			if strings.Contains(st, "make container-runtime") {
				runtime = i
			}
		}
		if store < 0 {
			t.Errorf("%s: no step runs make test-stores and appends stores.env to $GITHUB_ENV", name)
		}
		if runtime >= 0 && store >= 0 && store < runtime {
			t.Errorf("%s: test stores start at step %d before container-runtime at step %d", name, store, runtime)
		}
		last := steps[len(steps)-1]
		if !strings.Contains(last, "if: always()") || !strings.Contains(last, "make test-stores-clean") {
			t.Errorf("%s: last step is not an always-run make test-stores-clean:\n%s", name, last)
		}
		if strings.Contains(job, "services:") {
			t.Errorf("%s: adds a service container", name)
		}
		if strings.Contains(job, "--skip") {
			t.Errorf("%s: passes --skip", name)
		}
	}
	for _, name := range exits {
		job := jobBlock(t, ci, name)
		if strings.Contains(job, "test-stores") || strings.Contains(job, "stores.env") || strings.Contains(job, "services:") || strings.Contains(job, "--skip") {
			t.Errorf("%s: the harness of the exit starts its stores, and the job none", name)
		}
	}
}

// exits are the jobs whose harness starts the stores of each environment.
var exits = []string{"s2a-exit", "s2a-exit-local", "s2b-exit", "s7-exit"}

// ADR-064 decision 55: the Makefile mirrors the store wiring, and the targets that run
// the suites source stores.env so the image-path smoke and verify receive the DSN.
func TestMakefileTestStoresWiring(t *testing.T) {
	b, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	mk := string(b)
	for _, target := range []string{"test-stores", "test-stores-clean"} {
		body := targetBody(t, mk, target)
		if !strings.Contains(body, "tools/teststores") {
			t.Errorf("Makefile target %s does not call tools/teststores:\n%s", target, body)
		}
	}
	for _, target := range []string{"check", "infra-suites $(INFRA_SUITES)", "postgres-18", "s4a-exit", "s5-exit", "s7-exit-host token-load", "s8a-exit-host s8a-exit-compose s8a-exit-model", "leg-a"} {
		body := targetBody(t, mk, target)
		if !strings.Contains(body, "$(TEST_STORES_ENV)") || !strings.Contains(body, "test-stores-clean") || !strings.Contains(body, "trap") {
			t.Errorf("Makefile target %s does not source stores.env and trap cleanup:\n%s", target, body)
		}
	}
	for _, target := range []string{"builder", "builder-image", "s6a-exit-host", "s1-suites", "test-release", "remote-runtime", "systemd-units"} {
		body := targetBody(t, mk, target)
		if !strings.Contains(body, "$(TEST_STORES_ENV)") {
			t.Errorf("Makefile target %s sources no stores.env for the DSN:\n%s", target, body)
		}
	}
	for _, target := range []string{"s2a-exit", "s2b-exit", "s6a-exit-docker"} {
		if body := targetBody(t, mk, target); strings.Contains(body, "$(TEST_STORES_ENV)") || !strings.Contains(body, "env -u AIOPS_TEST_DSN -u AIOPS_TEST_S3 ") {
			t.Errorf("Makefile target %s hands its harness the stores of another run:\n%s", target, body)
		}
	}
	if strings.Contains(mk, "--skip") {
		t.Error("Makefile passes --skip")
	}
}

// infraCase is one command of make infra-suites, as the shell passes it to go with
// MATRIX_STEP, or the variables of the embedded engine, before it where they are set, and
// the tests that must each leave a PASS line. passes counts the packages that each
// have the test, 1 where it is not set.
type infraCase struct {
	cmd    string
	names  []string
	passes int
}

// infraSuite is the case that runs the named tests of a package and no other.
func infraSuite(pkg string, names ...string) infraCase {
	return infraCase{cmd: "go test -race -count=1 -timeout 30m -v -run ^(" + strings.Join(names, "|") + ")$ " + pkg, names: names}
}

const smokeboot = "./cmd/aiopsctl/smokeboot"

// noDSN is before a case that runs on the embedded engine.
const noDSN = "AIOPS_TEST_DSN= AIOPS_TEST_EMBEDDED=1 "

// infraSuites is the full list of make infra-suites (ADR-064 decision 55): what the parts
// run together, each case in one of them.
var infraSuites = []infraCase{
	{cmd: "go test -count=1 ./internal/container ./tools/teststores"},
	{cmd: "go test -count=1 -v -run ^TestObjectStoreAnswersOnS3$ ./tools/teststores", names: []string{"TestObjectStoreAnswersOnS3"}},
	{cmd: "go -C sdk/testkit test -race -count=1 -timeout 30m -v -run OnDSN$ ./sqlfake", names: []string{
		"TestOpenOnDSN",
		"TestProvisionSchemaOnDSN",
		"TestTwoInstancesOnOneServerOnDSN",
		"TestFourKeysOnDSN",
		"TestConformanceOnDSN",
		"TestTypedOperationsOnDSN",
		"TestProvisionThroughAMigratorOnDSN",
		"TestAFileReachesTheRowsOfEveryTenantOnDSN",
		"TestApplyNamespaceAfterAnEndBetweenStepsOnDSN",
		"TestNamespaceVersionsAndRightsOnDSN",
		"TestGrantNamespaceRunsAgainAfterADeadlockOnDSN",
		"TestTwoInstancesOfAnEventsProviderOnDSN",
		"TestBadMigrationRollsBackOnDSN",
		"TestForMakesWhatThePluginDeclaresOnDSN",
		"TestCloseEndsWhoStillConnectsOnDSN",
		"TestAReaderSeesTheViewsAloneOnDSN",
		"TestAPlainViewShowsAReaderNoOtherTenantOnDSN",
	}},
	{cmd: "AIOPS_TEST_DSN= AIOPS_TEST_EMBEDDED=1 go -C sdk/testkit test -race -count=1 -timeout 30m -v -run ^(TestOpenOnEmbedded|TestConformanceOnEmbedded|TestTwoInstancesOnEmbedded|TestProvisionSchemaOnDSN|TestFourKeysOnDSN|TestTypedOperationsOnDSN|TestBadMigrationRollsBackOnDSN|TestProvisionThroughAMigratorOnDSN|TestAFileReachesTheRowsOfEveryTenantOnDSN|TestApplyNamespaceAfterAnEndBetweenStepsOnDSN|TestNamespaceVersionsAndRightsOnDSN|TestGrantNamespaceRunsAgainAfterADeadlockOnDSN|TestTwoInstancesOfAnEventsProviderOnDSN|TestForMakesWhatThePluginDeclaresOnDSN|TestStopLeavesNoProcess|TestServerEndsWithItsProcess)$ ./sqlfake/...", names: []string{
		"TestOpenOnEmbedded",
		"TestConformanceOnEmbedded",
		"TestTwoInstancesOnEmbedded",
		"TestProvisionSchemaOnDSN",
		"TestFourKeysOnDSN",
		"TestTypedOperationsOnDSN",
		"TestBadMigrationRollsBackOnDSN",
		"TestProvisionThroughAMigratorOnDSN",
		"TestAFileReachesTheRowsOfEveryTenantOnDSN",
		"TestApplyNamespaceAfterAnEndBetweenStepsOnDSN",
		"TestNamespaceVersionsAndRightsOnDSN",
		"TestGrantNamespaceRunsAgainAfterADeadlockOnDSN",
		"TestTwoInstancesOfAnEventsProviderOnDSN",
		"TestForMakesWhatThePluginDeclaresOnDSN",
		"TestStopLeavesNoProcess",
		"TestServerEndsWithItsProcess",
	}},
	infraSuite(smokeboot,
		"TestBootstrapOnDSN", "TestBootstrapFileOnDSN", "TestBootstrapTwoDBConnectIsolationOnDSN",
		"TestBootstrapRoleSwitchingOnDSN", "TestTwoSitesShareOneServerOnDSN", "TestSQLPlatformOnDSN", "TestLeaseDoneClosesOnSessionLossOnDSN",
		"TestReleasedLeaseFreesTheLockOnDSN", "TestJobsQueueSuiteOnDSN", "TestJobsQueueSchemaOnDSN",
		"TestJobsQueueReplicaOnDSN", "TestJobsQueueStopKeepsWorkOnDSN", "TestJobsQueueRetentionOnDSN",
		"TestJobsQueueRetentionKeepsTheRestOnDSN", "TestJobsQueueBucketOnDSN", "TestJobsQueueTenantColumnOnDSN",
		"TestJobsQueueRunsAConsumerOnDSN", "TestJobsQueueUniqueUnderLoadOnDSN", "TestJobsQueueUnloadsInAnOutageOnDSN",
		"TestJobsQueueUnloadsAsItsClientStartsOnDSN", "TestJobsQueueCancelsWithTheCommitOnDSN",
		"TestJobsQueueCancelsInOneOrderOnDSN", "TestJobsQueueTakesNoCommandOfAReaderOnDSN",
		"TestJobsQueueIdleKindOnDSN", "TestJobsQueueIdleJobsHoldNobodyUpOnDSN",
		"TestJobsQueueOldJobIsNotHeldBackOnDSN", "TestJobsQueueRescueOnDSN", "TestJobsQueueWorksOffABacklogOnDSN",
		"TestJobsQueueGivesBackTheJobsOfAGoneClientOnDSN", "TestStatefulTxOnDSN", "TestPlatformEnqueueRunsWithNoHandle",
		"TestPlatformEmitDeliversWithNoHandle", "TestSqlTxWithNoHandleIsStillRefused",
		"TestPlatformLoginCannotEnterAnotherRole", "TestLimitZeroPausesATenant", "TestAPausedBacklogHoldsUpNoOtherTenant",
		"TestPausedTenantsLeaveABusyOneItsRate", "TestBusyTenantsHoldUpNoOther", "TestPurgeDropsWhatThePlatformHoldsOnDSN",
		"TestSQLPostgresOnDSN", "TestAsRestoresTheCallersRoleOnDSN", "TestAsRestoresAfterErrorAndPanicOnDSN",
		"TestUnloadWaitsForAnAdmittedCommitOnDSN", "TestCommitRefusedAfterUnloadOnDSN", "TestMaintainTakesNoCallerLeaseOnDSN",
		"TestListenLeavesNoSessionStateOnDSN", "TestUpsertKeepsTwoTenantsApartOnDSN", "TestSameTableNameInTwoSchemasOnDSN",
		"TestArbitrationOnDSN", "TestDrainedAnswersAfterUnloadOnDSN", "TestOneTransactionOnDSN",
		"TestSQLDriverWaitsForRolesAndNamespacesOnDSN", "TestParticipantWithoutSchemaReachesNoTableByNameOnDSN",
		"TestCatalogOfTheBinaryIsCheckedOnDSN", "TestFullPoolHoldsUpNoCheckOnDSN", "TestNoTenantReachesNoRowOnDSN",
		"TestMigrationEndsWithItsConsumerOnDSN", "TestTwoPacksReadOnlyTheirOwnOnDSN"),
	{cmd: "go test -race -count=1 -timeout 30m -v -run ^(TestConformance)$ ./plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/limiter ./plugins/jobs-queue ./plugins/events-outbox ./test/dist/plugins/events-poll ./plugins/secrets ./plugins/llm-gateway ./plugins/notifications ./plugins/signal-core ./plugins/compliance ./plugins/agent-runs ./plugins/casefile ./plugins/paging", names: []string{"TestConformance"}, passes: 15},
	infraSuite("./plugins/blob-s3", "TestConformance"),
	{cmd: "go test -race -count=1 -timeout 30m -v -run ^(TestConformance)$ ./plugins/config-refs ./plugins/durable ./plugins/http-server ./plugins/kek-local-file ./plugins/tenant-handle ./test/dist/plugins/kv-test", names: []string{"TestConformance"}, passes: 6},
	infraSuite("./plugins/telemetry", "TestMetricsConformance", "TestTracerConformance"),
	{cmd: "go -C sdk test -race -count=1 -timeout 30m -v -run ^(TestConformance)$ ./def/blob/v0/fake ./def/configrefs/v0/fake ./def/durable/v0/fake ./def/events/v0/fake ./def/http/v0/fake ./def/jobs/v0/fake ./def/kek/v0/fake ./def/kv/v0/fake ./def/limiter/v0/fake ./def/metrics/v0/fake ./def/secrets/v0/fake ./def/tenants/v0/fake ./def/tracer/v0/fake", names: []string{"TestConformance"}, passes: 13},
	infraSuite(smokeboot,
		"TestShippedRefsReachTheStoreOnS3"),
	infraSuite("./test/internal/exitenv", "TestObjectsOfABusyBucketOnS3"),
	infraSuite(smokeboot,
		"TestDurableOnDSN", "TestDurableLeaderLockOnDSN", "TestStaticMigratorOnDSN", "TestIdleLeaderLosesLockOnDSN",
		"TestKVPostgresOnDSN", "TestKVPostgresSuiteOnDSN", "TestLimiterSuiteOnDSN", "TestLimiterOnDSN",
		"TestSecretsSuiteOnDSN", "TestSecretsOnDSN", "TestSecretsInATransactionOnDSN", "TestSecretsUnloadsUnderALockOnDSN",
		"TestPIIPseudonymSuiteOnDSN", "TestPIIPseudonymOnDSN", "TestAuditChainOnDSN", "TestNotifierWebhookSuiteOnDSN",
		"TestNotifiersOnDSN", "TestNotificationsSuiteOnDSN", "TestNotificationsTwoWorkersOnDSN",
		"TestNotificationsPeerEndsWindowOnDSN", "TestNotificationsCrashOnDSN", "TestSignalsTwoReplicasOnDSN",
		"TestAPayloadThatComesAgainAsItsJobEndsOnDSN", "TestSignalsAProcessThatLeavesOnDSN",
		"TestSignalsAParserThatHangsOnDSN", "TestSignalsAcknowledgementOnDSN", "TestPlacementOnDSN", "TestAStormOnDSN",
		"TestComplianceTwoReplicasOnDSN", "TestChatTwoReplicasOnDSN", "TestChatStopFromAnotherProcessOnDSN",
		"TestChatOutageOnDSN", "TestChatopsSlackTurnOnDSN", "TestChatopsSlackApprovalOnDSN", "TestLLMGatewaySuiteOnDSN",
		"TestLLMGatewayBudgetOnDSN", "TestLLMGatewayOutageOnDSN", "TestLLMGatewayCrashOnDSN", "TestToolsSuiteOnDSN",
		"TestToolsTwoReplicasOnDSN", "TestReadToolsOnDSN", "TestAgentRunsSuiteOnDSN",
		"TestARunOfTheAPIRoleIsHandedToItsJobOnDSN", "TestAskOnDSN", "TestARemoteHarnessRunsOnDSN",
		"TestTheLoopAndItsRowsOnDSN", "TestIncidentsOnDSN", "TestAnInvestigationOnDSN", "TestPagingOnDSN",
		"TestExternalOncallOnDSN", "TestAHungProviderHoldsUpNoOtherTenantOnDSN", "TestKernelDataToolsOnDSN", "TestIncidentsOnTheBinary", "TestFirstBootCreatesDefaultOnce",
		"TestSecondBootDispatchesNothing", "TestACrashAfterDispatchRunsAgain", "TestTenantDirectorySuiteOnDSN",
		"TestBindingAuditAndEventCommitTogether", "TestListNeedsNoHandle", "TestARoleOfAnotherTenantDoesNotCount",
		"TestAuthzReadsNoCache", "TestTenantsInATransactionOnDSN", "TestTombstonedAndReservedIdsAreRefused",
		"TestACallOfATenantOnTheBinary", "TestApprovalSuiteOnDSN", "TestApprovalOnDSN", "TestApprovalExpiresOnDSN",
		"TestVotesAtOnceOnDSN", "TestApprovalEmitsBeforeItAppendsOnDSN", "TestChangeHubSuiteOnDSN", "TestChangeHubOnDSN",
		"TestDispatchesAtOnceOnDSN", "TestVotesAndReportsAtOnceOnDSN", "TestAnOpenCallShowsSignsOfLifeOnDSN",
		"TestALeaseForATokenOfTheLedgerOnDSN", "TestPlanAndVerifyGetNoLeaseOnDSN", "TestTheSurfacesOnTheBinary",
		"TestAskAndDecideWithAiopsctlOnDSN", "TestRemediationOnDSN", "TestAFailedWriteIsUndoneOnceApprovedOnDSN",
		"TestApplyTwiceIsOneWriteOnDSN", "TestAHungExecutorIsLostAndTheNextTenantStillRunsOnDSN",
		"TestARestartOfTheDispatcherLosesItsCallOnDSN", "TestAVoteThatIsHeardOfLateIsNotWrittenOnDSN",
		"TestTheFiveActionsOnDSN", "TestTheVerdictsOnAClusterOnDSN", "TestTenantTreesOnDSN",
		"TestATreeRowWithTheProcessFormIsRefused", "TestSmokeOfAPluginOfTenantScopeOnDSN",
		"TestSmokeOfTheExternalOncallProviderOnDSN", "TestAdminAPIOnTheBinary", "TestAuthOnDSN",
		"TestASecretItsUseAndItsRecordCommitTogether", "TestIdentityServiceTokenOnDSN", "TestAiopsStackOnTheBinary",
		"TestFleetOnDSN", "TestRegisterSucceedsWithTheDatabaseDown", "TestFleetAuditAndEventCommitTogether",
		"TestNoTableOfTheFleetIsReadWithoutAHandle", "TestFleetWithTheTemplatesOfAgentBase", "TestARevocationOfTheAPIOnDSN",
		"TestAnAgentRegistersWithASilentDatabaseOnDSN", "TestTheFleetEmitsBeforeItAppendsOnDSN", "TestTheFleetOnTheBinary",
		"TestWhatComesInOnTheBinaryOnDSN", "TestGatewayRendererOnDSN", "TestTheGatewayFollowsAuthOnDSN", "TestEnrolmentOnDSN",
		"TestARotationOnDSN", "TestEventsOutboxSuiteOnDSN", "TestEventsOutboxOnDSN", "TestEventsOutboxRegistersAgainOnDSN",
		"TestEventsOutboxKeepsUpOnDSN", "TestEventsOutboxHandsOverOnDSN", "TestEventsOutboxKeepsUpOnASlowDiskOnDSN",
		"TestEventsOutboxRestartsOnDSN", "TestEventsOutboxTwoProcessesOnDSN", "TestEventsOutboxGoesOnAfterACleanStopOnDSN",
		"TestEventsOutboxJobsStayWithTheRowOnDSN", "TestEventsOutboxLetsASubscriberGoOnDSN",
		"TestEventsOutboxLongHandlerOnTwoProcessesOnDSN", "TestMigratorSchemaKeepsItsOwnRightsOnDSN",
		"TestOldBinaryRunsOnNewerSchemaOnDSN", "TestParticipantWithoutSchemaGetsItsRoleOnDSN",
		"TestBadModuleDoesNotStopTheOthersOnDSN", "TestMigrationCannotCommitOnDSN", "TestRegistryKeepsNamespacesOnDSN",
		"TestPluginThatLeavesTheDriverAppliesItsNextVersionOnDSN", "TestStandbyIsActiveAndWithholdsDurableOnDSN",
		"TestStandbyTakesOverOnDSN", "TestLeaderRecoversAfterSessionLossOnDSN", "TestLeaderReturnsBetweenOperationsOnDSN",
		"TestPurgeWhileNobodyLeadsOnDSN", "TestExpansionRetriesAfterAnOutageOnDSN", "TestRefusedRowIsNotTriedAgainOnDSN",
		"TestDetachIsTriedAgainAfterAnOutageOnDSN", "TestRestoredCandidateLosesItsRolesOnDSN", "TestDurableSuiteOnDSN",
		"TestRowMountedDuringTheFirstTermOnDSN", "TestRestoredCandidateOfALostTermOnDSN",
		"TestLeaderRefusesACatalogWithoutItsColumnOnDSN", "TestSlowRowTakesNoTimeOfTheOthersOnDSN",
		"TestRowThatNeverEndsHoldsUpNothingOnDSN", "TestOperationWaitsOnceForSlowRowsOnDSN",
		"TestOperationKeepsTheRolesOfItsCandidateOnDSN", "TestOperationMeetsTheFirstTryOfARowOnDSN", "TestDurablePurgeOnDSN",
		"TestExternalNamespaceIsRecordedOnDSN", "TestPurgeOfADetachedPluginBlocksOnDSN",
		"TestAnAttachedPluginPurgesItsExternalNamespacesOnDSN", "TestRegistryOfVersionOneIsUpgradedOnDSN",
		"TestStackProvisioningOnDSN", "TestInterruptedPurgeOnDSN", "TestPurgeRefusesASchemaThatOthersDependOnOnDSN",
		"TestRegistryFollowsTheVersionTableOnDSN", "TestPurgeAfterRestartNamesTheMissingKindOnDSN",
		"TestPurgeKeepsTheSchemaOfAnotherTenantOnDSN", "TestPurgeOfAProviderKeepsTheSharedOutboxOnDSN",
		"TestPurgeEndsWithItsContextOnDSN", "TestPurgeDoesNotWaitForASlowRowOnDSN",
		"TestPurgeForAnUnknownTenantDropsNothingOnDSN", "TestOutboxNamespaceOnDSN", "TestOutboxSQLOnDSN",
		"TestOutboxSQLRelayRegistersAgainOnDSN", "TestOutboxSQLPassesTheSuiteOnDSN"),
	infraSuite("./test/dashboards", "TestEachViewIsOfTheTenantDefaultOnDSN", "TestEachPanelReadsTheViewsOnDSN"),
	infraSuite("./plugins/casefile",
		"TestAnIncidentFromItsFirstAlertToItsLast",
		"TestADatabaseOfTheFirstReleaseKeepsItsInvestigations",
		"TestADeliveryThatComesAgain",
		"TestTheMarkerAndInvestigateAgain",
		"TestWhoIsInvestigated",
		"TestARunThatWaits",
		"TestHowARunEnds",
		"TestTheEndOfAnIncidentEndsItsRun",
		"TestAChangeOnTheIncident",
		"TestTheRoutes",
		"TestWithoutItsNeighbours"),
	infraSuite("./plugins/paging",
		"TestWhatAPageSays",
		"TestAPageSurvivesARestart",
		"TestAPageComesSoonAfterAnOutage",
		"TestWhileTheIncidentsAreAway",
		"TestTheEndReachesTheProvider",
		"TestTheBeatStops",
		"TestABeatThatNeverCame",
		"TestAProviderWithAMonitor",
		"TestTheRoutes",
		"TestWithoutItsNeighbours"),
	infraSuite("./plugins/agent-runs", "TestTheTranscript", "TestARunOfTheAPIRole", "TestTheJobOfARun", "TestAProcessThatDied", "TestARunThatNobodyStartsAgain", "TestAnOpenBreaker", "TestADispatchThatMeetsTheEnd", "TestATenantSelectsWhatItMay", "TestNoRunThatWritesStartsAgain"),
	infraSuite("./plugins/audit-chain", "TestConformance", "TestAppendsOfAnIntervalMakeOneSeal", "TestAnAppendBehindASealThatRunsIsSealed"),
	infraSuite("./plugins/tenant-lifecycle",
		"TestConformance",
		"TestAListenerThatIsNotActiveDelaysTheSaga",
		"TestLastAttemptUndoes",
		"TestAnAttemptThatTheProcessDidNotFinishCounts",
		"TestAStepThatOutlastsItsJobFails",
		"TestTheRowsOfAnArtifactHearTheSaga",
		"TestAJobThatNamesNoTenantIsDropped",
		"TestReservedIds"),
	infraSuite("./plugins/update-check",
		"TestTheWholeRequestIsWhatThePageLists",
		"TestNothingIsSentBeforeADayOfLooking",
		"TestNothingIsEverSentWithTheCheckOff",
		"TestLogModeShowsTheRequestOfTheSite",
		"TestTheDayBeginsAgainAfterAPause",
		"TestReplicasSendOneRequestADay",
		"TestARequestIsClaimedBeforeItLeaves",
		"TestAHostileAnswer",
		"TestASiteWithNoWayOutNoticesNothing",
		"TestANewerVersionIsSaidOnceInEachProcess"),
	infraSuite("./plugins/tenant-directory",
		"TestConformance",
		"TestLimitsAreTheConfigOfTheRow",
		"TestTheFirstAdministrators",
		"TestTheStepIsMadeOnceAndUndone"),
	infraSuite("./plugins/tenant-trees", "TestConformance", "TestConformanceOfTheBoundViews"),
	infraSuite("./plugins/approval", "TestConformance"),
	infraSuite("./plugins/change-hub", "TestConformance", "TestVerifiersConformance", "TestNothingMovesAChangeOutsideTheTable"),
	infraSuite("./plugins/credential-lease", "TestConformance", "TestALeaseLeavesNoCredentialBehind", "TestALeaseOutlivesTheProcessInTheTableAlone"),
	infraSuite("./plugins/audit-chain", "TestTheRouteExportsTheChainOfTheCaller", "TestARequestOfNoPageIsRefused", "TestTheRowRunsWithoutHTTP"),
	infraSuite("./plugins/secrets", "TestPutIsAuditedWithoutTheValue", "TestAWriteWithNoRecordIsNone", "TestADatabaseOfTheFirstReleaseTakesTheRow", "TestTheOperatorWritesForATenantOfTheSite"),
	infraSuite("./plugins/limiter", "TestAKeptAmountThatNobodyReleasedIsAudited", "TestAnExpiredKeptHolderWaitsForItsRecord"),
	infraSuite("./plugins/auth",
		"TestConformance",
		"TestNoSecretIsStored",
		"TestAUseIsWrittenOnceAMinute",
		"TestATokenIsCheckedWithoutTheDatabase",
		"TestATokenIsCheckedWithASilentDatabase",
		"TestTwoProcesses",
		"TestADeniedTokenOutlivesItsTenant",
		"TestNoRowOfATenantIsSeenByAnother",
		"TestAnEndedCallLeavesNothing",
		"TestARevocationEndsALineThatOpensMeanwhile"),
	infraSuite("./plugins/fleet",
		"TestConformance",
		"TestAPollIsOneReadAndACompare",
		"TestAComposeFailureKeepsWhatTheAgentRuns",
		"TestARevisionComposesForEveryAgentInUse",
		"TestTooManyPipelinesAreRefused",
		"TestEnrolmentsAtOnceMatch",
		"TestWhatSomebodyDidIsInTheChain",
		"TestTheHistoryOfAnAgentIsBounded",
		"TestWhatIsHeldIsBounded",
		"TestANewerPollStands",
		"TestASweepSeesWhatHappensMeanwhile",
		"TestASweepKeepsTheCompositionsInUse",
		"TestSweepsAtOnceSayATransitionOnce"),
	infraSuite("./plugins/gateway-renderer",
		"TestConformance",
		"TestTwoRequestsRenderOnce",
		"TestAnOlderSnapshotNeverLandsLater",
		"TestPublishedNeedsEveryReplica",
		"TestARevokedTokenIsRendered",
		"TestAnEmptyKeySet",
		"TestTheReadBackFindsWhatDidNotLand"),
	infraSuite("./test/agent", "TestTheCallsOfAnAgentOnTheEdge"),
	infraSuite("./plugins/jobs-queue/internal/core", "TestARunIsUniqueInItsMinuteOnDSN", "TestAClientTakesWhatItCanRunOnDSN", "TestAJobRingsAtItsCommitOnDSN"),
	infraSuite("./plugins/events-outbox/internal/core", "TestPassOnDSN", "TestAttemptGoesOnOnDSN", "TestAnAttemptThatEndedHoldsUpNoneOnDSN", "TestAJobThatIsHeldBrieflyHoldsUpNoneOnDSN", "TestAnEventThatWasTakenMeanwhileIsNotDeliveredOnDSN", "TestAnUnloadWarnsOfNothingOnDSN", "TestCallsReadNoBacklogOnDSN"),
	infraSuite("./test/dist",
		"TestRemoveDetachesDisableKeepsOnDSN", "TestStandbyBootsAndServesOnDSN",
		"TestRefusedMigrationIsNamedToTheOperatorOnDSN", "TestSlowMigrationDoesNotStopBootOnDSN",
		"TestDurableRemountedInAnOutageOnDSN", "TestReloadWithAWrongDSNIsRolledBackOnDSN",
		"TestSecretRefBehindTheLeaderNamesTheCycleOnDSN", "TestKilledWorkerOnDSN", "TestRoleAPIOnAppliedDatabaseOnDSN",
		"TestBootNamesWhatTheDatabaseLacksOnDSN", "TestDurableReloadOnDSN", "TestRemoteDurableOnDSN",
		"TestKVSwapThatRestartsItsDatabaseOnDSN", "TestKVSwapOnDSN", "TestAClientCannotNameItsActor",
		"TestAcceptLossIsRecordedBeforeTheSwap", "TestKVSwapOfAStoppedSiteOnDSN", "TestEventsSwapOnDSN",
		"TestEnableEventsPollLiveOnDSN", "TestSelfHostFullShapeBoots", "TestLoadDriverRestartsOnDSN"),
	infraSuite(smokeboot,
		"TestProvidersRecordTheirSeriesOnDSN", "TestSeriesHoldNoIdentifier"),
	infraSuite("./test/dist",
		"TestSecretRefResolvesInItsOwnScope", "TestSecretRefOfAnotherScopeIsRejected",
		"TestSecretRefWaitsAtBootAndNeedsNoOtherEvent", "TestMissingSecretFailsAnOptionalRow",
		"TestMissingSecretStopsBootForARequiredRow", "TestSecretRefWithNoResolverComposed",
		"TestSecretRefOfSqlPostgresNamesTheCycle", "TestRemoteCallbacksOnDSN", "TestResidueRemoteOnDSN",
		"TestARemotePluginReadsItsOwnSecret", "TestPurgeRemovesARemoteScopesSecret"),
	infraSuite("./cmd/aiopsctl", "TestSecretRefInTheCliProfile"),
	infraSuite("./test/recomposition", "TestASecondCommitterIsRefusedAndNamesComposer", "TestALostLeaseDropsReadiness", "TestAHolderWithoutItsSessionCommitsNothing", "TestAGenerationThatRestartsSqlPlatformKeepsTheLock", "TestRestoreIsAudited", "TestJudgeFailureRollsBack", "TestJudgeRunsAgainAfterTheRollback"),
	infraSuite("./test/dist/plugins/load/internal/core", "TestDoIsIdempotentByID", "TestRowsShowWhatAProviderLoses", "TestDoneLeavesNoResultOut", "TestHoldNeedsEveryPart"),
	{cmd: "go test -race -count=1 -timeout 30m -v -run ^TestRestartShort$/^sql-postgres$ ./test/infra", names: []string{"TestRestartShort/sql-postgres"}},
	{cmd: "go test -race -count=1 -timeout 30m -v -run ^TestRestartShort$/^http-server$ ./test/infra", names: []string{"TestRestartShort/http-server"}},
	infraSuite("./test/infra", "TestRestartFaults"),
	infraSuite("./test/infra", "TestEventsPullSuiteOnDSN", "TestEventFaultsOnDSN"),
	infraSuite("./test/dist",
		"TestResidueOnDSN", "TestPurgeIsolationOnDSN", "TestDigestCoversConstraintsDefaultsAndTriggersOnDSN",
		"TestPurgeRefusedWhileComposed", "TestPurgeBlocksOnAKind", "TestPurgeAfterKVSwapOnDSN", "TestPluginOperationsOnDSN",
		"TestAUsedApprovalStaysUsedOnDSN", "TestAnActOfAPersonOnDSN", "TestAFailedGenerationRestoresTheFiles",
		"TestASettingOfAPackCanBeTakenBackOnDSN"),
	infraSuite("./test/dist/plugins/events-poll", "TestRelayOnDSN", "TestSubscriberLeavesInAnOutageOnDSN"),
	infraSuite("./test/spike/s3/onetx", "TestMeasureCommandOnDSN", "TestProbesSeeAWayOutOnDSN"),
	{cmd: "go -C sdk test -race -count=1 -timeout 30m -v -run ^(TestCheckCatalogRefusesMissingTableAndColumnOnDSN|TestUpsertWithoutTenantIndexRefusedOnDSN)$ ./def/sql/v0/driver", names: []string{
		"TestCheckCatalogRefusesMissingTableAndColumnOnDSN", "TestUpsertWithoutTenantIndexRefusedOnDSN",
	}},
	infraSuite("./plugins/sql-postgres", "TestRolePoolIsResetOnSchemaNotice", "TestTheProbeAsksTheDatabaseOnDSN"),
	infraSuite("./internal/authoring", "TestBoot"),
	infraSuite("./cmd/aiops", "TestBootsTheShippedDevProfile"),
	infraSuite("./test/connector", "TestTheDefaultPackOnDSN", "TestTheReferencePackIsGreenOnDSN", "TestContribReplayRequiresTheReleaseSignatureOnDSN", "TestAPackOfEveryRowOnDSN", "TestAPackOfLargeAnswersOnDSN", "TestWhatTheScenarioCatchesOnDSN", "TestTheContribPacksReplayOnDSN"),
	infraSuite("./test/index", "TestTheIndexReplaysAReleaseSignedContribPackOnDSN"),
	infraSuite("./lab/app", "TestTheShopSellsOnDSN", "TestTheSwitchesOnDSN", "TestTheArchiveOnDSN", "TestAWrongSettingEndsTheShopOnDSN"),
	infraSuite("./lab/run/live", "TestALiveReadingOnDSN"),
	infraSuite("./test/contrib", "TestSelfHostFullBootsAlikeOnBothImagesOnDSN", "TestARowKeepsItsObjectInTheDirectoryOnDSN"),
	{cmd: noDSN + "go test -race -count=1 -timeout 30m -v -run ^(TestSmokeWithNoDSNUsesTheEngine)$ " + smokeboot, names: []string{"TestSmokeWithNoDSNUsesTheEngine"}},
	{cmd: noDSN + "go test -race -count=1 -timeout 30m -v -run ^(TestEventsOutboxDatabaseCrashOnEmbedded)$ " + smokeboot, names: []string{"TestEventsOutboxDatabaseCrashOnEmbedded"}},
	{cmd: noDSN + "go test -race -count=1 -timeout 30m -v -run ^(TestBootsTheShippedDevProfile)$ ./cmd/aiops", names: []string{"TestBootsTheShippedDevProfile"}},
	{cmd: noDSN + "go test -race -count=1 -timeout 30m -v -run ^TestPluginCheckOnEveryPlugin$/^plugins$/^durable$ ./cmd/aiopsctl", names: []string{"TestPluginCheckOnEveryPlugin/plugins/durable"}},
	infraSuite("./cmd/aiopsctl", "TestBootOfEachPluginsRow"),
	infraSuite("./test/independence", "TestTheReleaseBootsWithoutEachUpstreamBundleOnDSN", "TestThePythonToolPassesItsSuite", "TestAPythonToolIsARemotePluginOnDSN", "TestAHarnessIsSwappedLiveAndBackOnDSN"),
	{cmd: "go test -race -count=1 -timeout 30m -v -run ^TestPluginCheckOnEveryPlugin$/^plugins$/^(durable|sql-postgres|sql-platform|tenant-handle|kek-local-file|secrets|limiter|blob-s3)$ ./cmd/aiopsctl", names: []string{
		"TestPluginCheckOnEveryPlugin/plugins/durable", "TestPluginCheckOnEveryPlugin/plugins/sql-postgres", "TestPluginCheckOnEveryPlugin/plugins/sql-platform", "TestPluginCheckOnEveryPlugin/plugins/tenant-handle",
		"TestPluginCheckOnEveryPlugin/plugins/kek-local-file", "TestPluginCheckOnEveryPlugin/plugins/secrets", "TestPluginCheckOnEveryPlugin/plugins/limiter", "TestPluginCheckOnEveryPlugin/plugins/blob-s3",
	}},
	{cmd: "MATRIX_STEP=S3 go test -race -count=1 -timeout 30m -v -run ^(TestFailureMatrix|TestKernelDBOutage|TestGiveUpOnARealProvider)$ ./test/failure-matrix", names: []string{"TestFailureMatrix", "TestKernelDBOutage", "TestGiveUpOnARealProvider"}},
}

// infraRun runs argv at the root of the repository with a go that answers each listed case
// with its PASS lines, but for the case broken: that one leaves out one PASS line of the
// test drop, prints extra, and ends with the status code. That go starts and removes test
// stores by name alone. infraRun returns what was asked of it, start and clean for the
// stores and the command line for the rest, the output, and whether argv passed.
func infraRun(t testing.TB, env []string, broken int, drop, extra string, code int, argv ...string) ([]string, string, bool) {
	t.Helper()
	return runInfraCases(t, infraSuites, env, broken, drop, extra, code, argv...)
}

func runInfraCases(t testing.TB, cases []infraCase, env []string, broken int, drop, extra string, code int, argv ...string) ([]string, string, bool) {
	t.Helper()
	dir, err := os.MkdirTemp("", "infra")
	if err != nil {
		t.Error(err)
		return nil, "", false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var b strings.Builder
	b.WriteString(`#!/bin/sh
cmd="${MATRIX_STEP:+MATRIX_STEP=$MATRIX_STEP }${AIOPS_TEST_EMBEDDED:+AIOPS_TEST_DSN=$AIOPS_TEST_DSN AIOPS_TEST_EMBEDDED=$AIOPS_TEST_EMBEDDED }go $*"
case $cmd in
"go run ./tools/teststores "*" -clean") cmd=clean ;;
"go run ./tools/teststores "*) cmd="start${AIOPS_TEST_POSTGRES:+-$AIOPS_TEST_POSTGRES}"; echo AIOPS_TEST_DSN=d; echo AIOPS_TEST_S3=s ;;
esac
echo "$cmd" >> "$INFRA_LOG"
case $cmd in
start|start-*|clean) exit 0 ;;
`)
	for i, c := range cases {
		var out strings.Builder
		for _, n := range c.names {
			for p := range max(c.passes, 1) {
				if i != broken || n != drop || p > 0 {
					fmt.Fprintf(&out, "--- PASS: %s (0.00s)\n", n)
				}
			}
		}
		status := 0
		if i == broken {
			out.WriteString(extra)
			status = code
		}
		fmt.Fprintf(&b, "'%s') printf '%%s' '%s'; exit %d ;;\n", c.cmd, out.String(), status)
	}
	b.WriteString("esac\necho 'not a listed case'; exit 1\n")
	log, pyenv := filepath.Join(dir, "log"), filepath.Join(dir, "pyenv")
	// No child of a run beside this one may hold the program open for writing (ETXTBSY).
	for path, body := range map[string]string{filepath.Join(dir, "go"): b.String(), pyenv: ""} {
		syscall.ForkLock.RLock()
		err := os.WriteFile(path, []byte(body), 0o755)
		syscall.ForkLock.RUnlock()
		if err != nil {
			t.Error(err)
			return nil, "", false
		}
	}
	if argv[0] == "make" {
		argv = append([]string{"make", "-k", "-o", "python-env", "PYENV=" + pyenv, "RUNTIME_DIR=" + dir}, argv[1:]...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = "../.."
	cmd.Env = append([]string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir, "INFRA_LOG=" + log}, env...)
	out, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(log)
	return strings.FieldsFunc(string(calls), func(r rune) bool { return r == '\n' }), string(out), err == nil
}

// infraParts returns the parts of the makefile, in its order.
func infraParts(t testing.TB) []string {
	t.Helper()
	b, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^INFRA_SUITES := (.+)$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("the Makefile names no INFRA_SUITES")
	}
	return strings.Fields(string(m[1]))
}

const infraScript = "scripts/ci/infra-suites.sh"

var givenStores = []string{"AIOPS_TEST_DSN=postgres://given", "AIOPS_TEST_S3=http://given"}

// The parts of make infra-suites run the full list, each case once, and so does the whole.
// Each part requires the PASS line of every test it runs, refuses a skip and a failing go
// test, and needs both stores. The matrix of the CI job names each part.
func TestInfraSuitesPartsAreTheFullList(t *testing.T) {
	var full []string
	index := map[string]int{}
	for i, c := range infraSuites {
		full, index[c.cmd] = append(full, c.cmd), i
	}
	slices.Sort(full)
	parts := infraParts(t)
	var union []string
	partOf := map[int]string{}
	for _, part := range parts {
		calls, out, ok := infraRun(t, givenStores, -1, "", "", 0, infraScript, part)
		if !ok || len(calls) == 0 {
			t.Errorf("%s fails where every case passes:\n%s", part, out)
		}
		for _, c := range calls {
			if i, ok := index[c]; ok {
				partOf[i] = part
			}
		}
		union = append(union, calls...)
	}
	slices.Sort(union)
	if !slices.Equal(union, full) {
		t.Fatalf("the parts run\n%s\nwant each of the full list once\n%s", strings.Join(union, "\n"), strings.Join(full, "\n"))
	}
	whole, out, ok := infraRun(t, givenStores, -1, "", "", 0, infraScript, "infra-suites")
	slices.Sort(whole)
	if !ok || !slices.Equal(whole, full) {
		t.Errorf("infra-suites runs\n%s\nwant the full list\n%s", strings.Join(whole, "\n"), out)
	}

	for _, target := range append([]string{"infra-suites"}, parts...) {
		for i := range givenStores {
			if calls, out, ok := infraRun(t, givenStores[i:i+1], -1, "", "", 0, infraScript, target); ok || len(calls) > 0 {
				t.Errorf("%s runs with %s alone:\n%s", target, givenStores[i], out)
			}
		}
	}
	if _, _, ok := infraRun(t, givenStores, -1, "", "", 0, infraScript, "infra-suites-0"); ok {
		t.Error("a part that does not exist passes")
	}

	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	fails := func(i int, drop, extra string, code int) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			calls, out, ok := infraRun(t, givenStores, i, drop, extra, code, infraScript, partOf[i])
			if ok {
				t.Errorf("%s passes where %q has no PASS line of %q, prints %q and exits %d", partOf[i], infraSuites[i].cmd, drop, extra, code)
			}
			if drop != "" && !strings.Contains(out, drop+" did not pass") {
				t.Errorf("%s does not say that %s did not pass:\n%s", partOf[i], drop, out)
			}
			if !slices.Contains(calls, infraSuites[i].cmd) {
				t.Errorf("%s did not run %q", partOf[i], infraSuites[i].cmd)
			}
		})
	}
	for i, c := range infraSuites {
		fails(i, "", "", 1)
		fails(i, "", "    --- SKIP: TestX/case (0.00s)\n", 0)
		for _, n := range c.names {
			fails(i, n, "", 0)
		}
	}
	wg.Wait()

	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := jobBlock(t, string(b), "infra-suites")
	var numbers []string
	for _, p := range parts {
		numbers = append(numbers, strings.TrimPrefix(p, "infra-suites-"))
	}
	for _, want := range []string{
		"      fail-fast: false\n",
		"        part: [" + strings.Join(numbers, ", ") + "]\n",
		"        run: make infra-suites-${{ matrix.part }}\n",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("the job infra-suites lacks %q:\n%s", want, job)
		}
	}
}

// Every target of the infra suites starts the stores for itself and removes them at its
// end, where its cases pass and where one fails, so parts that one make runs after each
// other each find live stores; and a case that fails fails its own target alone.
func TestInfraSuitesTargetsOwnTheirStores(t *testing.T) {
	targets := append([]string{"infra-suites"}, infraParts(t)...)
	for _, code := range []int{0, 1} {
		calls, out, ok := infraRun(t, nil, 0, "", "", code, append([]string{"make"}, targets...)...)
		if ok != (code == 0) {
			t.Errorf("with a case that exits %d make passes: %v\n%s", code, ok, out)
		}
		var cases int
		for _, target := range targets {
			end := slices.Index(calls, "clean")
			if end < 2 || calls[0] != "start" || slices.Contains(calls[1:end], "start") {
				t.Fatalf("%s does not start the stores, run its cases and remove the stores; left are %q\n%s", target, calls, out)
			}
			cases, calls = cases+end-1, calls[end+1:]
		}
		if len(calls) > 0 || cases != 2*len(infraSuites) {
			t.Errorf("the targets ran %d cases, want the full list of %d twice, and then %q", cases, len(infraSuites), calls)
		}
		for _, target := range targets {
			failed := strings.Contains(out, ": "+target+"] Error")
			if want := code != 0 && (target == "infra-suites" || target == targets[1]); failed != want {
				t.Errorf("with a case of %s that exits %d, %s fails: %v\n%s", targets[1], code, target, failed, out)
			}
		}
	}
}

func TestPostgres18ChecksTheServerBeforeSelectedInfraSuites(t *testing.T) {
	const probe = "TestPostgresServerHasTheRequestedMajor"
	const bootstrap = "TestBootstrapFileOnDSN"
	cases := []infraCase{
		infraSuite(smokeboot, probe),
		infraSuite(smokeboot,
			"TestBootstrapOnDSN", bootstrap, "TestBootstrapTwoDBConnectIsolationOnDSN", "TestBootstrapRoleSwitchingOnDSN", "TestTwoSitesShareOneServerOnDSN",
			"TestSQLPostgresOnDSN", "TestSQLPlatformOnDSN", "TestPlatformLoginCannotEnterAnotherRole", "TestSQLDriverWaitsForRolesAndNamespacesOnDSN",
			"TestDurableOnDSN", "TestDurableSuiteOnDSN", "TestStaticMigratorOnDSN", "TestOldBinaryRunsOnNewerSchemaOnDSN",
			"TestDurableLeaderLockOnDSN", "TestStandbyTakesOverOnDSN", "TestLeaderRecoversAfterSessionLossOnDSN", "TestDurablePurgeOnDSN",
			"TestJobsQueueSuiteOnDSN", "TestJobsQueueSchemaOnDSN", "TestJobsQueueReplicaOnDSN",
			"TestKVPostgresOnDSN", "TestKVPostgresSuiteOnDSN",
			"TestEventsOutboxOnDSN", "TestEventsOutboxSuiteOnDSN", "TestEventsOutboxTwoProcessesOnDSN",
			"TestFirstBootCreatesDefaultOnce"),
		infraSuite("./plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/jobs-queue ./plugins/events-outbox", "TestConformance"),
		infraSuite("./plugins/jobs-queue/internal/core", "TestAJobRingsAtItsCommitOnDSN"),
		infraSuite("./test/dashboards", "TestEachViewIsOfTheTenantDefaultOnDSN", "TestEachPanelReadsTheViewsOnDSN"),
		infraSuite("./cmd/aiops", "TestBootsTheShippedDevProfile"),
	}
	cases[2].passes = 5
	full := map[string]bool{}
	for _, c := range infraSuites {
		for _, name := range c.names {
			full[name] = true
		}
		if strings.HasPrefix(c.cmd, "go -C sdk/testkit test -race -count=1 -timeout 30m -v -run OnDSN$ ") ||
			strings.HasSuffix(c.cmd, " ./def/sql/v0/driver") {
			cases = append(cases, c)
		}
	}
	want := []string{"start-18"}
	for i, c := range cases {
		for _, name := range c.names {
			if name != probe && !full[name] {
				t.Errorf("%s is not in the full list", name)
			}
		}
		cases[i].cmd = strings.Replace(c.cmd, " -race ", " ", 1)
		want = append(want, cases[i].cmd)
	}
	want = append(want, "clean")
	for _, c := range []struct {
		broken int
		drop   string
		extra  string
		calls  []string
	}{
		{-1, "", "", want},
		{0, probe, "", []string{"start-18", cases[0].cmd, "clean"}},
		{1, bootstrap, "", want},
		{1, "", "    --- SKIP: TestX/case (0.00s)\n", want},
	} {
		calls, out, ok := runInfraCases(t, cases, nil, c.broken, c.drop, c.extra, 0, "make", "postgres-18")
		if ok != (c.broken < 0) || !slices.Equal(calls, c.calls) {
			t.Errorf("postgres-18 with case %d broken ran %q, want %q:\n%s", c.broken, calls, c.calls, out)
		}
	}
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := jobBlock(t, string(b), "postgres-18")
	for _, want := range []string{"      AIOPS_TEST_POSTGRES: \"18\"\n", "      - run: make postgres-18\n"} {
		if !strings.Contains(job, want) {
			t.Errorf("the job postgres-18 lacks %q", want)
		}
	}
}

// The full list has every test of the repository that is named for a store.
func TestInfraSuitesListsEveryStoreTest(t *testing.T) {
	missing := map[string]string{}
	name := regexp.MustCompile(`(?m)^func (Test\w*On(?:DSN|S3))\(`)
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != "../.." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
			return fs.SkipDir
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		for _, m := range name.FindAllSubmatch(b, -1) {
			missing[string(m[1])] = p
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) == 0 {
		t.Fatal("the walk found no test named for a store")
	}
	for _, c := range infraSuites {
		for _, n := range c.names {
			delete(missing, n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(missing)) {
		t.Errorf("no case of make infra-suites requires %s of %s", n, missing[n])
	}
}

// A target that starts the stores for itself removes them when it ends, and those that a step of the job gave to
// it too: the next such target then finds a database that is gone. So a job that makes several of them hands none on.
func TestNoJobHandsStoresToTwoTargetsThatRemoveThem(t *testing.T) {
	mk, err := os.ReadFile("../../Makefile")
	ci, err2 := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	var remove []string
	for _, m := range regexp.MustCompile(`(?m)^([a-z0-9][a-z0-9 -]*):`).FindAllSubmatch(mk, -1) {
		if body := targetBody(t, string(mk), string(m[1])); strings.Contains(body, "trap") && strings.Contains(body, "test-stores-clean") {
			remove = append(remove, strings.Fields(string(m[1]))...)
		}
	}
	if !slices.Contains(remove, "s8a-exit-host") || !slices.Contains(remove, "s5-exit") {
		t.Fatalf("the targets that remove the stores are %q", remove)
	}
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z0-9-]+):$`).FindAllStringSubmatch(string(ci[strings.Index(string(ci), "\njobs:"):]), -1) {
		job := jobBlock(t, string(ci), m[1])
		var made []string
		for _, c := range regexp.MustCompile(`(?m)^[^#\n]*\bmake ([a-z0-9-]+)`).FindAllStringSubmatch(job, -1) {
			if slices.Contains(remove, c[1]) {
				made = append(made, c[1])
			}
		}
		if len(made) > 1 && strings.Contains(job, "stores.env") {
			t.Errorf("the job %s hands stores to %q, of which the first one removes them", m[1], made)
		}
	}
}

// Each target of the release test starts the stores for itself and removes them when it ends, and stores that a step
// of the job gave to it go with the first one: the next leg then finds a database that is gone. So a job that
// makes several of them hands none on.
func TestTheLegsStartTheirOwnStores(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := jobBlock(t, string(b), "legs-b-to-f")
	if strings.Contains(job, "stores.env") {
		t.Error("the job legs-b-to-f hands stores to its legs, of which the first one removes them")
	}
	if last := stepBlocks(job); !strings.Contains(last[len(last)-1], "if: always()") || !strings.Contains(last[len(last)-1], "make test-stores-clean") {
		t.Errorf("the last step of legs-b-to-f is no make test-stores-clean that always runs:\n%s", last[len(last)-1])
	}
}
