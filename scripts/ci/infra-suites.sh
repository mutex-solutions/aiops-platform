#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# The store-backed suites of S3 (ADR-064 decision 55), which make infra-suites and its
# parts run with the stores up: infra-suites.sh infra-suites | infra-suites-1 to -4.
# Every case runs, also after one that fails. A case fails its part when go test fails,
# when a test skips, or when a test that it names leaves no PASS line of its own. The
# parts need nothing of each other and take about the same time, some three minutes of
# tests each. A new case goes into the shortest part, and into infraSuites of
# tools/kernelcheck/cistores_test.go, the full list that the parts must add up to.
set -uo pipefail

part=${1:-}
for v in AIOPS_TEST_DSN AIOPS_TEST_S3; do
	[ -n "${!v:-}" ] || { echo "$part: $v is unset; the store-backed suites need the test stores" >&2; exit 1; }
done
failed=0

# needs 'TEST...' COMMAND...: run COMMAND and require one PASS line of each TEST, or as
# many as $passes says.
needs() {
	local names=$1 name out ok=1
	shift
	out=$("$@" 2>&1) || ok=0
	printf '%s\n' "$out"
	case $out in *'--- SKIP'*) ok=0 ;; esac
	for name in $names; do
		[ "$(grep -cF -e "--- PASS: $name " <<<"$out")" -eq "${passes:-1}" ] || { echo "$part: $name did not pass"; ok=0; }
	done
	[ $ok -eq 1 ] || { echo "$part: failed: $*"; failed=1; }
}

# suite 'PACKAGE...' TEST...: run these tests of the packages and no other. With $module
# the packages are of the module in that directory.
suite() {
	local packages=$1
	shift
	# shellcheck disable=SC2086 # a list
	needs "$*" go ${module:+-C "$module"} test -race -count=1 -v -run "^($(IFS='|' && echo "$*"))\$" $packages
}

# restart_short PROVIDER: one short cycle of the restart case, the command of the full run
# (ADR-064 decision 40). It is no acceptance, and its report says so. Each takes about two
# minutes, most of it the wait until the clients of HTTP close what they have at rest, so
# the two are in two parts.
restart_short() {
	needs "TestRestartShort/$1" go test -race -count=1 -v -run "^TestRestartShort\$/^$1\$" ./test/infra
}

smokeboot=./cmd/aiopsctl/smokeboot

# The stores themselves, the suites of the providers in their own packages, the boot of
# the shipped profiles, the matrix cells of S3, and the residue and purge cases.
part1() {
	needs '' go test -count=1 ./internal/container ./tools/teststores
	needs TestObjectStoreAnswersOnS3 go test -count=1 -v -run '^TestObjectStoreAnswersOnS3$' ./tools/teststores
	needs 'TestOpenOnDSN TestProvisionSchemaOnDSN TestTwoInstancesOnOneServerOnDSN TestFourKeysOnDSN
		TestConformanceOnDSN TestTypedOperationsOnDSN TestProvisionThroughAMigratorOnDSN
		TestAFileReachesTheRowsOfEveryTenantOnDSN TestApplyNamespaceAfterAnEndBetweenStepsOnDSN
		TestNamespaceVersionsAndRightsOnDSN TestGrantNamespaceRunsAgainAfterADeadlockOnDSN
		TestTwoInstancesOfAnEventsProviderOnDSN TestBadMigrationRollsBackOnDSN
		TestForMakesWhatThePluginDeclaresOnDSN TestCloseEndsWhoStillConnectsOnDSN' \
		go -C sdk/testkit test -race -count=1 -v -run 'OnDSN$' ./sqlfake
	# The same cases on the embedded engine, with no DSN.
	AIOPS_TEST_DSN='' AIOPS_TEST_EMBEDDED=1 module=sdk/testkit suite ./sqlfake/... \
		TestOpenOnEmbedded \
		TestConformanceOnEmbedded \
		TestTwoInstancesOnEmbedded \
		TestProvisionSchemaOnDSN \
		TestFourKeysOnDSN \
		TestTypedOperationsOnDSN \
		TestBadMigrationRollsBackOnDSN \
		TestProvisionThroughAMigratorOnDSN \
		TestAFileReachesTheRowsOfEveryTenantOnDSN \
		TestApplyNamespaceAfterAnEndBetweenStepsOnDSN \
		TestNamespaceVersionsAndRightsOnDSN \
		TestGrantNamespaceRunsAgainAfterADeadlockOnDSN \
		TestTwoInstancesOfAnEventsProviderOnDSN \
		TestForMakesWhatThePluginDeclaresOnDSN \
		TestStopLeavesNoProcess \
		TestServerEndsWithItsProcess
	# The suites of sql, kv, limiter, jobs, events and secrets on their real providers.
	passes=8 suite './plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/limiter ./plugins/jobs-queue ./plugins/events-outbox ./test/dist/plugins/events-poll ./plugins/secrets' \
		TestConformance
	suite ./plugins/blob-s3 TestConformance
	# The row of blob-s3 as aiops-base ships it, on the files that a deployment writes.
	suite $smokeboot TestShippedRefsReachTheStoreOnS3
	# How the exit reads the bucket of a site under load.
	suite ./test/internal/exitenv TestObjectsOfABusyBucketOnS3
	suite ./plugins/events-outbox/internal/core TestPassOnDSN TestAttemptGoesOnOnDSN TestAnAttemptThatEndedHoldsUpNoneOnDSN TestAJobThatIsHeldBrieflyHoldsUpNoneOnDSN TestAnUnloadWarnsOfNothingOnDSN TestCallsReadNoBacklogOnDSN
	suite ./test/dist/plugins/events-poll TestRelayOnDSN TestSubscriberLeavesInAnOutageOnDSN
	module=sdk suite ./def/sql/v0/driver \
		TestCheckCatalogRefusesMissingTableAndColumnOnDSN TestUpsertWithoutTenantIndexRefusedOnDSN
	suite ./plugins/sql-postgres TestRolePoolIsResetOnSchemaNotice
	# The T3 boot includes the remote Python example.
	suite ./internal/authoring TestBoot
	suite ./cmd/aiops TestBootsTheShippedDevProfile
	MATRIX_STEP=S3 suite ./test/failure-matrix TestFailureMatrix TestKernelDBOutage TestGiveUpOnARealProvider
	# What a purge leaves of its scope, and of the others, in every store.
	suite ./test/dist \
		TestResidueOnDSN \
		TestPurgeIsolationOnDSN \
		TestDigestCoversConstraintsDefaultsAndTriggersOnDSN \
		TestPurgeRefusedWhileComposed \
		TestPurgeBlocksOnAKind \
		TestPurgeAfterKVSwapOnDSN
	restart_short sql-postgres
}

# The steps with no DSN; sql and jobs, booted; and what a row reads in its own scope: secret:
# references, packs and remote plugins, with what a purge leaves of one.
part2() {
	# A step that needs PostgreSQL runs with no DSN on the embedded engine (ADR-064 decision
	# 55): plugin smoke, the shipped dev, and plugin check with the tests and the suite of a
	# stateful plugin.
	AIOPS_TEST_DSN='' AIOPS_TEST_EMBEDDED=1 suite $smokeboot TestSmokeWithNoDSNUsesTheEngine
	AIOPS_TEST_DSN='' AIOPS_TEST_EMBEDDED=1 suite ./cmd/aiops TestBootsTheShippedDevProfile
	AIOPS_TEST_DSN='' AIOPS_TEST_EMBEDDED=1 needs TestPluginCheckOnEveryPlugin/plugins/durable \
		go test -race -count=1 -v -run '^TestPluginCheckOnEveryPlugin$/^plugins$/^durable$' ./cmd/aiopsctl
	suite $smokeboot \
		TestBootstrapOnDSN \
		TestBootstrapFileOnDSN \
		TestBootstrapTwoDBConnectIsolationOnDSN \
		TestBootstrapRoleSwitchingOnDSN
	suite $smokeboot \
		TestSQLPlatformOnDSN \
		TestLeaseDoneClosesOnSessionLossOnDSN \
		TestReleasedLeaseFreesTheLockOnDSN
	suite $smokeboot \
		TestJobsQueueSuiteOnDSN \
		TestJobsQueueSchemaOnDSN \
		TestJobsQueueReplicaOnDSN \
		TestJobsQueueStopKeepsWorkOnDSN \
		TestJobsQueueRetentionOnDSN \
		TestJobsQueueRetentionKeepsTheRestOnDSN \
		TestJobsQueueBucketOnDSN \
		TestJobsQueueTenantColumnOnDSN \
		TestJobsQueueRunsAConsumerOnDSN \
		TestJobsQueueUniqueUnderLoadOnDSN \
		TestJobsQueueUnloadsInAnOutageOnDSN \
		TestJobsQueueCancelsWithTheCommitOnDSN \
		TestJobsQueueCancelsInOneOrderOnDSN \
		TestJobsQueueIdleKindOnDSN \
		TestJobsQueueOldJobIsNotHeldBackOnDSN \
		TestJobsQueueRescueOnDSN \
		TestJobsQueueWorksOffABacklogOnDSN \
		TestJobsQueueGivesBackTheJobsOfAGoneClientOnDSN \
		TestStatefulTxOnDSN
	suite ./plugins/jobs-queue/internal/core TestARunIsUniqueInItsMinuteOnDSN
	suite $smokeboot TestSQLPostgresOnDSN
	# The command that measures ADR-045, in a rehearsal.
	suite ./test/spike/s3/onetx TestMeasureCommandOnDSN TestProbesSeeAWayOutOnDSN
	suite $smokeboot \
		TestAsRestoresTheCallersRoleOnDSN \
		TestAsRestoresAfterErrorAndPanicOnDSN \
		TestUnloadWaitsForAnAdmittedCommitOnDSN \
		TestCommitRefusedAfterUnloadOnDSN \
		TestMaintainTakesNoCallerLeaseOnDSN \
		TestListenLeavesNoSessionStateOnDSN \
		TestUpsertKeepsTwoTenantsApartOnDSN \
		TestSameTableNameInTwoSchemasOnDSN \
		TestArbitrationOnDSN \
		TestDrainedAnswersAfterUnloadOnDSN \
		TestOneTransactionOnDSN
	suite $smokeboot \
		TestSQLDriverWaitsForRolesAndNamespacesOnDSN \
		TestParticipantWithoutSchemaReachesNoTableByNameOnDSN \
		TestCatalogOfTheBinaryIsCheckedOnDSN \
		TestFullPoolHoldsUpNoCheckOnDSN \
		TestNoTenantReachesNoRowOnDSN \
		TestMigrationEndsWithItsConsumerOnDSN
	suite ./test/dist \
		TestSecretRefResolvesInItsOwnScope \
		TestSecretRefOfAnotherScopeIsRejected \
		TestSecretRefWaitsAtBootAndNeedsNoOtherEvent \
		TestMissingSecretFailsAnOptionalRow \
		TestMissingSecretStopsBootForARequiredRow \
		TestSecretRefWithNoResolverComposed \
		TestSecretRefOfSqlPostgresNamesTheCycle
	suite ./cmd/aiopsctl TestSecretRefInTheCliProfile
	suite $smokeboot TestTwoPacksReadOnlyTheirOwnOnDSN
	# Two remote Go plugins and a Python one, each a process of its own.
	suite ./test/dist TestRemoteCallbacksOnDSN TestResidueRemoteOnDSN
	restart_short http-server
}

# The durable leader, its migrations and purges, kv, limiter, secrets and events, booted.
part3() {
	suite $smokeboot \
		TestDurableOnDSN \
		TestDurableLeaderLockOnDSN \
		TestStaticMigratorOnDSN \
		TestIdleLeaderLosesLockOnDSN \
		TestKVPostgresOnDSN \
		TestKVPostgresSuiteOnDSN \
		TestLimiterSuiteOnDSN \
		TestLimiterOnDSN \
		TestSecretsSuiteOnDSN \
		TestSecretsOnDSN \
		TestSecretsInATransactionOnDSN \
		TestSecretsUnloadsUnderALockOnDSN
	suite $smokeboot \
		TestEventsOutboxSuiteOnDSN \
		TestEventsOutboxOnDSN \
		TestEventsOutboxRegistersAgainOnDSN \
		TestEventsOutboxKeepsUpOnDSN \
		TestEventsOutboxHandsOverOnDSN \
		TestEventsOutboxKeepsUpOnASlowDiskOnDSN \
		TestEventsOutboxRestartsOnDSN \
		TestEventsOutboxTwoProcessesOnDSN \
		TestEventsOutboxGoesOnAfterACleanStopOnDSN \
		TestEventsOutboxLetsASubscriberGoOnDSN \
		TestEventsOutboxLongHandlerOnTwoProcessesOnDSN
	# It ends its server, so it has one of its own.
	AIOPS_TEST_DSN='' AIOPS_TEST_EMBEDDED=1 suite $smokeboot TestEventsOutboxDatabaseCrashOnEmbedded
	suite $smokeboot \
		TestMigratorSchemaKeepsItsOwnRightsOnDSN \
		TestOldBinaryRunsOnNewerSchemaOnDSN \
		TestParticipantWithoutSchemaGetsItsRoleOnDSN \
		TestBadModuleDoesNotStopTheOthersOnDSN \
		TestMigrationCannotCommitOnDSN \
		TestRegistryKeepsNamespacesOnDSN \
		TestPluginThatLeavesTheDriverAppliesItsNextVersionOnDSN
	suite $smokeboot \
		TestStandbyIsActiveAndWithholdsDurableOnDSN \
		TestStandbyTakesOverOnDSN \
		TestLeaderRecoversAfterSessionLossOnDSN \
		TestLeaderReturnsBetweenOperationsOnDSN \
		TestPurgeWhileNobodyLeadsOnDSN \
		TestExpansionRetriesAfterAnOutageOnDSN \
		TestRefusedRowIsNotTriedAgainOnDSN \
		TestDetachIsTriedAgainAfterAnOutageOnDSN \
		TestRestoredCandidateLosesItsRolesOnDSN \
		TestDurableSuiteOnDSN \
		TestRowMountedDuringTheFirstTermOnDSN \
		TestRestoredCandidateOfALostTermOnDSN \
		TestLeaderRefusesACatalogWithoutItsColumnOnDSN \
		TestSlowRowTakesNoTimeOfTheOthersOnDSN \
		TestRowThatNeverEndsHoldsUpNothingOnDSN \
		TestOperationWaitsOnceForSlowRowsOnDSN \
		TestOperationKeepsTheRolesOfItsCandidateOnDSN \
		TestOperationMeetsTheFirstTryOfARowOnDSN
	suite $smokeboot \
		TestDurablePurgeOnDSN \
		TestInterruptedPurgeOnDSN \
		TestPurgeRefusesASchemaThatOthersDependOnOnDSN \
		TestRegistryFollowsTheVersionTableOnDSN \
		TestPurgeAfterRestartNamesTheMissingKindOnDSN \
		TestPurgeKeepsTheSchemaOfAnotherTenantOnDSN \
		TestPurgeOfAProviderKeepsTheSharedOutboxOnDSN \
		TestPurgeEndsWithItsContextOnDSN \
		TestPurgeDoesNotWaitForASlowRowOnDSN \
		TestPurgeForAnUnknownTenantDropsNothingOnDSN
	suite $smokeboot \
		TestOutboxNamespaceOnDSN \
		TestOutboxSQLOnDSN \
		TestOutboxSQLRelayRegistersAgainOnDSN \
		TestOutboxSQLPassesTheSuiteOnDSN
	# Each fault that the restart case can plant fails its bound.
	suite ./test/infra TestRestartFaults
	# The third-party provider of events of the exit on the SDK of this commit, and what the
	# exit holds the events of a swap to (decision 42, X3 and X4).
	suite ./test/infra TestEventsPullSuiteOnDSN TestEventFaultsOnDSN
}

# The test distribution as a process of its own, with its live swaps, the T3 boot of each row,
# and the suites that need no store.
part4() {
	# With part1 the suite of each definition of S3 runs against its fake and against each
	# provider of its keys in the test release: step X1 of the exit (TestX1RunsEverySuite).
	passes=6 suite './plugins/config-refs ./plugins/durable ./plugins/http-server ./plugins/kek-local-file ./plugins/tenant-handle ./test/dist/plugins/kv-test' \
		TestConformance
	suite ./plugins/telemetry TestMetricsConformance TestTracerConformance
	passes=13 module=sdk suite './def/blob/v0/fake ./def/configrefs/v0/fake ./def/durable/v0/fake ./def/events/v0/fake ./def/http/v0/fake ./def/jobs/v0/fake ./def/kek/v0/fake ./def/kv/v0/fake ./def/limiter/v0/fake ./def/metrics/v0/fake ./def/secrets/v0/fake ./def/tenants/v0/fake ./def/tracer/v0/fake' \
		TestConformance
	suite ./test/dist \
		TestRemoveDetachesDisableKeepsOnDSN \
		TestStandbyBootsAndServesOnDSN \
		TestRefusedMigrationIsNamedToTheOperatorOnDSN \
		TestSlowMigrationDoesNotStopBootOnDSN \
		TestDurableRemountedInAnOutageOnDSN \
		TestReloadWithAWrongDSNIsRolledBackOnDSN \
		TestSecretRefBehindTheLeaderNamesTheCycleOnDSN \
		TestKilledWorkerOnDSN \
		TestRoleAPIOnAppliedDatabaseOnDSN \
		TestBootNamesWhatTheDatabaseLacksOnDSN
	suite ./test/dist TestDurableReloadOnDSN
	suite ./test/dist TestRemoteDurableOnDSN
	suite ./test/dist TestKVSwapThatRestartsItsDatabaseOnDSN
	suite ./test/dist TestKVSwapOnDSN
	suite ./test/dist TestKVSwapOfAStoppedSiteOnDSN
	suite ./test/dist TestEventsSwapOnDSN
	suite ./test/dist TestEnableEventsPollLiveOnDSN
	# The profile and the two load rows of the restart suite.
	suite ./test/dist TestSelfHostFullShapeBoots TestLoadDriverRestartsOnDSN
	suite ./test/dist/plugins/load/internal/core TestDoIsIdempotentByID TestRowsShowWhatAProviderLoses TestDoneLeavesNoResultOut TestHoldNeedsEveryPart
	suite ./cmd/aiopsctl TestBootOfEachPluginsRow
	suite $smokeboot TestProvidersRecordTheirSeriesOnDSN TestSeriesHoldNoIdentifier
	needs 'TestPluginCheckOnEveryPlugin/plugins/durable TestPluginCheckOnEveryPlugin/plugins/sql-postgres
		TestPluginCheckOnEveryPlugin/plugins/sql-platform TestPluginCheckOnEveryPlugin/plugins/tenant-handle
		TestPluginCheckOnEveryPlugin/plugins/kek-local-file TestPluginCheckOnEveryPlugin/plugins/secrets
		TestPluginCheckOnEveryPlugin/plugins/limiter TestPluginCheckOnEveryPlugin/plugins/blob-s3' \
		go test -race -count=1 -v -run '^TestPluginCheckOnEveryPlugin$/^plugins$/^(durable|sql-postgres|sql-platform|tenant-handle|kek-local-file|secrets|limiter|blob-s3)$' ./cmd/aiopsctl
}

case $part in
infra-suites) part1; part2; part3; part4 ;;
infra-suites-[1-4]) "part${part##*-}" ;;
*) echo "usage: $0 infra-suites | infra-suites-1 to -4" >&2; exit 2 ;;
esac
exit $failed
