// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-ai-inference/internal/testpg"
)

func TestResolveModelNeverCombinesRevokedGrantWithLaterAssignmentPG(t *testing.T) {
	checkResolutionSnapshot(t, newPostgresTestApi(t))
}

func TestProviderCreateHidesRowUntilKeyCommitPG(t *testing.T) {
	checkProviderCreateHidesRowUntilKeyCommit(t, newPostgresTestApi)
}

func TestConcurrentGrantAndRevokeAreIdempotentPG(t *testing.T) {
	checkConcurrentGrantAndRevoke(t, newPostgresTestApi)
}

func TestResolveTierDefaultUsesSameSnapshotPG(t *testing.T) {
	checkTierDefaultSnapshot(t, newPostgresTestApi(t))
}

func TestConcurrentClearFunctionModelReportsOneRemovalPG(t *testing.T) {
	checkConcurrentClearFunctionModel(t, newPostgresTestApi(t))
}

func TestSetTierDefaultConcurrentRevokeRestoresIncumbentPG(t *testing.T) {
	checkMissingPromotion(t, newPostgresTestApi(t))
}

func TestTenantInferenceUsagePostgresUTCAndIsolation(t *testing.T) {
	checkInferenceUsageDays(t, newPostgresTestApi(t))
}

func newPostgresTestApi(t *testing.T) *Api {
	t.Helper()
	return newTestApiOn(t, testpg.Open(t))
}
