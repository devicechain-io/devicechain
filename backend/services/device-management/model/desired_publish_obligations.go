// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const desiredObligationTable = `"device-management".desired_publish_obligations`

// A publish obligation pins the original binding and the wire identity a
// later broker proof must match, even if the device or revision has been erased.
type desiredPublishObligation struct {
	TenantId                                               string `gorm:"size:128"`
	AttemptID, BootID, DeviceToken, Digest                 string
	GatewaySubject, FrameHash                              string
	PlacementGroup, PlacementEpoch, ErasureEpoch, Revision int64
}

func (desiredPublishObligation) TableName() string { return "desired_publish_obligations" }
func (desiredPublishObligation) AuditExempt() bool { return true }

// The admission transaction must hold the shared route and capture-fence locks
// and verify the binding and persisted revision before recording the attempt.
// A duplicate attempt is an error. Only a known commit permits the send.
func recordDesiredPublishObligation(tx *gorm.DB, row desiredPublishObligation) error {
	if err := rdb.CheckTenantFence(tx.Statement.Context, tx, row.TenantId); err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO `+desiredObligationTable+`
 (tenant_id, route, attempt_id, boot_id, placement_group, placement_epoch, erasure_epoch, device_token, revision, digest, gateway_subject, frame_hash)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.TenantId, RouteDesiredConfiguration, row.AttemptID, row.BootID, row.PlacementGroup,
		row.PlacementEpoch, row.ErasureEpoch, row.DeviceToken, row.Revision, row.Digest, row.GatewaySubject, row.FrameHash).Error
}

// List across all placements and erasure epochs. Settlement must see even old
// obligations and can use limit=1 inside its exclusive route transaction.
func listPendingDesiredPublishObligations(db *gorm.DB, tenant, afterAttempt string, limit int) ([]desiredPublishObligation, error) {
	if limit <= 0 {
		return nil, errControlDeferred
	}
	var rows []desiredPublishObligation
	err := db.Raw(`SELECT tenant_id, attempt_id, boot_id, placement_group, placement_epoch,
 erasure_epoch, device_token, revision, digest, gateway_subject, frame_hash FROM `+desiredObligationTable+`
 WHERE tenant_id = ? AND route = ? AND NOT cleared AND attempt_id > ?
 ORDER BY attempt_id LIMIT ?`, tenant, RouteDesiredConfiguration, afterAttempt, limit).Scan(&rows).Error
	return rows, err
}

// Only the original attempt's proven pre-request refusal or PubAck can clear it.
func clearDesiredPublishObligation(db *gorm.DB, row desiredPublishObligation, outcome DesiredPublishOutcome) (bool, error) {
	if outcome != DesiredNotSent && outcome != DesiredSentAndFlushed {
		return false, errControlDeferred
	}
	return deleteProvenDesiredPublishObligation(db, row)
}

// Recovery verifies the pinned attempt outside the write transaction. A verifier
// must establish that this exact send was accepted or can no longer arrive.
func cleanupDesiredPublishObligation(db *gorm.DB, row desiredPublishObligation,
	verify func(context.Context, desiredPublishObligation) (bool, error),
) (bool, error) {
	if verify == nil {
		return false, errControlDeferred
	}
	proven, err := verify(db.Statement.Context, row)
	if err != nil {
		return false, err
	}
	if !proven {
		return false, errControlDeferred
	}
	return deleteProvenDesiredPublishObligation(db, row)
}

func deleteProvenDesiredPublishObligation(db *gorm.DB, row desiredPublishObligation) (bool, error) {
	const exact = ` WHERE tenant_id = ? AND route = ? AND attempt_id = ? AND boot_id = ?
 AND placement_group = ? AND placement_epoch = ? AND erasure_epoch = ?
 AND device_token = ? AND revision = ? AND digest = ? AND gateway_subject = ? AND frame_hash = ?`
	args := []any{row.TenantId, RouteDesiredConfiguration, row.AttemptID, row.BootID,
		row.PlacementGroup, row.PlacementEpoch, row.ErasureEpoch, row.DeviceToken, row.Revision, row.Digest, row.GatewaySubject, row.FrameHash}
	var removed bool
	err := db.Transaction(func(tx *gorm.DB) error {
		// Raw SQL lets proof discharge an old row while the tenant is fenced.
		// A rollback leaves the row pending. No cleared marker is committed.
		out := tx.Exec(`UPDATE `+desiredObligationTable+` SET cleared = true`+exact, args...)
		if out.Error != nil || out.RowsAffected == 0 {
			return out.Error
		}
		out = tx.Exec(`DELETE FROM `+desiredObligationTable+exact, args...)
		removed = out.RowsAffected == 1
		return out.Error
	})
	return removed && err == nil, err
}
