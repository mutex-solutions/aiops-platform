// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// jobBlock returns the lines of the named job of the workflow.
func jobBlock(t *testing.T, ci, job string) string {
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
func targetBody(t *testing.T, mk, target string) string {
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

// ADR-064 decision 55: the CI jobs test, builder, builder-image, s1-suites, infra-suites,
// remote-runtime, systemd-units and the exits of S2a and S2b start the test stores through
// make test-stores after make container-runtime where the job runs it, append stores.env to
// $GITHUB_ENV, and end with an always-run make test-stores-clean step. None adds a service
// container or --skip.
func TestCITestStoresWiring(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci := string(b)
	for _, name := range []string{"test", "builder", "builder-image", "s1-suites", "remote-runtime", "systemd-units", "infra-suites",
		"s2a-exit", "s2a-exit-local", "s2b-exit"} {
		job := jobBlock(t, ci, name)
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
}

// ADR-064 decision 55: the Makefile mirrors the store wiring, and the targets that run
// the suites source stores.env so the image-path smoke and verify receive the DSN.
func TestMakefileTestStoresWiring(t *testing.T) {
	b, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	mk := string(b)
	for _, target := range []string{"test-stores", "test-stores-clean", "check", "infra-suites"} {
		body := targetBody(t, mk, target)
		if !strings.Contains(body, "tools/teststores") && target != "check" && target != "infra-suites" {
			t.Errorf("Makefile target %s does not call tools/teststores:\n%s", target, body)
		}
	}
	for _, target := range []string{"check", "infra-suites"} {
		body := targetBody(t, mk, target)
		if !strings.Contains(body, "$(TEST_STORES_ENV)") || !strings.Contains(body, "test-stores-clean") || !strings.Contains(body, "trap") {
			t.Errorf("Makefile target %s does not source stores.env and trap cleanup:\n%s", target, body)
		}
	}
	for _, target := range []string{"builder", "builder-image", "s1-suites", "remote-runtime", "systemd-units", "s2a-exit", "s2b-exit"} {
		body := targetBody(t, mk, target)
		if !strings.Contains(body, "$(TEST_STORES_ENV)") {
			t.Errorf("Makefile target %s sources no stores.env for the DSN:\n%s", target, body)
		}
	}
	if strings.Contains(mk, "--skip") {
		t.Error("Makefile passes --skip")
	}
}

func TestInfraSuitesRequiresTheLiveSwapsOfTheTestDistribution(t *testing.T) {
	b, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	body := targetBody(t, string(b), "infra-suites")
	for _, name := range []string{"TestDurableReloadOnDSN", "TestRemoteDurableOnDSN", "TestKVSwapThatRestartsItsDatabaseOnDSN", "TestKVSwapOnDSN", "TestEventsSwapOnDSN", "TestEnableEventsPollLiveOnDSN"} {
		if !strings.Contains(body, "go test -race -count=1 -v -run '^"+name+"$$' ./test/dist") ||
			!strings.Contains(body, "grep -q -- '--- PASS: "+name+" ' || ok=0") {
			t.Errorf("infra-suites must run %s and require its PASS line", name)
		}
	}
}

func TestInfraSuitesRequiresSQLFakeAndPython(t *testing.T) {
	b, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	mk := string(b)
	body := targetBody(t, mk, "infra-suites")
	if !regexp.MustCompile(`(?m)^infra-suites:.*\bpython-env\b`).MatchString(mk) || !strings.Contains(body, ". $(PYENV)") {
		t.Error("infra-suites must load the pinned interpreter before booting Python rows")
	}
	for _, name := range []string{"TestTwoInstancesOnOneServerOnDSN", "TestFourKeysOnDSN", "TestConformanceOnDSN", "TestTypedOperationsOnDSN", "TestProvisionThroughAMigratorOnDSN"} {
		if !strings.Contains(body, "grep -q -- '--- PASS: "+name+" ' || ok=0") {
			t.Errorf("infra-suites does not require a pass of %s", name)
		}
	}
}

// ADR-064 decision 55: make infra-suites runs the S3 group-1 store-backed suites that
// exist on the test store, requires AIOPS_TEST_DSN, and fails on a skip, a failing go
// test or a missing PASS line; it keeps the container and teststores cases. The CI job
// invokes the target with no service container and no skip flag.
func TestInfraSuitesGroup1StoreCases(t *testing.T) {
	b, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	mk, body := string(b), targetBody(t, string(b), "infra-suites")
	for _, want := range []string{
		"cd sdk/testkit && go test -race -count=1 -v ./sqlfake",
		"--- PASS: TestOpenOnDSN ",
		"--- PASS: TestProvisionSchemaOnDSN ",
		"go test -race -count=1 -v -run '^TestBootstrap(OnDSN|TwoDBConnectIsolationOnDSN|RoleSwitchingOnDSN)$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestBootstrapOnDSN ",
		"--- PASS: TestBootstrapTwoDBConnectIsolationOnDSN ",
		"--- PASS: TestBootstrapRoleSwitchingOnDSN ",
		"go test -race -count=1 -v -run '^Test(SQLPlatform|LeaseDoneClosesOnSessionLoss|ReleasedLeaseFreesTheLock)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestSQLPlatformOnDSN ",
		"--- PASS: TestLeaseDoneClosesOnSessionLossOnDSN ",
		"--- PASS: TestReleasedLeaseFreesTheLockOnDSN ",
		// The suites of sql, kv, limiter, jobs, events and secrets on their real providers, in the tests of those.
		"go test -race -count=1 -v -run '^TestConformance$$' ./plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/limiter ./plugins/jobs-queue ./plugins/events-outbox ./test/dist/plugins/events-poll ./plugins/secrets",
		"grep -c -- '^--- PASS: TestConformance ')\" -eq 8 ] || ok=0",
		// The suite of blob on the object test store.
		"go test -race -count=1 -v -run '^TestConformance$$' ./plugins/blob-s3 2>&1",
		"grep -q -- '^--- PASS: TestConformance ' || ok=0",
		"go test -race -count=1 -v -run '^Test(Durable(OnDSN|LeaderLockOnDSN)|StaticMigratorOnDSN|IdleLeaderLosesLockOnDSN|KVPostgresOnDSN|KVPostgresSuiteOnDSN|LimiterSuiteOnDSN|LimiterOnDSN|SecretsSuiteOnDSN|SecretsOnDSN)$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestDurableOnDSN ",
		"--- PASS: TestDurableLeaderLockOnDSN ",
		"--- PASS: TestStaticMigratorOnDSN ",
		"--- PASS: TestIdleLeaderLosesLockOnDSN ",
		"--- PASS: TestKVPostgresOnDSN ",
		"--- PASS: TestKVPostgresSuiteOnDSN ",
		"--- PASS: TestLimiterSuiteOnDSN ",
		"--- PASS: TestLimiterOnDSN ",
		"--- PASS: TestSecretsSuiteOnDSN ",
		"--- PASS: TestSecretsOnDSN ",
		"go test -race -count=1 -v -run '^Test(JobsQueue(Suite|Schema|Replica|StopKeepsWork|Retention|Bucket|TenantColumn|RunsAConsumer|UniqueUnderLoad|UnloadsInAnOutage|IdleKind|OldJobIsNotHeldBack|Rescue)|StatefulTx)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestJobsQueueSuiteOnDSN ",
		"--- PASS: TestJobsQueueSchemaOnDSN ",
		"--- PASS: TestJobsQueueReplicaOnDSN ",
		"--- PASS: TestJobsQueueStopKeepsWorkOnDSN ",
		"--- PASS: TestJobsQueueRetentionOnDSN ",
		"--- PASS: TestJobsQueueBucketOnDSN ",
		"--- PASS: TestJobsQueueTenantColumnOnDSN ",
		"--- PASS: TestJobsQueueRunsAConsumerOnDSN ", "--- PASS: TestJobsQueueUniqueUnderLoadOnDSN ", "--- PASS: TestJobsQueueUnloadsInAnOutageOnDSN ", "--- PASS: TestJobsQueueIdleKindOnDSN ", "--- PASS: TestJobsQueueOldJobIsNotHeldBackOnDSN ", "--- PASS: TestJobsQueueRescueOnDSN ",
		"--- PASS: TestStatefulTxOnDSN ",
		"go test -race -count=1 -v -run '^TestEventsOutbox(Suite|RegistersAgain|KeepsUp|Restarts|TwoProcesses|)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestEventsOutboxSuiteOnDSN ",
		"--- PASS: TestEventsOutboxOnDSN ",
		"--- PASS: TestEventsOutboxRegistersAgainOnDSN ",
		"--- PASS: TestEventsOutboxKeepsUpOnDSN ",
		"--- PASS: TestEventsOutboxRestartsOnDSN ",
		"--- PASS: TestEventsOutboxTwoProcessesOnDSN ",
		"go test -race -count=1 -v -run '^TestPassOnDSN$$' ./plugins/events-outbox/internal/core",
		"--- PASS: TestPassOnDSN ",
		"go test -race -count=1 -v -run '^TestRelayOnDSN$$' ./test/dist/plugins/events-poll",
		"--- PASS: TestRelayOnDSN ",
		"go test -race -count=1 -v -run '^Test(MigratorSchemaKeepsItsOwnRights|OldBinaryRunsOnNewerSchema|ParticipantWithoutSchemaGetsItsRole|BadModuleDoesNotStopTheOthers|MigrationCannotCommit|RegistryKeepsNamespaces|PluginThatLeavesTheDriverAppliesItsNextVersion)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestMigratorSchemaKeepsItsOwnRightsOnDSN ",
		"--- PASS: TestOldBinaryRunsOnNewerSchemaOnDSN ",
		"--- PASS: TestParticipantWithoutSchemaGetsItsRoleOnDSN ",
		"--- PASS: TestBadModuleDoesNotStopTheOthersOnDSN ",
		"--- PASS: TestMigrationCannotCommitOnDSN ",
		"--- PASS: TestRegistryKeepsNamespacesOnDSN ",
		"--- PASS: TestPluginThatLeavesTheDriverAppliesItsNextVersionOnDSN ",
		"go test -race -count=1 -v -run '^Test(StandbyIsActiveAndWithholdsDurable|StandbyTakesOver|LeaderRecoversAfterSessionLoss|ExpansionRetriesAfterAnOutage|RefusedRowIsNotTriedAgain|DetachIsTriedAgainAfterAnOutage|RestoredCandidateLosesItsRoles|RowMountedDuringTheFirstTerm|RestoredCandidateOfALostTerm|LeaderRefusesACatalogWithoutItsColumn|SlowRowTakesNoTimeOfTheOthers|RowThatNeverEndsHoldsUpNothing|OperationWaitsOnceForSlowRows|DurableSuite)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestStandbyIsActiveAndWithholdsDurableOnDSN ",
		"--- PASS: TestStandbyTakesOverOnDSN ",
		"--- PASS: TestLeaderRecoversAfterSessionLossOnDSN ",
		"--- PASS: TestExpansionRetriesAfterAnOutageOnDSN ",
		"--- PASS: TestRefusedRowIsNotTriedAgainOnDSN ",
		"--- PASS: TestDetachIsTriedAgainAfterAnOutageOnDSN ",
		"--- PASS: TestRestoredCandidateLosesItsRolesOnDSN ",
		"--- PASS: TestDurableSuiteOnDSN ", "--- PASS: TestRowMountedDuringTheFirstTermOnDSN ", "--- PASS: TestRestoredCandidateOfALostTermOnDSN ", "--- PASS: TestLeaderRefusesACatalogWithoutItsColumnOnDSN ", "--- PASS: TestSlowRowTakesNoTimeOfTheOthersOnDSN ", "--- PASS: TestRowThatNeverEndsHoldsUpNothingOnDSN ", "--- PASS: TestOperationWaitsOnceForSlowRowsOnDSN ",
		"go test -race -count=1 -v -run '^Test(DurablePurge|InterruptedPurge|RegistryFollowsTheVersionTable|PurgeAfterRestartNamesTheMissingKind|PurgeKeepsTheSchemaOfAnotherTenant|PurgeForAnUnknownTenantDropsNothing|PurgeOfAProviderKeepsTheSharedOutbox|PurgeEndsWithItsContext)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestDurablePurgeOnDSN ",
		"--- PASS: TestInterruptedPurgeOnDSN ",
		"--- PASS: TestRegistryFollowsTheVersionTableOnDSN ",
		"--- PASS: TestPurgeAfterRestartNamesTheMissingKindOnDSN ",
		"--- PASS: TestPurgeKeepsTheSchemaOfAnotherTenantOnDSN ",
		"--- PASS: TestPurgeOfAProviderKeepsTheSharedOutboxOnDSN ",
		"--- PASS: TestPurgeEndsWithItsContextOnDSN ", "--- PASS: TestPurgeForAnUnknownTenantDropsNothingOnDSN ",
		"go test -race -count=1 -v -run '^Test(RemoveDetachesDisableKeeps|StandbyBootsAndServes|RefusedMigrationIsNamedToTheOperator|SlowMigrationDoesNotStopBoot|DurableRemountedInAnOutage|ReloadWithAWrongDSNIsRolledBack|SecretRefBehindTheLeaderNamesTheCycle)OnDSN$$' ./test/dist",
		"--- PASS: TestRemoveDetachesDisableKeepsOnDSN ",
		"--- PASS: TestStandbyBootsAndServesOnDSN ",
		"--- PASS: TestRefusedMigrationIsNamedToTheOperatorOnDSN ", "--- PASS: TestSlowMigrationDoesNotStopBootOnDSN ", "--- PASS: TestDurableRemountedInAnOutageOnDSN ", "--- PASS: TestReloadWithAWrongDSNIsRolledBackOnDSN ", "--- PASS: TestSecretRefBehindTheLeaderNamesTheCycleOnDSN ",
		"go test -race -count=1 -v -run '^TestOutbox(NamespaceOnDSN|SQL(OnDSN|PassesTheSuiteOnDSN|RelayRegistersAgainOnDSN))$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestOutboxNamespaceOnDSN ",
		"--- PASS: TestOutboxSQLOnDSN ",
		"--- PASS: TestOutboxSQLRelayRegistersAgainOnDSN ",
		"--- PASS: TestOutboxSQLPassesTheSuiteOnDSN ",
		"go test -race -count=1 -v -run '^TestSQLPostgresOnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestSQLPostgresOnDSN ",
		"go test -race -count=1 -v -run '^Test(AsRestoresTheCallersRole|AsRestoresAfterErrorAndPanic|UnloadWaitsForAnAdmittedCommit|CommitRefusedAfterUnload|MaintainTakesNoCallerLease|ListenLeavesNoSessionState|UpsertKeepsTwoTenantsApart|SameTableNameInTwoSchemas|Arbitration|DrainedAnswersAfterUnload)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestAsRestoresTheCallersRoleOnDSN ",
		"--- PASS: TestAsRestoresAfterErrorAndPanicOnDSN ",
		"--- PASS: TestUnloadWaitsForAnAdmittedCommitOnDSN ",
		"--- PASS: TestCommitRefusedAfterUnloadOnDSN ",
		"--- PASS: TestMaintainTakesNoCallerLeaseOnDSN ",
		"--- PASS: TestListenLeavesNoSessionStateOnDSN ",
		"--- PASS: TestUpsertKeepsTwoTenantsApartOnDSN ",
		"--- PASS: TestSameTableNameInTwoSchemasOnDSN ",
		"--- PASS: TestArbitrationOnDSN ",
		"--- PASS: TestDrainedAnswersAfterUnloadOnDSN ",
		"cd sdk && go test -race -count=1 -v -run '^Test(CheckCatalogRefusesMissingTableAndColumn|UpsertWithoutTenantIndexRefused)OnDSN$$' ./def/sql/v0/driver",
		"--- PASS: TestCheckCatalogRefusesMissingTableAndColumnOnDSN ",
		"--- PASS: TestUpsertWithoutTenantIndexRefusedOnDSN ",
		"go test -race -count=1 -v -run '^TestRolePoolIsResetOnSchemaNotice$$' ./plugins/sql-postgres",
		"--- PASS: TestRolePoolIsResetOnSchemaNotice ",
		"go test -race -count=1 -v -run '^Test(SQLDriverWaitsForRolesAndNamespaces|ParticipantWithoutSchemaReachesNoTableByName|CatalogOfTheBinaryIsChecked|FullPoolHoldsUpNoCheck|NoTenantReachesNoRow|MigrationEndsWithItsConsumer)OnDSN$$' ./cmd/aiopsctl/smokeboot",
		"--- PASS: TestSQLDriverWaitsForRolesAndNamespacesOnDSN ",
		"--- PASS: TestParticipantWithoutSchemaReachesNoTableByNameOnDSN ",
		"--- PASS: TestCatalogOfTheBinaryIsCheckedOnDSN ",
		"--- PASS: TestFullPoolHoldsUpNoCheckOnDSN ",
		"--- PASS: TestNoTenantReachesNoRowOnDSN ",
		"--- PASS: TestMigrationEndsWithItsConsumerOnDSN ",
		"MATRIX_STEP=S3 go test -race -count=1 -v -run '^Test(FailureMatrix|KernelDBOutage)$$' ./test/failure-matrix",
		"--- PASS: TestKernelDBOutage ",
		"go test -race -count=1 -v -run '^TestBoot$$' ./internal/authoring",
		"go test -race -count=1 -v -run '^TestBootsTheShippedDevProfile$$' ./cmd/aiops",
		"go test -race -count=1 -v -run '^TestBootOfEachPluginsRow$$' ./cmd/aiopsctl",
		"go test -race -count=1 -v -run '^TestPluginCheckOnEveryPlugin$$/^plugins$$/^(durable|sql-postgres|sql-platform|tenant-handle)$$' ./cmd/aiopsctl",
		"go test -count=1 ./internal/container ./tools/teststores",
		"go test -count=1 -v -run '^TestObjectStoreAnswersOnS3$$' ./tools/teststores",
		"--- PASS: TestObjectStoreAnswersOnS3 ",
		"if [ -z \"$$AIOPS_TEST_DSN\" ]",
		"if [ -z \"$$AIOPS_TEST_S3\" ]",
		"'--- SKIP'",
		"exit $$s",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Makefile target infra-suites lacks %q:\n%s", want, body)
		}
	}
	skipFlag := regexp.MustCompile(`(^|\s)-{1,2}skip(=|\s|$)`)
	if skipFlag.MatchString(body) {
		t.Errorf("Makefile target infra-suites passes a skip flag:\n%s", body)
	}
	if strings.Contains(mk, "--skip") {
		t.Error("Makefile passes --skip")
	}

	ciFile, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := jobBlock(t, string(ciFile), "infra-suites")
	if !strings.Contains(job, "run: make infra-suites") {
		t.Errorf("infra-suites job does not run make infra-suites:\n%s", job)
	}
	if strings.Contains(job, "services:") {
		t.Errorf("infra-suites job adds a service container:\n%s", job)
	}
	if skipFlag.MatchString(job) {
		t.Errorf("infra-suites job passes a skip flag:\n%s", job)
	}
}
