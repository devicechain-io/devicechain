// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Take the device row before the configuration lock. Claim-aware sync first takes
// the attribute advisory lock, as delete does. SHARE conflicts with disable's
// NO KEY UPDATE and with delete, while allowing other reports and KEY SHARE holders.
func lockConfigurationParent(tx *gorm.DB, deviceID uint) error {
	_, err := lockEnabledParent(tx, deviceID, "SHARE")
	return err
}

func lockEnabledParent(tx *gorm.DB, deviceID uint, strength string) (*Device, error) {
	device, err := rdb.LockPinned[Device](tx.Select("id", "tenant_id", "token", "gateway_id", "disabled_at"), deviceID, strength)
	if err != nil {
		return nil, err
	}
	if device.IsDisabled() {
		return nil, &ConfigurationReportRefusal{Reason: ReportRejectedDeviceDisabled}
	}
	return device, nil
}

// sameCapturedPair reports whether the last writer of the state row was a capturing one. The
// pair alone is not enough: a non-capturing (previous-release) pod can accept REJECTED r7 and
// then APPLIED r7 after a capture of APPLIED r7, restoring the very pair while hiding a verdict.
// It always rewrites reported_at, so the reported_at a capture left is compared too.
func sameCapturedPair(cur *DeviceConfigurationState) bool {
	return cur.ReportedAt.Valid == cur.CapturedReportedAt.Valid &&
		(!cur.ReportedAt.Valid || cur.ReportedAt.Time.Equal(cur.CapturedReportedAt.Time)) &&
		cur.ReportedRevision.Valid == cur.CapturedRevision.Valid &&
		(!cur.ReportedRevision.Valid || cur.ReportedRevision.Int64 == cur.CapturedRevision.Int64) &&
		cur.ReportedStatus.Valid == cur.CapturedStatus.Valid &&
		(!cur.ReportedStatus.Valid || cur.ReportedStatus.String == cur.CapturedStatus.String)
}

func configurationVerdict(status string) bool {
	return status == string(ConfigurationApplied) || status == string(ConfigurationRejected)
}

// captureConfigurationReport runs only after acceptance, in the report's own
// transaction. A hidden intermediate verdict from an older pod cannot be
// reconstructed: history before CaptureCompleteSince is degraded. Backfill uses
// receive time now, never the older projection's ReportedAt.
// reportedAt is the reported_at the state row holds once this transaction commits: unchanged for
// an identical report, now for every other accepted one.
func captureConfigurationReport(tx *gorm.DB, cur *DeviceConfigurationState, revision int64, digest string, status ConfigurationStatus, errs datatypes.JSON, now time.Time, reportedAt sql.NullTime) error {
	if !sameCapturedPair(cur) {
		if cur.ReportedRevision.Valid && (!cur.CaptureGapThrough.Valid || cur.CaptureGapThrough.Int64 < cur.ReportedRevision.Int64) {
			cur.CaptureGapThrough = cur.ReportedRevision
		}
		cur.CaptureCompleteSince = sql.NullTime{Time: now, Valid: true}
		if cur.ReportedRevision.Valid && configurationVerdict(cur.ReportedStatus.String) {
			if err := insertConfigurationVerdict(tx, cur.DeviceId, cur.ReportedRevision.Int64, cur.ReportedDigest.String, cur.ReportedStatus.String, cur.ReportedErrors, "STATE_BACKFILL", now); err != nil {
				return err
			}
		}
	}
	if configurationVerdict(string(status)) {
		if err := insertConfigurationVerdict(tx, cur.DeviceId, revision, digest, string(status), errs, "REPORT", now); err != nil {
			return err
		}
	}
	cur.CapturedRevision = sql.NullInt64{Int64: revision, Valid: true}
	cur.CapturedStatus = sql.NullString{String: string(status), Valid: true}
	cur.CapturedReportedAt = reportedAt
	if !cur.CaptureCompleteSince.Valid {
		cur.CaptureCompleteSince = sql.NullTime{Time: now, Valid: true}
	}
	return nil
}

func insertConfigurationVerdict(tx *gorm.DB, deviceID uint, revision int64, digest, status string, errs datatypes.JSON, source string, now time.Time) error {
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "device_id"}, {Name: "revision"}, {Name: "status"}},
		DoNothing: true,
	}).Create(&DeviceConfigurationReport{
		DeviceId: deviceID, Revision: revision, Digest: digest, Status: status,
		Errors: errs, Source: source, CreatedAt: now,
	}).Error
}

func configurationCaptureFields(cur *DeviceConfigurationState) map[string]any {
	return map[string]any{
		"captured_revision":      cur.CapturedRevision,
		"captured_status":        cur.CapturedStatus,
		"capture_gap_through":    cur.CaptureGapThrough,
		"capture_complete_since": cur.CaptureCompleteSince,
		"captured_reported_at":   cur.CapturedReportedAt,
	}
}
