// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	countRefreshInterval = 5 * time.Minute
	countDemandWindow    = 24 * time.Hour
	countSnapshotExpiry  = 10 * time.Minute
	countLeaseDuration   = time.Minute
	countCandidateLimit  = 32
)

type DesiredConfigurationCounts struct {
	InSync               int32 `json:"inSync"`
	Drifted              int32 `json:"drifted"`
	KeyUndeclared        int32 `json:"keyUndeclared"`
	DeclaredTypeMismatch int32 `json:"declaredTypeMismatch"`
}

type ReportedConfigurationCounts struct {
	NeverReported int32 `json:"neverReported"`
	Confirmed     int32 `json:"confirmed"`
	Rejected      int32 `json:"rejected"`
	Pending       int32 `json:"pending"`
	Unverified    int32 `json:"unverified"`
}

type ConfigurationCohort struct {
	MemberCount   int32                       `json:"memberCount"`
	DesiredRecord DesiredConfigurationCounts  `json:"desiredRecord"`
	Reported      ReportedConfigurationCounts `json:"reported"`
	Quiet         int32                       `json:"quiet"`
}

func (c ConfigurationCohort) valid(bound int) bool {
	d, r := c.DesiredRecord, c.Reported
	return c.MemberCount >= 0 && int(c.MemberCount) <= bound && c.Quiet >= 0 && c.Quiet <= c.MemberCount &&
		countPartition(c.MemberCount, d.InSync, d.Drifted, d.KeyUndeclared, d.DeclaredTypeMismatch) &&
		countPartition(c.MemberCount, r.NeverReported, r.Confirmed, r.Rejected, r.Pending, r.Unverified)
}

func countPartition(members int32, buckets ...int32) bool {
	var total int64
	for _, count := range buckets {
		if count < 0 {
			return false
		}
		total += int64(count)
	}
	return total == int64(members)
}

type ConfigurationCountObservation struct {
	ObservedAt         time.Time                      `json:"observedAt"`
	Group              ConfigurationCohort            `json:"group"`
	Profiles           map[string]ConfigurationCohort `json:"profiles"`
	ProfileUnavailable bool                           `json:"profileUnavailable"`
}

// Valid checks the observation before storage or after decoding the stored snapshot.
func (s *ConfigurationCountObservation) Valid(bound int) bool {
	if s == nil || s.ObservedAt.IsZero() || !s.Group.valid(bound) || len(s.Profiles) > 128 {
		return false
	}
	if s.ProfileUnavailable {
		return s.Profiles == nil
	}
	if s.Profiles == nil {
		return false
	}
	// Profiles are disjoint subsets. Members without a profile must still
	// form a valid cohort, including both quiet and non-quiet counts.
	remaining := s.Group
	for token, cohort := range s.Profiles {
		if token == "" || !cohort.valid(int(remaining.MemberCount)) {
			return false
		}
		remaining.MemberCount -= cohort.MemberCount
		remaining.Quiet -= cohort.Quiet
		remaining.DesiredRecord.InSync -= cohort.DesiredRecord.InSync
		remaining.DesiredRecord.Drifted -= cohort.DesiredRecord.Drifted
		remaining.DesiredRecord.KeyUndeclared -= cohort.DesiredRecord.KeyUndeclared
		remaining.DesiredRecord.DeclaredTypeMismatch -= cohort.DesiredRecord.DeclaredTypeMismatch
		remaining.Reported.NeverReported -= cohort.Reported.NeverReported
		remaining.Reported.Confirmed -= cohort.Reported.Confirmed
		remaining.Reported.Rejected -= cohort.Reported.Rejected
		remaining.Reported.Pending -= cohort.Reported.Pending
		remaining.Reported.Unverified -= cohort.Reported.Unverified
	}
	return remaining.valid(bound)
}

type ConfigurationCountSnapshot struct {
	ObservedAt time.Time
	ConfigurationCohort
}

type ConfigurationCounts struct {
	IntentToken      string
	IntentVersion    *int32
	GroupToken       *string
	GroupVersion     *int32
	ProfileToken     *string
	Availability     string
	Reason           string
	Snapshot         *ConfigurationCountSnapshot
	LastGoodSnapshot *ConfigurationCountSnapshot
}

// ConfigurationCountObserver is separate from both publish's Seam and the reconciler's Observer.
type ConfigurationCountObserver interface {
	ConfigurationCounts(ctx context.Context, spec string, version int32, bound int) (*ConfigurationCountObservation, error)
}

type configurationCountRow struct {
	TenantId        string `gorm:"primaryKey"`
	IntentId        int64  `gorm:"primaryKey;autoIncrement:false"`
	RequestedAt     time.Time
	NextEligibleAt  time.Time
	LeaseUntil      sql.NullTime
	LeaseGeneration int64
	Epoch           int64
	Version         int32
	Snapshot        sql.NullString
	Reason          string
}

func (configurationCountRow) TableName() string { return "intent_configuration_counts" }
func (configurationCountRow) AuditExempt() bool { return true }

// ReadConfigurationCounts marks demand for one observing intent and reads its cached answer.
// The plane checks both authorities and the tenant lifecycle before calling it.
func (api *Api) ReadConfigurationCounts(ctx context.Context, token string, profile *string) (ConfigurationCounts, error) {
	out := ConfigurationCounts{IntentToken: token, ProfileToken: profile, Availability: "UNKNOWN", Reason: "AWAITING_OBSERVATION"}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return out, errors.New("configuration counts need a tenant")
	}
	err := api.tickTx(ctx, tenant, CompleteIdleTimeout, func(tx *gorm.DB, now time.Time) error {
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return err
		}
		var in Intent
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ? AND token = ?", tenant, token).Take(&in).Error; err != nil {
			return err
		}
		observing := intent.Reconciled(intent.Lifecycle(in.Lifecycle))
		if !observing {
			out.Availability, out.Reason = "NOT_OBSERVING", in.Lifecycle
		}
		if !in.PublishedVersion.Valid {
			return nil
		}
		out.IntentVersion = &in.PublishedVersion.Int32
		version, err := configurationCountVersion(tx, tenant, int64(in.ID), *out.IntentVersion)
		if err != nil {
			return err
		}
		out.GroupToken, out.GroupVersion = &version.GroupToken, &version.GroupVersion
		if !observing {
			return nil
		}
		row := configurationCountRow{
			TenantId: tenant, IntentId: int64(in.ID), RequestedAt: now, NextEligibleAt: now,
			Epoch: in.Epoch, Version: version.Version,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "intent_id"}},
			DoUpdates: clause.Assignments(map[string]any{"requested_at": now}),
		}).Create(&row).Error; err != nil {
			return err
		}
		if err := tx.Where("tenant_id = ? AND intent_id = ?", tenant, in.ID).Take(&row).Error; err != nil {
			return err
		}
		if row.Epoch == in.Epoch && row.Version == version.Version {
			readConfigurationSnapshot(&out, row, now)
		}
		return nil
	})
	return out, err
}

func readConfigurationSnapshot(out *ConfigurationCounts, row configurationCountRow, now time.Time) {
	if row.Reason != "" {
		out.Reason = row.Reason
	}
	if !row.Snapshot.Valid {
		return
	}
	var observation ConfigurationCountObservation
	if err := json.Unmarshal([]byte(row.Snapshot.String), &observation); err != nil ||
		!observation.Valid(intent.MaxCompatibleDevicesPerIntent) {
		out.Reason = "MALFORMED_SNAPSHOT"
		return
	}
	// Storage is UTF-8 text written by this codec. The round trip also catches missing fields
	// that would otherwise unmarshal to valid zero counts in an empty cohort.
	canonical, err := json.Marshal(observation)
	if err != nil || string(canonical) != row.Snapshot.String {
		out.Reason = "MALFORMED_SNAPSHOT"
		return
	}
	cohort := observation.Group
	if out.ProfileToken != nil {
		if observation.ProfileUnavailable {
			out.Reason = "PROFILE_LIMIT"
			return
		}
		cohort = observation.Profiles[*out.ProfileToken]
	}
	snapshot := &ConfigurationCountSnapshot{ObservedAt: observation.ObservedAt, ConfigurationCohort: cohort}
	switch {
	case row.Reason != "":
		out.LastGoodSnapshot = snapshot
	case !now.Before(observation.ObservedAt.Add(countSnapshotExpiry)):
		out.Reason, out.LastGoodSnapshot = "EXPIRED", snapshot
	default:
		out.Availability, out.Reason, out.Snapshot = "AVAILABLE", "", snapshot
	}
}

type configurationCountLease struct {
	row   configurationCountRow
	spec  string
	bound int
}

func configurationCountVersion(tx *gorm.DB, tenant string, intentID int64, version int32) (IntentVersion, error) {
	var published IntentVersion
	err := tx.Where("tenant_id = ? AND intent_id = ? AND version = ?", tenant, intentID, version).Take(&published).Error
	return published, err
}

// configurationCountCandidates discovers due tenant/intent keys across tenants. Each
// candidate is checked again under its own tenant before the worker can use it.
func (api *Api) configurationCountCandidates(ctx context.Context) ([]configurationCountRow, error) {
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now, err := api.dbNow(db)
	if err != nil {
		return nil, err
	}
	// Resume in due-index order without changing an inactive tenant's rows. After
	// a successful claim or the end of the queue, start again at the oldest due row.
	if after := api.countAfter.Swap(nil); after != nil {
		db = db.Where("(next_eligible_at, intent_configuration_counts.tenant_id, intent_configuration_counts.intent_id) > (?, ?, ?)",
			after.NextEligibleAt, after.TenantId, after.IntentId)
	}
	var candidates []configurationCountRow
	err = db.Model(&configurationCountRow{}).
		Select("next_eligible_at, intent_configuration_counts.tenant_id, intent_configuration_counts.intent_id").
		Joins("JOIN intents i ON i.tenant_id = intent_configuration_counts.tenant_id AND i.id = intent_configuration_counts.intent_id").
		Where("i.deleted_at IS NULL AND i.lifecycle IN ? AND i.published_version IS NOT NULL",
			[]string{string(intent.LifecycleShadow), string(intent.LifecycleActive)}).
		Where("requested_at > ? AND next_eligible_at <= ? AND (lease_until IS NULL OR lease_until <= ?)", now.Add(-countDemandWindow), now, now).
		Order("next_eligible_at, intent_configuration_counts.tenant_id, intent_configuration_counts.intent_id").
		Limit(countCandidateLimit).Find(&candidates).Error
	return candidates, err
}

// RefreshConfigurationCounts does at most one remote count per pass. The lease and the next
// eligible time live in the shared database, so a retry or another pod honors the same cadence.
func (api *Api) RefreshConfigurationCounts(ctx context.Context, observer ConfigurationCountObserver, active func(context.Context, string) bool) error {
	candidates, err := api.configurationCountCandidates(ctx)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		tenant := candidate.TenantId
		if active == nil || !active(ctx, tenant) {
			continue
		}
		lease, err := api.claimConfigurationCounts(ctx, candidate)
		if errors.Is(err, rdb.ErrTenantPurged) {
			continue
		}
		if err != nil {
			// Surface the failure, but let the next pass try later candidates.
			api.countAfter.Store(&candidate)
			return err
		}
		if lease == nil {
			continue
		}
		var observation *ConfigurationCountObservation
		var observationErr error
		if observer != nil {
			observation, observationErr = observer.ConfigurationCounts(core.WithTenant(ctx, tenant), lease.spec, lease.row.Version, lease.bound)
		}
		return api.completeConfigurationCounts(ctx, lease, observation, observationErr, active)
	}
	if len(candidates) == countCandidateLimit {
		last := candidates[len(candidates)-1]
		api.countAfter.Store(&last)
	}
	return nil
}

func (api *Api) claimConfigurationCounts(ctx context.Context, candidate configurationCountRow) (*configurationCountLease, error) {
	var lease *configurationCountLease
	err := api.tickTx(ctx, candidate.TenantId, CompleteIdleTimeout, func(tx *gorm.DB, now time.Time) error {
		tenant, id := candidate.TenantId, candidate.IntentId
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return err
		}
		var in Intent
		res := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ? AND id = ?", tenant, id).Limit(1).Find(&in)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if !intent.Reconciled(intent.Lifecycle(in.Lifecycle)) || !in.PublishedVersion.Valid {
			return nil
		}
		var row configurationCountRow
		res = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND intent_id = ?", tenant, id).
			Where("requested_at > ? AND next_eligible_at <= ? AND (lease_until IS NULL OR lease_until <= ?)", now.Add(-countDemandWindow), now, now).
			Limit(1).Find(&row)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		version, err := configurationCountVersion(tx, tenant, id, in.PublishedVersion.Int32)
		if err != nil {
			return err
		}
		spec, err := api.parseStored.read([]byte(version.Spec))
		if err != nil {
			return fmt.Errorf("configuration counts cannot read intent %d version %d: %w", id, version.Version, err)
		}
		// The published ceiling distinguishes the v1.12 implicit observation path
		// from the explicit compatibility path. A cohort may have grown since publication.
		bound := implicitDigestBound
		if spec.Ceiling.MaxDevices > implicitDigestBound {
			bound = intent.MaxCompatibleDevicesPerIntent
		}
		next := now.Add(countRefreshInterval)
		until := now.Add(countLeaseDuration)
		fields := map[string]any{
			"lease_generation": row.LeaseGeneration + 1, "lease_until": until, "next_eligible_at": next,
			"epoch": in.Epoch, "version": version.Version,
		}
		if row.Epoch != in.Epoch || row.Version != version.Version {
			fields["snapshot"], fields["reason"] = nil, ""
		}
		err = tx.Model(&configurationCountRow{}).Where("tenant_id = ? AND intent_id = ?", tenant, id).Updates(fields).Error
		if err == nil {
			row.Epoch, row.Version = in.Epoch, version.Version
			row.LeaseGeneration++
			lease = &configurationCountLease{row: row, spec: version.Spec, bound: bound}
		}
		return err
	})
	return lease, err
}

func (api *Api) completeConfigurationCounts(ctx context.Context, lease *configurationCountLease, observation *ConfigurationCountObservation,
	observationErr error, active func(context.Context, string) bool,
) error {
	row := lease.row
	reason := configurationCountFailure(observation, observationErr, lease.bound)
	fields := map[string]any{"lease_until": nil, "reason": reason}
	if reason == "" {
		encoded, err := json.Marshal(observation)
		if err != nil {
			return err
		}
		fields["snapshot"] = string(encoded)
	}
	return api.tickTx(ctx, row.TenantId, CompleteIdleTimeout, func(tx *gorm.DB, _ time.Time) error {
		if err := rdb.ReadFenceIfEnforced(ctx, tx, row.TenantId); err != nil {
			return err
		}
		var current Intent
		res := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("epoch", "lifecycle", "published_version").
			Where("tenant_id = ? AND id = ?", row.TenantId, row.IntentId).Limit(1).Find(&current)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if !intent.Reconciled(intent.Lifecycle(current.Lifecycle)) || current.Epoch != row.Epoch ||
			!current.PublishedVersion.Valid || current.PublishedVersion.Int32 != row.Version {
			return nil
		}
		// Either row lock can outlast the lease. Lock in claim order, then check
		// expiry against the database clock instead of the start of tickTx.
		var locked configurationCountRow
		res = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("lease_generation").
			Where("tenant_id = ? AND intent_id = ? AND lease_generation = ?", row.TenantId, row.IntentId, row.LeaseGeneration).
			Limit(1).Find(&locked)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if ctx.Err() != nil || !active(ctx, row.TenantId) {
			return ctx.Err()
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		return tx.Model(&configurationCountRow{}).
			Where("tenant_id = ? AND intent_id = ? AND lease_generation = ? AND lease_until > ?", row.TenantId, row.IntentId, row.LeaseGeneration, now).
			Updates(fields).Error
	})
}

// ErrConfigurationCountRefused is a decided target refusal, without device detail.
var ErrConfigurationCountRefused = errors.New("configuration count target was refused")

// ErrConfigurationCountMalformed identifies a response that cannot be served as a snapshot.
var ErrConfigurationCountMalformed = errors.New("configuration count observation is malformed")

func configurationCountFailure(observation *ConfigurationCountObservation, err error, bound int) string {
	var seam *SeamError
	switch {
	case errors.Is(err, ErrSeamUnserved):
		return "FEATURE_UNAVAILABLE"
	case errors.Is(err, ErrConfigurationCountRefused):
		return "TARGET_REFUSED"
	case errors.Is(err, ErrConfigurationCountMalformed):
		return "MALFORMED_SNAPSHOT"
	case errors.As(err, &seam) && (seam.Code == SeamBusy || seam.Code == SeamTimeout):
		return seam.Code
	case errors.Is(err, context.DeadlineExceeded):
		return SeamTimeout
	case err != nil || observation == nil:
		return "DEPENDENCY_UNAVAILABLE"
	case !observation.Valid(bound):
		return "MALFORMED_SNAPSHOT"
	default:
		return ""
	}
}
