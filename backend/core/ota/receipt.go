// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ota

import "time"

// FleetHandoff identifies one reserved line and the sealed target.
type FleetHandoff struct {
	SourceInstance    string    `json:"sourceInstance"`
	OperationID       int64     `json:"operationId,string"`
	LineID            int64     `json:"lineId,string"`
	TenantEpoch       time.Time `json:"tenantEpoch"`
	DeviceToken       string    `json:"deviceToken"`
	DeviceIncarnation int64     `json:"deviceIncarnation,string"`
	UnitGeneration    *int64    `json:"unitGeneration,string,omitempty"`
	ArtifactID        uint      `json:"artifactId,string"`
	ArtifactToken     string    `json:"artifactToken"`
	Digest            string    `json:"digest"`
	Component         string    `json:"component"`
	MinimumTrust      string    `json:"minimumTrust"`
	SignerToken       string    `json:"signerToken"`
}

const FleetDeviceReplaced = "DEVICE_REPLACED"

// FleetReceipt records a durable assignment or refusal.
type FleetReceipt struct {
	AssignmentToken, AttemptToken string
	RefusalCode, RefusalDetail    string
}

// FleetAttemptStatus is the reducer evidence for one receipt's original attempt.
type FleetAttemptStatus struct {
	State         State
	Version       int64 `json:"version,string"`
	FailureCode   string
	FailureDetail string
}
