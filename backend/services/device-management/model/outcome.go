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
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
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
