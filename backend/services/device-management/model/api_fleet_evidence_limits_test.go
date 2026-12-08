// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"testing"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/stretchr/testify/require"
)

// An export at both count ceilings at once (10,000 targets and 50,000 journal events) is
// captured whole and verifies; one more event, or one more target, is refused as
// EVIDENCE_TOO_LARGE before anything is returned. This runs the real capture, from the
// operation row to the staged body.
func TestFleetEvidenceCountCeilingsAreInclusive(t *testing.T) {
	s := newFleetEvidenceTestSnapshot(t)
	api, ctx, _ := fleetEvidenceTestApi(t, s)

	// Grow the three-target fixture to the target ceiling with refused-at-plan slots.
	require.NoError(t, s.tx.Exec(`WITH RECURSIVE seq(n) AS (
		SELECT ? UNION ALL SELECT n+1 FROM seq WHERE n < ?
	) INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, posting, refused_at_plan, code)
	SELECT ?, ?, n, 'REFUSED', true, 'TARGET_NOT_FOUND' FROM seq`,
		s.operation.TargetCount+1, bulkevidence.MaxTargets, s.tenant, s.operation.ID).Error)
	require.NoError(t, s.tx.Model(&FleetOperation{}).Where("id = ?", s.operation.ID).
		Update("target_count", bulkevidence.MaxTargets).Error)
	// And the journal to the event ceiling.
	var events int64
	require.NoError(t, s.tx.Model(&FleetOperationEvent{}).Where("operation_id = ?", s.operation.ID).Count(&events).Error)
	require.NoError(t, s.tx.Exec(`WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < ?
	) INSERT INTO fleet_operation_events (tenant_id, operation_id, at, kind)
	SELECT ?, ?, ?, 'PAUSE' FROM seq`, bulkevidence.MaxEvents-events, s.tenant, s.operation.ID, s.operation.CreatedAt).Error)

	var raw bytes.Buffer
	summary, err := api.WriteFleetEvidenceBody(ctx, s.operation.Token, fleetEvidenceTestIssuer, &raw)
	require.NoError(t, err, "an export at both count ceilings was refused")
	require.Equal(t, int64(bulkevidence.MaxTargets), summary.Counts.Targets)
	require.Equal(t, int64(bulkevidence.MaxEvents), summary.Counts.Events)
	result := verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, s.tenant)
	require.Equal(t, summary.Counts, result.Manifest.Counts)

	// One journal event past the ceiling.
	extra := FleetOperationEvent{OperationId: int64(s.operation.ID), At: s.operation.CreatedAt, Kind: "PAUSE"}
	require.NoError(t, s.tx.Create(&extra).Error)
	raw.Reset()
	_, err = api.WriteFleetEvidenceBody(ctx, s.operation.Token, fleetEvidenceTestIssuer, &raw)
	require.ErrorIs(t, err, ErrFleetEvidenceTooLarge, "event %d", bulkevidence.MaxEvents+1)
	require.NoError(t, s.tx.Delete(&extra).Error)

	// One target past the ceiling, with the journal back at its own.
	require.NoError(t, s.tx.Create(&FleetOperationLine{OperationId: int64(s.operation.ID),
		Ordinal: bulkevidence.MaxTargets + 1, Posting: "REFUSED", RefusedAtPlan: true, Code: "TARGET_NOT_FOUND"}).Error)
	require.NoError(t, s.tx.Model(&FleetOperation{}).Where("id = ?", s.operation.ID).
		Update("target_count", bulkevidence.MaxTargets+1).Error)
	raw.Reset()
	_, err = api.WriteFleetEvidenceBody(ctx, s.operation.Token, fleetEvidenceTestIssuer, &raw)
	require.ErrorIs(t, err, ErrFleetEvidenceTooLarge, "target %d", bulkevidence.MaxTargets+1)
	// The advisory lookup refuses it the same way, so the metadata says so before a download.
	_, err = api.FleetEvidenceStatus(ctx, s.operation.Token)
	require.ErrorIs(t, err, bulkevidence.ErrLimit)
}
