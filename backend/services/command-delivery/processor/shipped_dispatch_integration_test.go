// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import "testing"

// TestShippedDispatchOnPostgres runs the tests that dispatch an ordinary tenant's command. A
// build that enforces claims records that dispatch only on PostgreSQL, so on SQLite they are on
// hack/claims-enforced-tests.txt with this function as their counterpart.
func TestShippedDispatchOnPostgres(t *testing.T) {
	realApiOnPostgres(t, "dcshippeddispatch")

	for name, test := range map[string]func(*testing.T){
		"TestAClaimRefusedForADisabledDeviceIsNotCountedAsLost":                  TestAClaimRefusedForADisabledDeviceIsNotCountedAsLost,
		"TestACommandThatCanNeverBePublishedStopsAtTheBoundAndBlamesThePlatform": TestACommandThatCanNeverBePublishedStopsAtTheBoundAndBlamesThePlatform,
		"TestACommandThatSucceedsOnItsSecondAttemptIsNotTreatedAsPoison":         TestACommandThatSucceedsOnItsSecondAttemptIsNotTreatedAsPoison,
		"TestAFailingTenantReadHoldsOnlyThatTenant":                              TestAFailingTenantReadHoldsOnlyThatTenant,
		"TestAO4PushDispatchIsInert":                                             TestAO4PushDispatchIsInert,
		"TestAParkedCommandsWakesAreNotCountedAsFailedDispatches":                TestAParkedCommandsWakesAreNotCountedAsFailedDispatches,
		"TestARestartDuringAnOutageDoesNotCloseTheGateOnASyncedTenant":           TestARestartDuringAnOutageDoesNotCloseTheGateOnASyncedTenant,
		"TestAStaleBatchCannotDispatchToADeviceDisabledSinceItWasRead":           TestAStaleBatchCannotDispatchToADeviceDisabledSinceItWasRead,
		"TestAnAnswerNamingNoDispatchIsRefusedAndRecorded":                       TestAnAnswerNamingNoDispatchIsRefusedAndRecorded,
		"TestAnAnswerToADispatchedCommandStillSettlesIt":                         TestAnAnswerToADispatchedCommandStillSettlesIt,
		"TestAnAnswerToAReleasedCommandSettlesItByTheNonceItNames":               TestAnAnswerToAReleasedCommandSettlesItByTheNonceItNames,
		"TestAnAnswerToASupersededDispatchDoesNotSettleTheOneThatReplacedIt":     TestAnAnswerToASupersededDispatchDoesNotSettleTheOneThatReplacedIt,
		"TestAnEnableIsRecognisedFromTheRecordWhenTheToggleFlagIsLost":           TestAnEnableIsRecognisedFromTheRecordWhenTheToggleFlagIsLost,
		"TestCancelledNudgeRemainsQueuedAndAFreshNudgeSendsItOnce":               TestCancelledNudgeRemainsQueuedAndAFreshNudgeSendsItOnce,
		"TestEnablingADeviceDispatchesItsHeldCommandsInOrder":                    TestEnablingADeviceDispatchesItsHeldCommandsInOrder,
		"TestLateResponseAfterTenantTokenReuse":                                  TestLateResponseAfterTenantTokenReuse,
		"TestLostResponseBeforeReplacementDispatch":                              TestLostResponseBeforeReplacementDispatch,
		"TestNudgeClaimedBeforeCancellationFinishesWithoutResending":             TestNudgeClaimedBeforeCancellationFinishesWithoutResending,
		"TestPrevReleaseLPWANLateAcknowledgementIgnored":                         TestPrevReleaseLPWANLateAcknowledgementIgnored,
		"TestPrevReleaseLPWANResponses":                                          TestPrevReleaseLPWANResponses,
		"TestPrevReleaseLPWANStaleRefusalThenAcknowledgement":                    TestPrevReleaseLPWANStaleRefusalThenAcknowledgement,
		"TestPublishTimeoutCannotReleaseAConfirmedDispatch":                      TestPublishTimeoutCannotReleaseAConfirmedDispatch,
		"TestQueuedDownlinkResponsesRecordNoDeliveryEvidence":                    TestQueuedDownlinkResponsesRecordNoDeliveryEvidence,
		"TestRefusedCommandKeepsItsPlaceAcrossReconnect":                         TestRefusedCommandKeepsItsPlaceAcrossReconnect,
		"TestResumeCannotDispatchADeletedWindowsCommand":                         TestResumeCannotDispatchADeletedWindowsCommand,
		"TestResumeDeviceDoesNotPublishExpiredUnsweptCommand":                    TestResumeDeviceDoesNotPublishExpiredUnsweptCommand,
		"TestResumeDeviceVerifiesDeviceIncarnation":                              TestResumeDeviceVerifiesDeviceIncarnation,
		"TestShadowDispatchesDoNotWaitForEachOther":                              TestShadowDispatchesDoNotWaitForEachOther,
		"TestShadowWireExit": TestShadowWireExit,
		"TestStartupHoldsADeviceDisabledBeforeTheServiceStarted": TestStartupHoldsADeviceDisabledBeforeTheServiceStarted,
		"TestStrandedRoute":                                                TestStrandedRoute,
		"TestTheSweepHoldsADisabledDevicesCommands":                        TestTheSweepHoldsADisabledDevicesCommands,
		"TestTheSweepPublishesNothingForAHeldCommandUntilItsWindowOpens":   TestTheSweepPublishesNothingForAHeldCommandUntilItsWindowOpens,
		"TestTheSyncCancelsWhatADeletedDeviceWasHolding":                   TestTheSyncCancelsWhatADeletedDeviceWasHolding,
		"TestTheSyncResumesADeviceItFindsEnabled":                          TestTheSyncResumesADeviceItFindsEnabled,
		"TestTheWritebackDoesNotSettleACommandItsProducerDeclinedToSettle": TestTheWritebackDoesNotSettleACommandItsProducerDeclinedToSettle,
		"TestTheWritebackStillSettlesAnExhaustedLetter":                    TestTheWritebackStillSettlesAnExhaustedLetter,
		"TestTransportHandoffIsRecheckedAfterClaim":                        TestTransportHandoffIsRecheckedAfterClaim,
		"TestRosterConsumerOrdersFactsWithoutResumingStaleEnables":         TestRosterConsumerOrdersFactsWithoutResumingStaleEnables,
		"TestShadowDispatchNeedsAdmission":                                 TestShadowDispatchNeedsAdmission,
		"TestStrandedNeverRearmsAcknowledgedPull":                          TestStrandedNeverRearmsAcknowledgedPull,
		"TestWithoutASourceDispatchDoesNotWaitForASync":                    TestWithoutASourceDispatchDoesNotWaitForASync,
		"TestWritebackRequiresOriginalResponse":                            TestWritebackRequiresOriginalResponse,
		"TestWritebackTruncatedResponse":                                   TestWritebackTruncatedResponse,
		"TestWritebackWithoutNonce":                                        TestWritebackWithoutNonce,
	} {
		t.Run(name, test)
	}
}
