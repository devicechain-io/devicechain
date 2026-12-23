// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ota

// FleetHandoff identifies one reserved line and the sealed target.
type FleetHandoff struct {
	SourceInstance          string
	OperationID, LineID     int64
	DeviceToken             string
	DeviceIncarnation       int64
	ArtifactID              uint
	ArtifactToken, Digest   string
	Component, MinimumTrust string
	SignerToken             string
}

// FleetReceipt records a durable assignment or refusal.
type FleetReceipt struct {
	AssignmentToken, AttemptToken string
	RefusalCode, RefusalDetail    string
}
