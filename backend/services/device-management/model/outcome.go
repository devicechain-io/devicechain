// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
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
	Observation                                         *string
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
	if outcomeRoute(tx, tenant) != nil {
		return IntentExecutionClosed
	}
	if code := api.outcomeParent(tx, id); code != "" {
		return code
	}
	if lockDeviceConfiguration(tx.Statement.Context, tx, id) != nil {
		return IntentExecutionClosed
	}
	return ""
}

func outcomeRoute(tx *gorm.DB, tenant string) error {
	if err := requireIntentPolicy(tx, tenant); err != nil {
		return err
	}
	return intentRouteFence(tx, RouteDesiredConfiguration)
}

func (api *Api) outcomeParent(tx *gorm.DB, id uint) string {
	if lockConfigurationParent(tx, id) != nil {
		return string(outcome.TargetChanged)
	}
	ctx := tx.Statement.Context
	active, err := api.readAttributeActivation(tx, api.RDB.EvidencePlacementOf(ctx), attributeClaimsEnabled)
	if err != nil || active.Verified {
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
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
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
	if err == nil && reason == "" && api.OutcomeObserver != nil {
		return api.driveOutcome(ctx, id)
	}
	return err
}

type OutcomePost struct {
	rdb.TenantScoped
	Incarnation, PermitId, LineId int64
	ConfigKey, DecisionDigest     string
	Before, After, Revision       int64
	PostedAt                      time.Time
}

func (p OutcomePost) AuditLabel() string { return p.DecisionDigest }

func outcomeWave(op *FleetOperation) bool { return op.DriverProtocol == int32(ledger.OutcomeProtocol) }

func (n *fleetNormalized) matchesRequest(op *FleetOperation) bool {
	return op.RequestDigest == n.requestDigest && fleetIntentStarted(op) == (n.permit != nil || n.outcome != nil) &&
		outcomeWave(op) == (n.outcome != nil) && (n.outcome == nil || op.IntentPermitId.Int64 == *n.outcome.PermitId)
}

type outcomeStepKey struct{}
type outcomeStep struct {
	OutcomeOffer
	review   outcome.Review
	evidence outcome.Evidence
	history  []outcome.Post
	postedAt time.Time
	next     int64
}

// Until build 4 judges device responses, one post exhausts a permit.
// Its token is stable across PLANNING, READY and RUNNING retries.
func unpostedOutcome(db *gorm.DB, id int64) *gorm.DB {
	return openOutcomes(db).Where("permit_id = ? AND NOT EXISTS (?)", id, db.Model(&OutcomePost{}).Select("1").Where("permit_id = ?", id))
}

func (o OutcomeOffer) lockStep(tx *gorm.DB, id int64) (OutcomeOffer, error) {
	var live OutcomeOffer
	err := unpostedOutcome(tx, id).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("review_digest = ? AND terms_digest = ? AND observation = ?", o.ReviewDigest, o.TermsDigest, o.Observation).Take(&live).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = errFleetClaimLost
	}
	return live, err
}

// Confirmation has committed. Neither an SQL session nor a standing lease
// spans the bounded stream scan. A zero cursor pins the head on the first pass.
func (api *Api) driveOutcome(ctx context.Context, id int64) error {
	db := api.RDB.DB(ctx)
	var s outcomeStep
	if !api.IntentActing || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	now := fleetTimestamp(db)
	q := unpostedOutcome(db, id).Where("lease_until > ? AND expires_at > ?", now, now)
	res := q.Session(&gorm.Session{}).Limit(1).Find(&s.OutcomeOffer)
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	r, err := outcome.ParseReview([]byte(s.Review), s.ReviewDigest)
	if err != nil || r.Tenant != s.TenantId || !slices.Contains(api.OutcomeProfiles, r.Spec.ProfileVersion) || s.StartedBy == nil || s.StartedSession == nil {
		return errFleetClaimLost
	}
	r.Baseline.ReportedAt = r.Baseline.ReportedAt.UTC()
	s.review = r
	doc, err := json.Marshal(r.Spec)
	if err != nil {
		return err
	}
	t := outcome.Target{Token: r.Token, Version: int64(r.Version), Spec: string(doc), Incarnation: r.Incarnation, Generation: r.Generation}
	var prev outcome.Answer
	if s.Observation != nil {
		if !outcome.Decode(*s.Observation, &prev) || len(prev.Rows) != 1 {
			return errFleetClaimLost
		}
		t.Window = prev.Rows[0].Window
	}
	a := api.OutcomeObserver(ctx, outcome.Batch{Epoch: r.Epoch, After: prev.Position, Targets: []outcome.Target{t}})
	if !a.Complete || len(a.Rows) != 1 {
		return nil
	}
	row := a.Rows[0]
	row.ReportedAt = row.ReportedAt.UTC()
	if row.Reason != "" || row.Facts != r.Baseline {
		return nil
	}
	wire, err := json.Marshal(a)
	if err != nil {
		return err
	}
	saved := q.Where(map[string]any{"observation": s.Observation}).Update("observation", string(wire))
	if saved.Error != nil || saved.RowsAffected != 1 {
		return saved.Error
	}
	s.Observation = new(string(wire))
	s.evidence = row.Window.Evidence(row.AppliedAt())
	d, err := s.decide(db)
	if err != nil {
		return err
	}
	if row.Window.Conflict != nil {
		d = outcome.Decision{Action: outcome.Refuse, Reason: "CONFLICT"}
	}
	switch d.Action {
	case outcome.Refuse:
		return db.Transaction(func(tx *gorm.DB) error {
			return CloseOutcomePermits(tx, unpostedOutcome(tx, id).Where("observation = ?", s.Observation), d.Reason)
		})
	case outcome.Step:
		s.next = d.Next
		return api.runOutcomeStep(ctx, &s)
	}
	return nil
}

func (s *outcomeStep) decide(db *gorm.DB) (outcome.Decision, error) {
	r := s.review
	var rows []OutcomePost
	// Include the last older post, or enough recent charges to refuse.
	err := db.Where("incarnation = ? AND config_key = ?", r.Incarnation, r.Spec.ConfigKey).Order("posted_at DESC").Limit(int(r.Spec.MaxPosts) + 1).Find(&rows).Error
	if err != nil {
		return outcome.Decision{}, err
	}
	s.history = nil
	for _, p := range slices.Backward(rows) {
		s.history = append(s.history, outcome.Post{At: p.PostedAt, From: p.Before, To: p.After})
	}
	return s.evaluate(db)
}

func (s *outcomeStep) evaluate(db *gorm.DB) (outcome.Decision, error) {
	now, err := fleetDBNow(db)
	if err != nil || s.LeaseUntil == nil || !now.Before(*s.LeaseUntil) || !now.Before(s.ExpiresAt) || now.Before(s.postedAt) {
		return outcome.Decision{}, errors.Join(errFleetClaimLost, err)
	}
	return outcome.FirstStep(s.review.Rule(), s.review.Baseline.Value, s.evidence, s.history, now), nil
}

func (api *Api) runOutcomeStep(ctx context.Context, s *outcomeStep) error {
	one, settle := int32(1), int32(intentWaveSettleSeconds)
	req := &FleetOperationCreateRequest{Token: fmt.Sprintf("outcome-%d", *s.PermitId), Name: "Outcome step", Kind: FleetKindConfigSet, outcome: &s.OutcomeOffer,
		DeviceTokens: []string{s.review.Spec.DeviceToken}, ConfigSet: &FleetConfigSetIntent{Key: s.review.Spec.ConfigKey, ValueType: "LONG", Value: new(strconv.FormatInt(s.next, 10))},
		Safety: FleetSafetyRequest{MaxPostsPerSecond: &one, FailureThreshold: &one, AmbiguityThreshold: &one, SettleDeadlineSeconds: &settle}}
	op, err := api.CreateFleetOperation(ctx, req, "intent:"+s.Token)
	if err != nil {
		return err
	}
	if op.Dispatch == FleetDispatchReady {
		if _, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, FleetApprover{Name: *s.StartedBy, Session: *s.StartedSession, Authorities: fleetStartAuthorities, outcome: &s.OutcomeOffer}); err != nil {
			return err
		}
	}
	_, err = api.DriveFleetOperation(context.WithValue(ctx, outcomeStepKey{}, s), op.Token, DefaultFleetCaps)
	return err
}

func (s *outcomeStep) fence(tx *gorm.DB, tenant string) error {
	ctx, inc := rdb.ObserveFreshTenantIncarnation(tx.Statement.Context)
	if controljournal.LockCaptureFence(tx) != nil || rdb.CheckTenantFence(ctx, tx, tenant) != nil || !inc.Known || !inc.Epoch.Equal(s.review.Epoch) {
		return errFleetClaimLost
	}
	return nil
}

func (api *Api) pinOutcome(tx *gorm.DB, s *outcomeStep, id uint) error {
	r := s.review
	profile, _, _ := strings.Cut(r.Spec.ProfileVersion, "@")
	var p DeviceProfile
	var dev Device
	if uint64(id) != r.Incarnation || tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("token = ?", profile).Take(&p).Error != nil ||
		tx.Select("device_type_id").First(&dev, id).Error != nil || pinDeviceTypeProfile(tx, dev.DeviceTypeId, &p.ID) != nil ||
		AdmitUnit(tx, id, uint(r.Generation)) != nil || api.outcomeParent(tx, id) != "" {
		return errFleetClaimLost
	}
	return nil
}

func (api *Api) outcomeGate(tx *gorm.DB, s *outcomeStep, op *FleetOperation, l *FleetOperationLine, id uint) error {
	r := s.review
	intent, err := fleetIntentFrom(op.Intent)
	if err != nil || intent.Unset || intent.Reverse || l.ReversesLineId.Valid || intent.ValueType != "LONG" || intent.Key != r.Spec.ConfigKey ||
		intent.Value == nil || *intent.Value != strconv.FormatInt(s.next, 10) || l.TargetKey != r.Spec.DeviceToken || !l.TargetIncarnation.Valid || l.TargetIncarnation.Int64 != int64(id) ||
		l.IntentPermitId != op.IntentPermitId || op.TargetCount != 1 || op.Grantee != *s.StartedBy {
		return errFleetClaimLost
	}
	live, err := s.lockStep(tx, l.IntentPermitId.Int64)
	if err != nil {
		return err
	}
	var reservation IntentPermitDevice
	if tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("permit_id = ? AND device_id = ? AND incarnation = ? AND config_key = ?", s.PermitId, id, id, intent.Key).Take(&reservation).Error != nil {
		return errFleetClaimLost
	}
	ctx := tx.Statement.Context
	if api.lockMembershipFamily(ctx, tx, "device") != nil {
		return errFleetClaimLost
	}
	c, err := api.lockedAttributeControl(tx, id, control.Activation{PolicyStamp: control.PolicyStamp{Tenant: s.TenantId}})
	if err != nil {
		return err
	}
	coverage := c.snapshot.coverage.Devices[id]
	if coverage == nil || len(coverage.Unresolved) != 0 {
		return errFleetClaimLost
	}
	admission, err := coverage.admit(ctx, control.Effect{Kind: control.KindBulk, Stamp: control.Stamp{Class: control.ClassOptimization}}, intent.Key, c.snapshot.version.at, nil, (*ControlClaim).Covers)
	if err != nil || admission.Undecided || admission.Verdict.Outcome != control.OutcomeAdmitted || lockDeviceConfiguration(ctx, tx, id) != nil {
		return errFleetClaimLost
	}
	f, err := OutcomeFacts(tx, r.Rule())
	f.ReportedAt = f.ReportedAt.UTC()
	if err != nil || f != r.Baseline {
		return errFleetClaimLost
	}
	s.OutcomeOffer = live
	d, err := s.decide(tx)
	if err != nil || d.Action != outcome.Step || d.Next != s.next {
		return errFleetClaimLost
	}
	return nil
}

func (s *outcomeStep) charge(tx *gorm.DB, line uint, rev *DeviceConfigurationRevision, lease FleetLease) error {
	if rev == nil || rev.Revision <= s.review.Baseline.Revision {
		return errFleetClaimLost
	}
	var claimed FleetOperationLine
	if err := tx.Select("posted_at").First(&claimed, line).Error; err != nil {
		return err
	}
	digest, err := ledger.Digest([]any{s.ReviewDigest, s.Observation, s.history, s.next})
	if err != nil {
		return err
	}
	if err := tx.Create(&OutcomePost{Incarnation: int64(s.review.Incarnation), ConfigKey: s.review.Spec.ConfigKey, PermitId: *s.PermitId, LineId: int64(line), DecisionDigest: digest,
		Before: s.review.Baseline.Value, After: s.next, Revision: rev.Revision, PostedAt: claimed.PostedAt.Time}).Error; err != nil {
		return err
	}
	state := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	s.postedAt = claimed.PostedAt.Time
	state.outcomeCheck = func(tx *gorm.DB) error {
		if d, err := s.evaluate(tx); err != nil || d.Action != outcome.Step || d.Next != s.next {
			return errFleetClaimLost
		}
		return fleetCheckPostLease(lease, tx)
	}
	return nil
}
