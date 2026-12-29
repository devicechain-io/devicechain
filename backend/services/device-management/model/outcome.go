// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrOutcomeBaseline returns the verified identity with no usable configuration.
var ErrOutcomeBaseline = errors.New("outcome configuration baseline unavailable")

// OutcomeFacts runs entirely on the seam's repeatable-read snapshot.
func OutcomeFacts(tx *gorm.DB, s outcome.Spec) (outcome.Facts, error) {
	p := s.Parameters()
	var f outcome.Facts
	var d Device
	err := tx.Preload("DeviceType.Profile").Where("token = ? AND disabled_at IS NULL", p.DeviceToken).Take(&d).Error
	if err != nil {
		return f, err
	}
	if d.DeviceType == nil || d.DeviceType.Profile == nil {
		return f, gorm.ErrRecordNotFound
	}
	if err := intentseam.SoleMember(tx, intentseam.Target{GroupToken: p.GroupToken, Version: int32(p.GroupVersion)}, d.ID); err != nil {
		return f, err
	}
	generation, err := lockedGeneration(tx, d.ID)
	if err != nil {
		return f, err
	}
	if err := requireReleased(tx, d.ID); err != nil {
		return f, err
	}
	profile := d.DeviceType.Profile
	var v DeviceProfileVersion
	if !profile.ActiveVersion.Valid || fmt.Sprintf("%s@%d", profile.Token, profile.ActiveVersion.Int32) != p.ProfileVersion {
		return f, gorm.ErrRecordNotFound
	}
	if err := tx.Where("device_profile_id = ? AND version = ?", profile.ID, profile.ActiveVersion.Int32).Take(&v).Error; err != nil {
		return f, err
	}
	snap, err := ParseProfileSnapshot(v.Snapshot)
	if err != nil {
		return f, err
	}
	for _, m := range snap.Metrics {
		if m == nil || m.Expression.Valid || !m.Unit.Valid || m.DataType != string(MetricInt) && m.DataType != string(MetricDouble) {
			continue
		}
		if m.MetricKey == p.Measurement && m.Unit.String == p.Unit {
			f.Measurement = uint64(m.ID)
		}
		if m.MetricKey == p.SettingMeasurement.Name && m.Unit.String == p.SettingUnit {
			f.Setting = uint64(m.ID)
		}
	}
	rev, err := latestConfigurationRevision(tx, d.ID)
	if err != nil {
		return f, err
	}
	if f.Measurement == 0 || f.Setting == 0 {
		return f, gorm.ErrRecordNotFound
	}
	f.Device, f.Profile, f.Incarnation, f.Generation = d.Token, p.ProfileVersion, uint64(d.ID), uint64(generation)
	if rev == nil {
		return f, ErrOutcomeBaseline
	}
	if generation != 0 {
		var swap UnitReplacement
		if err := tx.Where("device_id = ? AND generation = ?", d.ID, generation).Take(&swap).Error; err != nil {
			return f, err
		}
		if swap.CommandsReleased == nil || !rev.CreatedAt.After(*swap.CommandsReleased) {
			return f, gorm.ErrRecordNotFound
		}
	}
	doc, _, err := computeDeclaredConfiguration(tx, d.ID, snap.Configuration, &v.ID)
	if err != nil {
		return f, err
	}
	if isStale(rev, doc) {
		return f, ErrOutcomeBaseline
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(doc.Canonical, &values); err != nil {
		return f, err
	}
	for _, k := range snap.Configuration {
		if k.Key == p.ConfigKey && k.ValueType == p.SettingType && json.Unmarshal(values[k.Key], &f.Value) == nil {
			f.KeyGeneration, _, err = attributeGeneration(tx, d.ID, string(AttributeScopeShared), k.Key)
			break
		}
	}
	if err != nil {
		return f, err
	}
	if f.KeyGeneration == 0 {
		return f, ErrOutcomeBaseline
	}
	var r DeviceConfigurationState
	if err := tx.Where("device_id = ?", d.ID).Limit(1).Find(&r).Error; err != nil {
		return f, err
	}
	f.Revision, f.Digest = rev.Revision, rev.Digest
	f.ReportStatus, f.ReportRevision, f.ReportDigest, f.ReportedAt = r.ReportedStatus.String, r.ReportedRevision.Int64, r.ReportedDigest.String, r.ReportedAt.Time
	return f, nil
}

// OutcomeOffer is historical evidence, including after device deletion. Only
// tenant purge deletes it. No IntentTerms or v1 permit references this table.
type OutcomeOffer struct {
	rdb.TenantScoped
	ReviewDigest, Token, TermsDigest, Review, Reviewers string
	Version                                             int32
	ExpiresAt, CreatedAt                                time.Time
	RevokedAt                                           *time.Time
	PermitId                                            *int64
	StartedBy, StartedSession, StopCode                 *string
	StartedAt, LeaseUntil, ClosedAt                     *time.Time
}

func (o OutcomeOffer) AuditLabel() string { return o.ReviewDigest }

// OutcomeStanding checks the sign-in and the identity together before taking SQL locks.
func (api *Api) OutcomeStanding(ctx context.Context, owner string, reviewers []outcome.Reviewer) bool {
	checker, ok := api.PrincipalStanding.(ReviewStandingChecker)
	valid, err := api.BulkChangeGranteeStanding(ctx, owner)
	if !ok || err != nil || valid == nil || !*valid {
		return false
	}
	seen := map[string]bool{owner: true}
	for _, p := range reviewers {
		if seen[p.Principal] || p.Principal == "" || p.Session == "" || p.Incarnation == "" {
			return false
		}
		seen[p.Principal] = true
		inc, err := checker.ApproverIncarnation(ctx, PrincipalSession{Principal: p.Principal, Sid: p.Session}, intentReviewAuthorities)
		if err != nil || inc != p.Incarnation {
			return false
		}
	}
	return true
}

// LockOutcomeRoute uses the same lock order as a configuration write.
// Read the durable policy even in a build with dormant claims.
func (api *Api) LockOutcomeRoute(tx *gorm.DB, tenant string, id uint) string {
	if requireIntentPolicy(tx, tenant) != nil || intentRouteFence(tx, RouteDesiredConfiguration) != nil {
		return IntentExecutionClosed
	}
	if lockConfigurationParent(tx, id) != nil {
		return string(outcome.TargetChanged)
	}
	ctx := tx.Statement.Context
	active, err := api.readAttributeActivation(tx, api.RDB.EvidencePlacementOf(ctx), attributeClaimsEnabled)
	if err != nil || active.Verified || lockDeviceConfiguration(ctx, tx, id) != nil {
		return IntentExecutionClosed
	}
	return ""
}

// OpenOutcomePermit requires the live review locked for update. No lease
// exists until the first independent confirmation after this transaction.
func (o OutcomeOffer) OpenOutcomePermit(tx *gorm.DB, r outcome.Review, claims *auth.Claims) error {
	if o.PermitId != nil || o.ClosedAt != nil {
		return fleetErr(IntentExecutionNeedsReview, "this review was already started")
	}
	var missing int64
	if err := tx.Model(&IntentPermitDevice{}).Where("config_key IS NULL").Count(&missing).Error; err != nil {
		return err
	}
	if missing != 0 {
		return fleetErr("RESERVATION_UNRESOLVED", "RESERVATION_UNRESOLVED")
	}
	id, err := reserveOutcome(tx, uint(r.Incarnation), r.Spec.DeviceToken, r.Spec.ConfigKey)
	if err != nil {
		return err
	}
	q := tx.Model(&o).Where("review_digest = ?", o.ReviewDigest)
	if err := q.Updates(map[string]any{"permit_id": id, "started_by": claims.Username,
		"started_session": string(claims.SessionID), "started_at": fleetTimestamp(tx)}).Error; err != nil {
		return err
	}
	// The one-open-token index can also have waited.
	now, err := fleetDBNow(tx)
	if err != nil {
		return err
	}
	if !now.Before(o.ExpiresAt) {
		return fleetErr(IntentExecutionExpired, IntentExecutionExpired)
	}
	return fleetStepUpFresh(claims, now, "letting an intent act")
}

func reserveOutcome(tx *gorm.DB, device uint, token, key string) (int64, error) {
	var id int64
	query := tx.Raw(`SELECT nextval('"device-management".intent_permits_id_seq')`)
	if tx.Dialector.Name() == "sqlite" {
		// Keep the fixture's ids separate from SQLite's auto-increment.
		query = tx.Model(&OutcomeOffer{}).Select("COALESCE(MIN(permit_id), 0) - 1")
	}
	if err := query.Scan(&id).Error; err != nil {
		return 0, err
	}
	res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&IntentPermitDevice{PermitId: id, DeviceId: int64(device),
		Incarnation: deviceIncarnationOf(device), Token: token, ConfigKey: &key})
	if res.Error == nil && res.RowsAffected == 0 {
		return 0, fleetErr("SETTING_RESERVED", "SETTING_RESERVED")
	}
	return id, res.Error
}

func (api *Api) StopOutcomeExecution(ctx context.Context, digest string) error {
	if core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		return CloseOutcomePermits(tx, tx.Where("review_digest = ? AND permit_id IS NOT NULL", digest), IntentExecutionUserStop)
	})
}

// CloseOutcomePermits also retires the offer so a fresh review of the
// same version can be offered. The permanent digest row is never removed.
func CloseOutcomePermits(tx, scope *gorm.DB, code string) error {
	var rows []OutcomeOffer
	if err := scope.Clauses(clause.Locking{Strength: "UPDATE"}).Order("review_digest").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 && code == IntentExecutionUserStop {
		return rdb.NewNotFound("no such outcome permit")
	}
	for _, o := range rows {
		if o.ClosedAt != nil {
			continue
		}
		q := tx.Model(&o).Where("review_digest = ?", o.ReviewDigest)
		now := fleetTimestamp(tx)
		if err := q.Updates(map[string]any{"closed_at": now, "stop_code": code, "revoked_at": now}).Error; err != nil {
			return err
		}
		if o.PermitId != nil {
			if err := tx.Where("permit_id = ?", *o.PermitId).Delete(&IntentPermitDevice{}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func (OutcomeOffer) DefaultOrder() string { return "outcome_offers.review_digest ASC" }

func openOutcomes(db *gorm.DB) *gorm.DB {
	return db.Model(&OutcomeOffer{}).Where("permit_id IS NOT NULL AND closed_at IS NULL AND revoked_at IS NULL")
}

func (api *Api) OutcomePermits(ctx context.Context, after string) ([]OutcomeOffer, string, error) {
	if core.IsSystemContext(ctx) {
		return nil, "", core.ErrNoTenant
	}
	rows, page, next, err := rdb.FindKeysetPage(ctx, api.RDB, &OutcomeOffer{}, func(db *gorm.DB) *gorm.DB {
		return openOutcomes(db).Select("permit_id", "review_digest", "terms_digest")
	}, rdb.KeysetPage{Feed: "outcomePermits", PageSize: outcome.MaxTargets, After: after},
		func(row OutcomeOffer) string { return row.ReviewDigest },
		func(db *gorm.DB, key string) *gorm.DB { return db.Where("review_digest > ?", key) })
	if err != nil || !*page.HasMore {
		return rows, "", err
	}
	return rows, *next, nil
}

// ConfirmOutcomePermit serializes with Stop and revoke. Only approval expiry
// closes a silent permit. A missed confirmation merely leaves the lease stale.
func (api *Api) ConfirmOutcomePermit(ctx context.Context, id int64, review, terms, reason string) error {
	if core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	if reason != "" && reason != IntentExecutionWithdrawn {
		return fleetErr(FleetCodeInvalidRequest, "unknown withdrawal reason")
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var row OutcomeOffer
		q := openOutcomes(tx).Where("permit_id = ? AND review_digest = ? AND terms_digest = ?", id, review, terms)
		if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
			return err
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		if !now.Before(row.ExpiresAt) {
			reason = IntentExecutionExpired
		}
		if reason != "" {
			return CloseOutcomePermits(tx, tx.Where("review_digest = ?", review), reason)
		}
		if !api.IntentActing {
			return fleetErr(IntentExecutionUnavailable, IntentExecutionUnavailable)
		}
		return tx.Model(&row).Where("review_digest = ?", review).Update("lease_until", fleetTimestampAfter(tx, intentPermitLease, now)).Error
	})
}
