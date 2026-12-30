#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# The store-backed suites of S3 (ADR-064 decision 55), which make infra-suites and its
# parts run with the stores up. postgres-18 runs a selection on PostgreSQL 18.
# After the server check, every case runs even if an earlier case fails. A case fails its part when go test fails,
# when a test skips, or when a test that it names leaves no PASS line of its own. The
# parts need nothing of each other and take about the same time, some ten minutes on four
# processors. The cases of one package are one run in a part, in which they run beside each
# other where they can, and which links the test binary once. A new case goes into the run of its
# package, or into the shortest part, and into infraSuites of tools/kernelcheck/cistores_test.go,
# the full list that the parts must add up to.
set -uo pipefail

part=${1:-}
for v in AIOPS_TEST_DSN AIOPS_TEST_S3; do
	[ -n "${!v:-}" ] || { echo "$part: $v is unset; the store-backed suites need the test stores" >&2; exit 1; }
done
failed=0
race=(-race)
if [[ $part == postgres-18 ]]; then race=(); fi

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
	needs "$*" go ${module:+-C "$module"} test "${race[@]}" -count=1 -timeout 30m -v -run "^($(IFS='|' && echo "$*"))\$" $packages
}

# restart_short PROVIDER: one short cycle of the restart case, the command of the full run
# (ADR-064 decision 40). It is no acceptance, and its report says so. Each takes about two
# minutes, most of it the wait until the clients of HTTP close what they have at rest, so
# the two are in two parts.
restart_short() {
	needs "TestRestartShort/$1" go test -race -count=1 -timeout 30m -v -run "^TestRestartShort\$/^$1\$" ./test/infra
}

smokeboot=./cmd/aiopsctl/smokeboot
bootstrap_cases=(TestBootstrapOnDSN TestBootstrapFileOnDSN TestBootstrapTwoDBConnectIsolationOnDSN TestBootstrapRoleSwitchingOnDSN TestTwoSitesShareOneServerOnDSN)

sqlfake_on_dsn() {
	needs 'TestOpenOnDSN TestProvisionSchemaOnDSN TestTwoInstancesOnOneServerOnDSN TestFourKeysOnDSN
		TestConformanceOnDSN TestTypedOperationsOnDSN TestProvisionThroughAMigratorOnDSN
		TestAFileReachesTheRowsOfEveryTenantOnDSN TestApplyNamespaceAfterAnEndBetweenStepsOnDSN
		TestNamespaceVersionsAndRightsOnDSN TestGrantNamespaceRunsAgainAfterADeadlockOnDSN
		TestTwoInstancesOfAnEventsProviderOnDSN TestBadMigrationRollsBackOnDSN
		TestForMakesWhatThePluginDeclaresOnDSN TestCloseEndsWhoStillConnectsOnDSN TestAReaderSeesTheViewsAloneOnDSN
		TestAPlainViewShowsAReaderNoOtherTenantOnDSN' \
		go -C sdk/testkit test "${race[@]}" -count=1 -timeout 30m -v -run 'OnDSN$' ./sqlfake
}

sql_driver() {
	module=sdk suite ./def/sql/v0/driver \
		TestCheckCatalogRefusesMissingTableAndColumnOnDSN TestUpsertWithoutTenantIndexRefusedOnDSN
}

# The views and panels, by the login of the dashboards.
dashboard_views() {
	suite ./test/dashboards TestEachViewIsOfTheTenantDefaultOnDSN TestEachPanelReadsTheViewsOnDSN
}

# The stores themselves, the suites of the providers in their own packages, the boot of
# the shipped profiles, the matrix cells of S3, and the residue and purge cases.
part1() {
	needs '' go test -count=1 ./internal/container ./tools/teststores
	needs TestObjectStoreAnswersOnS3 go test -count=1 -v -run '^TestObjectStoreAnswersOnS3$' ./tools/teststores
	sqlfake_on_dsn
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
	# The suites of sql, kv, limiter, jobs, events, secrets, llm with llmProviders, notifiers, signals, compliance, harnesses, incidents and oncallProviders on their real providers.
	passes=15 suite './plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/limiter ./plugins/jobs-queue ./plugins/events-outbox ./test/dist/plugins/events-poll ./plugins/secrets ./plugins/llm-gateway ./plugins/notifications ./plugins/signal-core ./plugins/compliance ./plugins/agent-runs ./plugins/casefile ./plugins/paging' \
		TestConformance
	suite ./plugins/blob-s3 TestConformance
	# The row of blob-s3 as aiops-base ships it, on the files that a deployment writes.
	suite $smokeboot TestShippedRefsReachTheStoreOnS3
	# How the exit reads the bucket of a site under load.
	suite ./test/internal/exitenv TestObjectsOfABusyBucketOnS3
	suite ./plugins/events-outbox/internal/core TestPassOnDSN TestAttemptGoesOnOnDSN TestAnAttemptThatEndedHoldsUpNoneOnDSN TestAJobThatIsHeldBrieflyHoldsUpNoneOnDSN TestAnEventThatWasTakenMeanwhileIsNotDeliveredOnDSN TestAnUnloadWarnsOfNothingOnDSN TestCallsReadNoBacklogOnDSN
	suite ./test/dist/plugins/events-poll TestRelayOnDSN TestSubscriberLeavesInAnOutageOnDSN
	sql_driver
	suite ./plugins/sql-postgres TestRolePoolIsResetOnSchemaNotice TestTheProbeAsksTheDatabaseOnDSN
	# The T3 boot includes the remote Python example.
	suite ./internal/authoring TestBoot
	suite ./cmd/aiops TestBootsTheShippedDevProfile
	suite ./test/contrib TestSelfHostFullBootsAlikeOnBothImagesOnDSN TestARowKeepsItsObjectInTheDirectoryOnDSN
	MATRIX_STEP=S3 suite ./test/failure-matrix TestFailureMatrix TestKernelDBOutage TestGiveUpOnARealProvider
	cases=(
		# What a purge leaves of its scope, and of the others, in every store.
		TestResidueOnDSN TestPurgeIsolationOnDSN TestDigestCoversConstraintsDefaultsAndTriggersOnDSN
		TestPurgeRefusedWhileComposed TestPurgeBlocksOnAKind TestPurgeAfterKVSwapOnDSN
		# The plugin operations over /v1/admin on the built binary (ADR-067 decision 10).
		TestPluginOperationsOnDSN TestAUsedApprovalStaysUsedOnDSN TestAnActOfAPersonOnDSN TestAFailedGenerationRestoresTheFiles
		TestASettingOfAPackCanBeTakenBackOnDSN
	)
	suite ./test/dist "${cases[@]}"
	# The connector scenario with the default pack, the reference pack and the packs of contrib/.
	suite ./test/connector TestTheDefaultPackOnDSN TestTheReferencePackIsGreenOnDSN TestContribReplayRequiresTheReleaseSignatureOnDSN TestAPackOfEveryRowOnDSN TestAPackOfLargeAnswersOnDSN TestWhatTheScenarioCatchesOnDSN TestTheContribPacksReplayOnDSN
	suite ./test/index TestTheIndexReplaysAReleaseSignedContribPackOnDSN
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
		go test -race -count=1 -timeout 30m -v -run '^TestPluginCheckOnEveryPlugin$/^plugins$/^durable$' ./cmd/aiopsctl
	cases=(
		"${bootstrap_cases[@]}"
		TestSQLPlatformOnDSN TestLeaseDoneClosesOnSessionLossOnDSN TestReleasedLeaseFreesTheLockOnDSN
		TestJobsQueueSuiteOnDSN TestJobsQueueSchemaOnDSN TestJobsQueueReplicaOnDSN TestJobsQueueStopKeepsWorkOnDSN
		TestJobsQueueRetentionOnDSN TestJobsQueueRetentionKeepsTheRestOnDSN TestJobsQueueBucketOnDSN
		TestJobsQueueTenantColumnOnDSN TestJobsQueueRunsAConsumerOnDSN TestJobsQueueUniqueUnderLoadOnDSN
		TestJobsQueueUnloadsInAnOutageOnDSN TestJobsQueueUnloadsAsItsClientStartsOnDSN
		TestJobsQueueCancelsWithTheCommitOnDSN TestJobsQueueCancelsInOneOrderOnDSN TestJobsQueueTakesNoCommandOfAReaderOnDSN TestJobsQueueIdleKindOnDSN
		TestJobsQueueIdleJobsHoldNobodyUpOnDSN TestJobsQueueOldJobIsNotHeldBackOnDSN TestJobsQueueRescueOnDSN
		TestJobsQueueWorksOffABacklogOnDSN TestJobsQueueGivesBackTheJobsOfAGoneClientOnDSN TestStatefulTxOnDSN
		# Rule 4 of the transaction contract in its platform form (ADR-065 decisions 10 and 15).
		TestPlatformEnqueueRunsWithNoHandle TestPlatformEmitDeliversWithNoHandle TestSqlTxWithNoHandleIsStillRefused
		TestPlatformLoginCannotEnterAnotherRole TestLimitZeroPausesATenant TestAPausedBacklogHoldsUpNoOtherTenant
		TestPausedTenantsLeaveABusyOneItsRate TestBusyTenantsHoldUpNoOther TestPurgeDropsWhatThePlatformHoldsOnDSN
		TestSQLPostgresOnDSN
		TestAsRestoresTheCallersRoleOnDSN TestAsRestoresAfterErrorAndPanicOnDSN TestUnloadWaitsForAnAdmittedCommitOnDSN
		TestCommitRefusedAfterUnloadOnDSN TestMaintainTakesNoCallerLeaseOnDSN TestListenLeavesNoSessionStateOnDSN
		TestUpsertKeepsTwoTenantsApartOnDSN TestSameTableNameInTwoSchemasOnDSN TestArbitrationOnDSN
		TestDrainedAnswersAfterUnloadOnDSN TestOneTransactionOnDSN
		TestSQLDriverWaitsForRolesAndNamespacesOnDSN TestParticipantWithoutSchemaReachesNoTableByNameOnDSN
		TestCatalogOfTheBinaryIsCheckedOnDSN TestFullPoolHoldsUpNoCheckOnDSN TestNoTenantReachesNoRowOnDSN
		TestMigrationEndsWithItsConsumerOnDSN
		TestTwoPacksReadOnlyTheirOwnOnDSN
	)
	suite $smokeboot "${cases[@]}"
	suite ./plugins/jobs-queue/internal/core TestARunIsUniqueInItsMinuteOnDSN TestAClientTakesWhatItCanRunOnDSN TestAJobRingsAtItsCommitOnDSN
	# The command that measures ADR-045, in a rehearsal.
	suite ./test/spike/s3/onetx TestMeasureCommandOnDSN TestProbesSeeAWayOutOnDSN
	cases=(
		TestSecretRefResolvesInItsOwnScope TestSecretRefOfAnotherScopeIsRejected
		TestSecretRefWaitsAtBootAndNeedsNoOtherEvent TestMissingSecretFailsAnOptionalRow
		TestMissingSecretStopsBootForARequiredRow TestSecretRefWithNoResolverComposed
		TestSecretRefOfSqlPostgresNamesTheCycle
		# Two remote Go plugins and a Python one, each a process of its own.
		TestRemoteCallbacksOnDSN TestResidueRemoteOnDSN TestARemotePluginReadsItsOwnSecret
		TestPurgeRemovesARemoteScopesSecret
	)
	suite ./test/dist "${cases[@]}"
	suite ./cmd/aiopsctl TestSecretRefInTheCliProfile
	restart_short http-server
}

# The durable leader, its migrations and purges, kv, limiter, secrets and events, booted.
part3() {
	cases=(
		TestDurableOnDSN TestDurableLeaderLockOnDSN TestStaticMigratorOnDSN TestIdleLeaderLosesLockOnDSN TestKVPostgresOnDSN
		TestKVPostgresSuiteOnDSN TestLimiterSuiteOnDSN TestLimiterOnDSN TestSecretsSuiteOnDSN TestSecretsOnDSN
		TestSecretsInATransactionOnDSN TestSecretsUnloadsUnderALockOnDSN TestPIIPseudonymSuiteOnDSN TestPIIPseudonymOnDSN
		TestAuditChainOnDSN TestNotifierWebhookSuiteOnDSN TestNotifiersOnDSN TestNotificationsSuiteOnDSN
		TestNotificationsTwoWorkersOnDSN TestNotificationsPeerEndsWindowOnDSN TestNotificationsCrashOnDSN
		TestSignalsTwoReplicasOnDSN TestAPayloadThatComesAgainAsItsJobEndsOnDSN TestSignalsAProcessThatLeavesOnDSN
		TestSignalsAParserThatHangsOnDSN TestSignalsAcknowledgementOnDSN TestPlacementOnDSN TestAStormOnDSN
		TestComplianceTwoReplicasOnDSN TestChatTwoReplicasOnDSN TestChatStopFromAnotherProcessOnDSN TestChatOutageOnDSN
		TestChatopsSlackTurnOnDSN TestChatopsSlackApprovalOnDSN TestLLMGatewaySuiteOnDSN TestLLMGatewayBudgetOnDSN
		TestLLMGatewayOutageOnDSN TestLLMGatewayCrashOnDSN TestToolsSuiteOnDSN TestToolsTwoReplicasOnDSN TestReadToolsOnDSN
		TestAgentRunsSuiteOnDSN TestARunOfTheAPIRoleIsHandedToItsJobOnDSN TestAskOnDSN TestARemoteHarnessRunsOnDSN
		TestTheLoopAndItsRowsOnDSN TestIncidentsOnDSN TestAnInvestigationOnDSN TestPagingOnDSN TestExternalOncallOnDSN
		TestAHungProviderHoldsUpNoOtherTenantOnDSN
		TestKernelDataToolsOnDSN
		TestIncidentsOnTheBinary
		TestFirstBootCreatesDefaultOnce TestSecondBootDispatchesNothing TestACrashAfterDispatchRunsAgain
		TestTenantDirectorySuiteOnDSN TestBindingAuditAndEventCommitTogether TestListNeedsNoHandle
		TestARoleOfAnotherTenantDoesNotCount TestAuthzReadsNoCache TestTenantsInATransactionOnDSN
		TestTombstonedAndReservedIdsAreRefused TestACallOfATenantOnTheBinary
		TestApprovalSuiteOnDSN TestApprovalOnDSN TestApprovalExpiresOnDSN TestVotesAtOnceOnDSN
		TestApprovalEmitsBeforeItAppendsOnDSN
		TestChangeHubSuiteOnDSN TestChangeHubOnDSN TestDispatchesAtOnceOnDSN TestVotesAndReportsAtOnceOnDSN
		TestAnOpenCallShowsSignsOfLifeOnDSN TestALeaseForATokenOfTheLedgerOnDSN TestPlanAndVerifyGetNoLeaseOnDSN
		TestTheSurfacesOnTheBinary TestAskAndDecideWithAiopsctlOnDSN
		# The dispatcher of executors with the whole write path around it: a proposal, the vote of a second
		# person, one write under a lease, the read-back and the rollback of a write that failed.
		TestRemediationOnDSN TestAFailedWriteIsUndoneOnceApprovedOnDSN TestApplyTwiceIsOneWriteOnDSN
		TestAHungExecutorIsLostAndTheNextTenantStillRunsOnDSN TestARestartOfTheDispatcherLosesItsCallOnDSN
		TestAVoteThatIsHeardOfLateIsNotWrittenOnDSN
		TestTheFiveActionsOnDSN TestTheVerdictsOnAClusterOnDSN
		TestTenantTreesOnDSN TestATreeRowWithTheProcessFormIsRefused TestSmokeOfAPluginOfTenantScopeOnDSN
		TestSmokeOfTheExternalOncallProviderOnDSN
		TestAdminAPIOnTheBinary
		TestAuthOnDSN TestASecretItsUseAndItsRecordCommitTogether
		# The callers with a service token, whom auth vouches for, and the bundle of the stack, booted.
		TestIdentityServiceTokenOnDSN TestAiopsStackOnTheBinary
		TestFleetOnDSN TestRegisterSucceedsWithTheDatabaseDown TestFleetAuditAndEventCommitTogether
		TestNoTableOfTheFleetIsReadWithoutAHandle TestFleetWithTheTemplatesOfAgentBase TestARevocationOfTheAPIOnDSN
		TestAnAgentRegistersWithASilentDatabaseOnDSN TestTheFleetEmitsBeforeItAppendsOnDSN TestTheFleetOnTheBinary
		TestWhatComesInOnTheBinaryOnDSN
		TestGatewayRendererOnDSN TestTheGatewayFollowsAuthOnDSN
		# An agent from its bootstrap token to its access token, and the rotation of the keys.
		TestEnrolmentOnDSN TestARotationOnDSN
		TestEventsOutboxSuiteOnDSN TestEventsOutboxOnDSN TestEventsOutboxRegistersAgainOnDSN TestEventsOutboxKeepsUpOnDSN
		TestEventsOutboxHandsOverOnDSN TestEventsOutboxKeepsUpOnASlowDiskOnDSN TestEventsOutboxRestartsOnDSN
		TestEventsOutboxTwoProcessesOnDSN TestEventsOutboxGoesOnAfterACleanStopOnDSN TestEventsOutboxJobsStayWithTheRowOnDSN
		TestEventsOutboxLetsASubscriberGoOnDSN TestEventsOutboxLongHandlerOnTwoProcessesOnDSN
		TestMigratorSchemaKeepsItsOwnRightsOnDSN TestOldBinaryRunsOnNewerSchemaOnDSN
		TestParticipantWithoutSchemaGetsItsRoleOnDSN TestBadModuleDoesNotStopTheOthersOnDSN TestMigrationCannotCommitOnDSN
		TestRegistryKeepsNamespacesOnDSN TestPluginThatLeavesTheDriverAppliesItsNextVersionOnDSN
		TestStandbyIsActiveAndWithholdsDurableOnDSN TestStandbyTakesOverOnDSN TestLeaderRecoversAfterSessionLossOnDSN
		TestLeaderReturnsBetweenOperationsOnDSN TestPurgeWhileNobodyLeadsOnDSN TestExpansionRetriesAfterAnOutageOnDSN
		TestRefusedRowIsNotTriedAgainOnDSN TestDetachIsTriedAgainAfterAnOutageOnDSN TestRestoredCandidateLosesItsRolesOnDSN
		TestDurableSuiteOnDSN TestRowMountedDuringTheFirstTermOnDSN TestRestoredCandidateOfALostTermOnDSN
		TestLeaderRefusesACatalogWithoutItsColumnOnDSN TestSlowRowTakesNoTimeOfTheOthersOnDSN
		TestRowThatNeverEndsHoldsUpNothingOnDSN TestOperationWaitsOnceForSlowRowsOnDSN
		TestOperationKeepsTheRolesOfItsCandidateOnDSN TestOperationMeetsTheFirstTryOfARowOnDSN
		TestDurablePurgeOnDSN TestExternalNamespaceIsRecordedOnDSN TestPurgeOfADetachedPluginBlocksOnDSN
		TestAnAttachedPluginPurgesItsExternalNamespacesOnDSN TestRegistryOfVersionOneIsUpgradedOnDSN
		TestStackProvisioningOnDSN TestInterruptedPurgeOnDSN TestPurgeRefusesASchemaThatOthersDependOnOnDSN
		TestRegistryFollowsTheVersionTableOnDSN TestPurgeAfterRestartNamesTheMissingKindOnDSN
		TestPurgeKeepsTheSchemaOfAnotherTenantOnDSN TestPurgeOfAProviderKeepsTheSharedOutboxOnDSN
		TestPurgeEndsWithItsContextOnDSN TestPurgeDoesNotWaitForASlowRowOnDSN TestPurgeForAnUnknownTenantDropsNothingOnDSN
		TestOutboxNamespaceOnDSN TestOutboxSQLOnDSN TestOutboxSQLRelayRegistersAgainOnDSN TestOutboxSQLPassesTheSuiteOnDSN
	)
	suite $smokeboot "${cases[@]}"
	dashboard_views
	# The incidents on their schema, with fakes around the row, and booted with every row on the way from
	# an alert to its page.
	suite ./plugins/casefile \
		TestAnIncidentFromItsFirstAlertToItsLast \
		TestADatabaseOfTheFirstReleaseKeepsItsInvestigations \
		TestADeliveryThatComesAgain \
		TestTheMarkerAndInvestigateAgain \
		TestWhoIsInvestigated \
		TestARunThatWaits \
		TestHowARunEnds \
		TestTheEndOfAnIncidentEndsItsRun \
		TestAChangeOnTheIncident \
		TestTheRoutes \
		TestWithoutItsNeighbours
	# The page of an incident, its end and the dead-man watch, on the schema of paging.
	suite ./plugins/paging \
		TestWhatAPageSays \
		TestAPageSurvivesARestart \
		TestAPageComesSoonAfterAnOutage \
		TestWhileTheIncidentsAreAway \
		TestTheEndReachesTheProvider \
		TestTheBeatStops \
		TestABeatThatNeverCame \
		TestAProviderWithAMonitor \
		TestTheRoutes \
		TestWithoutItsNeighbours
	# What the suite of harnesses cannot see of the row: its tables, the job of a run and a process that dies.
	suite ./plugins/agent-runs \
		TestTheTranscript \
		TestARunOfTheAPIRole \
		TestTheJobOfARun \
		TestAProcessThatDied \
		TestARunThatNobodyStartsAgain \
		TestAnOpenBreaker \
		TestADispatchThatMeetsTheEnd \
		TestATenantSelectsWhatItMay \
		TestNoRunThatWritesStartsAgain
	suite ./plugins/audit-chain TestConformance TestAppendsOfAnIntervalMakeOneSeal TestAnAppendBehindASealThatRunsIsSealed
	# The create saga of a tenant: on its schema with fakes around the row, and booted.
	suite ./plugins/tenant-lifecycle \
		TestConformance \
		TestAListenerThatIsNotActiveDelaysTheSaga \
		TestLastAttemptUndoes \
		TestAnAttemptThatTheProcessDidNotFinishCounts \
		TestAStepThatOutlastsItsJobFails \
		TestTheRowsOfAnArtifactHearTheSaga \
		TestAJobThatNamesNoTenantIsDropped \
		TestReservedIds
	# The update check, on its table with fakes around the row and a receiver of the test.
	suite ./plugins/update-check \
		TestTheWholeRequestIsWhatThePageLists \
		TestNothingIsSentBeforeADayOfLooking \
		TestNothingIsEverSentWithTheCheckOff \
		TestLogModeShowsTheRequestOfTheSite \
		TestTheDayBeginsAgainAfterAPause \
		TestReplicasSendOneRequestADay \
		TestARequestIsClaimedBeforeItLeaves \
		TestAHostileAnswer \
		TestASiteWithNoWayOutNoticesNothing \
		TestANewerVersionIsSaidOnceInEachProcess
	# The directory of the tenants, beside the real providers and with fakes around the row.
	suite ./plugins/tenant-directory \
		TestConformance \
		TestLimitsAreTheConfigOfTheRow \
		TestTheFirstAdministrators \
		TestTheStepIsMadeOnceAndUndone
	# The trees of the tenants: the suites of the bound views on the row, and the row on the
	# built binary, where plugin smoke mounts a plugin of tenant scope too.
	suite ./plugins/tenant-trees TestConformance TestConformanceOfTheBoundViews
	# The lab: its demo application, and its runner over a process of the product (ADR-027 decisions 6 and 33).
	suite ./lab/app TestTheShopSellsOnDSN TestTheSwitchesOnDSN TestTheArchiveOnDSN TestAWrongSettingEndsTheShopOnDSN
	suite ./lab/run/live TestALiveReadingOnDSN
	# The approval floor: the suite on the row over its schema, and beside the real rows of sql,
	# jobs, events and audit, where a ticket expires by itself.
	suite ./plugins/approval TestConformance
	# The ledger of changes and the leases for its tokens: the suites on the rows over their schemas,
	# and beside the real rows of approval, sql, jobs, events and audit.
	suite ./plugins/change-hub TestConformance TestVerifiersConformance TestNothingMovesAChangeOutsideTheTable
	suite ./plugins/credential-lease TestConformance TestALeaseLeavesNoCredentialBehind TestALeaseOutlivesTheProcessInTheTableAlone
	# The routes of the approvals and of the chain: on their rows, and booted, by hand and with aiopsctl.
	suite ./plugins/audit-chain TestTheRouteExportsTheChainOfTheCaller TestARequestOfNoPageIsRefused TestTheRowRunsWithoutHTTP
	# The operator's write of a secret and the records of secrets and limiter, on their schemas
	# and, with the routes of admin-api, booted.
	suite ./plugins/secrets TestPutIsAuditedWithoutTheValue TestAWriteWithNoRecordIsNone TestADatabaseOfTheFirstReleaseTakesTheRow TestTheOperatorWritesForATenantOfTheSite
	suite ./plugins/limiter TestAKeptAmountThatNobodyReleasedIsAudited TestAnExpiredKeptHolderWaitsForItsRecord
	# The tokens of the agents, with fakes around the row and beside the real providers.
	suite ./plugins/auth \
		TestConformance \
		TestNoSecretIsStored \
		TestAUseIsWrittenOnceAMinute \
		TestATokenIsCheckedWithoutTheDatabase \
		TestATokenIsCheckedWithASilentDatabase \
		TestTwoProcesses \
		TestADeniedTokenOutlivesItsTenant \
		TestNoRowOfATenantIsSeenByAnother \
		TestAnEndedCallLeavesNothing \
		TestARevocationEndsALineThatOpensMeanwhile
	# The fleet of S7, beside the real providers and with fakes around the row.
	suite ./plugins/fleet \
		TestConformance \
		TestAPollIsOneReadAndACompare \
		TestAComposeFailureKeepsWhatTheAgentRuns \
		TestARevisionComposesForEveryAgentInUse \
		TestTooManyPipelinesAreRefused \
		TestEnrolmentsAtOnceMatch \
		TestWhatSomebodyDidIsInTheChain \
		TestTheHistoryOfAnAgentIsBounded \
		TestWhatIsHeldIsBounded \
		TestANewerPollStands \
		TestASweepSeesWhatHappensMeanwhile \
		TestASweepKeepsTheCompositionsInUse \
		TestSweepsAtOnceSayATransitionOnce
	# The files of the gateway, the job that writes them and what its replicas serve.
	suite ./plugins/gateway-renderer \
		TestConformance \
		TestTwoRequestsRenderOnce \
		TestAnOlderSnapshotNeverLandsLater \
		TestPublishedNeedsEveryReplica \
		TestARevokedTokenIsRendered \
		TestAnEmptyKeySet \
		TestTheReadBackFindsWhatDidNotLand
	# The calls of an agent through http-server to the fleet; the pinned agent itself is of
	# make collector-validate.
	suite ./test/agent TestTheCallsOfAnAgentOnTheEdge
	# It ends its server, so it has one of its own.
	AIOPS_TEST_DSN='' AIOPS_TEST_EMBEDDED=1 suite $smokeboot TestEventsOutboxDatabaseCrashOnEmbedded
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
	cases=(
		TestRemoveDetachesDisableKeepsOnDSN TestStandbyBootsAndServesOnDSN TestRefusedMigrationIsNamedToTheOperatorOnDSN
		TestSlowMigrationDoesNotStopBootOnDSN TestDurableRemountedInAnOutageOnDSN TestReloadWithAWrongDSNIsRolledBackOnDSN
		TestSecretRefBehindTheLeaderNamesTheCycleOnDSN TestKilledWorkerOnDSN TestRoleAPIOnAppliedDatabaseOnDSN
		TestBootNamesWhatTheDatabaseLacksOnDSN
		TestDurableReloadOnDSN
		TestRemoteDurableOnDSN
		TestKVSwapThatRestartsItsDatabaseOnDSN
		TestKVSwapOnDSN
		# The records of an operator and --accept-loss (ADR-066 decision 17).
		TestAClientCannotNameItsActor TestAcceptLossIsRecordedBeforeTheSwap
		TestKVSwapOfAStoppedSiteOnDSN
		TestEventsSwapOnDSN
		TestEnableEventsPollLiveOnDSN
		# The profile and the two load rows of the restart suite.
		TestSelfHostFullShapeBoots TestLoadDriverRestartsOnDSN
	)
	suite ./test/dist "${cases[@]}"
	# The one committer of a process: its lock, its audit records and the judges.
	suite ./test/recomposition \
		TestASecondCommitterIsRefusedAndNamesComposer \
		TestALostLeaseDropsReadiness \
		TestAHolderWithoutItsSessionCommitsNothing \
		TestAGenerationThatRestartsSqlPlatformKeepsTheLock \
		TestRestoreIsAudited \
		TestJudgeFailureRollsBack \
		TestJudgeRunsAgainAfterTheRollback
	suite ./test/dist/plugins/load/internal/core TestDoIsIdempotentByID TestRowsShowWhatAProviderLoses TestDoneLeavesNoResultOut TestHoldNeedsEveryPart
	suite ./cmd/aiopsctl TestBootOfEachPluginsRow
	# The release without each upstream bundle, a tool in Python that is installed, and the harness of a pillar
	# that is swapped live and back.
	suite ./test/independence TestTheReleaseBootsWithoutEachUpstreamBundleOnDSN TestThePythonToolPassesItsSuite TestAPythonToolIsARemotePluginOnDSN TestAHarnessIsSwappedLiveAndBackOnDSN
	suite $smokeboot TestProvidersRecordTheirSeriesOnDSN TestSeriesHoldNoIdentifier
	needs 'TestPluginCheckOnEveryPlugin/plugins/durable TestPluginCheckOnEveryPlugin/plugins/sql-postgres
		TestPluginCheckOnEveryPlugin/plugins/sql-platform TestPluginCheckOnEveryPlugin/plugins/tenant-handle
		TestPluginCheckOnEveryPlugin/plugins/kek-local-file TestPluginCheckOnEveryPlugin/plugins/secrets
		TestPluginCheckOnEveryPlugin/plugins/limiter TestPluginCheckOnEveryPlugin/plugins/blob-s3' \
		go test -race -count=1 -timeout 30m -v -run '^TestPluginCheckOnEveryPlugin$/^plugins$/^(durable|sql-postgres|sql-platform|tenant-handle|kek-local-file|secrets|limiter|blob-s3)$' ./cmd/aiopsctl
}

# One compatibility job; the PostgreSQL 16 jobs run with -race.
postgres_18() {
	if [[ ${AIOPS_TEST_POSTGRES:-} != 18 ]]; then
		echo "$part: AIOPS_TEST_POSTGRES must be 18" >&2
		return 1
	fi
	suite "$smokeboot" TestPostgresServerHasTheRequestedMajor
	[ "$failed" -eq 0 ] || return 1

	suite "$smokeboot" \
		"${bootstrap_cases[@]}" \
		TestSQLPostgresOnDSN TestSQLPlatformOnDSN TestPlatformLoginCannotEnterAnotherRole TestSQLDriverWaitsForRolesAndNamespacesOnDSN \
		TestDurableOnDSN TestDurableSuiteOnDSN TestStaticMigratorOnDSN TestOldBinaryRunsOnNewerSchemaOnDSN \
		TestDurableLeaderLockOnDSN TestStandbyTakesOverOnDSN TestLeaderRecoversAfterSessionLossOnDSN TestDurablePurgeOnDSN \
		TestJobsQueueSuiteOnDSN TestJobsQueueSchemaOnDSN TestJobsQueueReplicaOnDSN \
		TestKVPostgresOnDSN TestKVPostgresSuiteOnDSN \
		TestEventsOutboxOnDSN TestEventsOutboxSuiteOnDSN TestEventsOutboxTwoProcessesOnDSN \
		TestFirstBootCreatesDefaultOnce
	passes=5 suite './plugins/sql-postgres ./plugins/sql-platform ./plugins/kv-postgres ./plugins/jobs-queue ./plugins/events-outbox' TestConformance
	suite ./plugins/jobs-queue/internal/core TestAJobRingsAtItsCommitOnDSN
	dashboard_views
	suite ./cmd/aiops TestBootsTheShippedDevProfile
	sqlfake_on_dsn
	sql_driver
}

case $part in
infra-suites) part1; part2; part3; part4 ;;
infra-suites-[1-4]) "part${part##*-}" ;;
postgres-18) postgres_18 || exit 1 ;;
*) echo "usage: $0 infra-suites | infra-suites-1 to -4 | postgres-18" >&2; exit 2 ;;
esac
exit $failed
