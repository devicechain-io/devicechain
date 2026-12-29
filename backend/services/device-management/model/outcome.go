// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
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
	if !s.MatchesEquipment(snap.Outcome) {
		return f, gorm.ErrRecordNotFound
	}
	f.Measurement, f.Setting = outcomeMeasurements(snap.Metrics, p.Profile)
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
	if _, code, err := outcomeAck(tx, &r, baselineRevision(f)); err != nil {
		return f, err
	} else if code != "" {
		f.KeyGeneration = 0
		return f, ErrOutcomeBaseline
	}
	latest, found, err := latestProfileVersion(tx, profile.ID)
	if err != nil {
		return f, err
	}
	if !found {
		return f, gorm.ErrRecordNotFound
	}
	since := resolveActiveSince(profile.ActiveSince, profile.ActiveVersion, latest)
	// The same configuration bytes can survive a rollback. Qualify both sides
	// of the APPLIED comparison with the activation frozen into the review.
	activation := fmt.Sprintf("%d/%s", profile.ID, since.UTC().Format(time.RFC3339Nano))
	f.Digest = activation + "#" + rev.Digest
	f.ReportStatus, f.ReportRevision, f.ReportDigest, f.ReportedAt = r.ReportedStatus.String, r.ReportedRevision.Int64, r.ReportedDigest.String, r.ReportedAt.Time
	if f.ReportDigest != "" {
		f.ReportDigest = activation + "#" + f.ReportDigest
	}
	return f, nil
}

// OutcomeActivation distinguishes successive uses of the same profile version.
func OutcomeActivation(f outcome.Facts) string {
	activation, _, _ := strings.Cut(f.Digest, "#")
	return activation
}

// deviceDigest is the digest a device reports, without the activation in front of it. Reports,
// revisions and posts store this form.
func deviceDigest(f outcome.Facts) string {
	if _, digest, qualified := strings.Cut(f.Digest, "#"); qualified {
		return digest
	}
	return f.Digest
}

type OutcomePost struct {
	rdb.TenantScoped
	Incarnation, PermitId, LineId int64
	ConfigKey, DecisionDigest     string
	Before, After, Revision       int64
	PostedAt                      time.Time
	StepNumber, KeyGeneration     int64
	Digest                        string
	BeforeReading                 int64
	Rising, Progress              bool
	AppliedAt                     *time.Time
	HandedAt                      *time.Time
}

func (p OutcomePost) AuditLabel() string { return p.DecisionDigest }

func baselineRevision(f outcome.Facts) *OutcomePost {
	return &OutcomePost{Incarnation: int64(f.Incarnation), Revision: f.Revision, Digest: deviceDigest(f)}
}

func outcomeAck(db *gorm.DB, state *DeviceConfigurationState, p *OutcomePost) (time.Time, string, error) {
	var rows []DeviceConfigurationReport
	var applied time.Time
	if err := db.Where("device_id = ? AND revision = ?", p.Incarnation, p.Revision).Find(&rows).Error; err != nil {
		return applied, "", err
	}
	for _, v := range rows {
		if v.Status == string(ConfigurationRejected) {
			return applied, "REJECTED", nil
		}
		if v.Source != "REPORT" || v.Status != string(ConfigurationApplied) || v.Digest != p.Digest || v.CreatedAt.IsZero() {
			return applied, "ACK", nil
		}
		// Revision and digest establish order. Keep the same lower bound
		// across retries even when the reporting pod trails the database.
		applied = v.CreatedAt
		if applied.Before(p.PostedAt) {
			applied = p.PostedAt
		}
	}
	if state.ReportedRevision.Int64 == p.Revision {
		if !sameCapturedPair(state) || state.ReportedDigest.String != p.Digest || !state.ReportedAt.Valid || state.ReportedAt.Time.IsZero() ||
			(state.ReportedStatus.String == string(ConfigurationReceived)) != applied.IsZero() {
			return applied, "ACK", nil
		}
	}
	if !applied.IsZero() && state.ReportedRevision.Int64 != p.Revision || state.CaptureGapThrough.Int64 >= p.Revision || p.AppliedAt != nil && !p.AppliedAt.Equal(applied) {
		return applied, "ACK", nil
	}
	return applied, "", nil
}

func (api *Api) OutcomeApproved(profile string) bool {
	return slices.Contains(api.OutcomeProfiles, profile)
}

// InspectOutcomeTarget shares the observation budget and repeatable-read snapshot.
// The digest commits to the canonical rule as well as the verified tenant and device.
func (api *Api) InspectOutcomeTarget(ctx context.Context, raw string) (x outcome.Inspection, err error) {
	tenant, ok := core.TenantFromContext(ctx)
	s, err := outcome.ParseCandidate([]byte(raw))
	if !ok || core.IsSystemContext(ctx) || err != nil {
		return x, errors.New("invalid outcome request")
	}
	err = api.IntentSeam.Run(ctx, api.RDB.DB(ctx), intentseam.OpCounts, func(tx *gorm.DB) (bool, error) {
		c, inc := rdb.ObserveFreshTenantIncarnation(tx.Statement.Context)
		if err := rdb.CheckTenantFence(c, tx, tenant); err != nil {
			return false, err
		}
		if !inc.Known {
			return true, gorm.ErrRecordNotFound
		}
		x.Epoch = inc.Epoch.UTC()
		f, err := OutcomeFacts(tx, s)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, unitswap.ErrBlocked):
			x.Reasons = []string{string(outcome.TargetChanged)}
		case errors.Is(err, ErrOutcomeBaseline):
			x.Reasons = []string{string(outcome.BaselineChanged)}
		case err != nil:
			return false, err
		default:
			x.TrialAllowed, x.Incarnation, x.Generation, x.Profile = true, f.Incarnation, f.Generation, s.Parameters().Profile
			switch {
			case !api.OutcomeApproved(f.Profile):
				x.Reasons = []string{"PROFILE_NOT_APPROVED"}
			case !api.IntentActing:
				x.Reasons = []string{IntentExecutionUnavailable}
			default:
				policy, err := readIntentExecutionPolicy(tx, tenant, false)
				if err != nil {
					return false, err
				}
				if !policy.Enabled {
					x.Reasons = []string{IntentExecutionTenantOff}
				}
			}
			x.ActingAvailable = len(x.Reasons) == 0
			// MatchesEquipment verified the frozen declaration against the rule.
			// Publication pins a fresh baseline and acting has its own admission.
			x.TargetDigest, err = ledger.Digest([]any{tenant, x.Epoch, s.Digest(),
				f.Incarnation, f.Generation, f.Profile, f.Measurement, f.Setting})
			return false, err
		}
		return true, nil
	})
	return x, err
}
