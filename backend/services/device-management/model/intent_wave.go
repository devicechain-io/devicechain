// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// Why a request for the next wave made none.
const (
	IntentWaveOpen        = "WAVE_OPEN"
	IntentWaveInterval    = "WAVE_INTERVAL"
	IntentWaveTenantLimit = "TENANT_WAVE_LIMIT"
	IntentWaveEmpty       = "NOTHING_ELIGIBLE"
	IntentWaveFailed      = "WAVE_FAILED"
	IntentWaveAborted     = "WAVE_ABORTED"
	intentDailyLimit      = "DAILY_LIMIT"
	intentPermitLapsed    = "PERMIT_LAPSED"
	intentNotReviewed     = "UNREVIEWED_MEMBER"
)
