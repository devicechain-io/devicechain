// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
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
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OutcomePreviewOff is both the refusal and the durable reason for closing an open permit.
const OutcomePreviewOff = "PREVIEW_OFF"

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
	snap, version, err := activeOutcomeProfile(tx, profile, s)
	if err != nil {
		return f, err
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
	doc, _, err := computeDeclaredConfiguration(tx, d.ID, snap.Configuration, &version)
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
	// The same configuration bytes can survive a rollback. Qualify both sides
	// of the APPLIED comparison with the activation frozen into the review.
	activation, err := profileActivation(tx, profile)
	if err != nil {
		return f, err
	}
	f.Digest = activation + "#" + rev.Digest
	f.ReportStatus, f.ReportRevision, f.ReportDigest, f.ReportedAt = r.ReportedStatus.String, r.ReportedRevision.Int64, r.ReportedDigest.String, r.ReportedAt.Time
	if f.ReportDigest != "" {
		f.ReportDigest = activation + "#" + f.ReportDigest
	}
	return f, nil
}

// activeOutcomeProfile reads the version the profile runs now. It is not found when that is another
// version than the rule names, or when it no longer declares the rule's equipment limits.
func activeOutcomeProfile(tx *gorm.DB, profile *DeviceProfile, s outcome.Spec) (*ProfileSnapshot, uint, error) {
	if !profile.ActiveVersion.Valid || fmt.Sprintf("%s@%d", profile.Token, profile.ActiveVersion.Int32) != s.Parameters().ProfileVersion {
		return nil, 0, gorm.ErrRecordNotFound
	}
	var v DeviceProfileVersion
	if err := tx.Where("device_profile_id = ? AND version = ?", profile.ID, profile.ActiveVersion.Int32).Take(&v).Error; err != nil {
		return nil, 0, err
	}
	snap, err := ParseProfileSnapshot(v.Snapshot)
	if err == nil && !s.MatchesEquipment(snap.Outcome) {
		err = gorm.ErrRecordNotFound
	}
	return snap, v.ID, err
}

func profileActivation(tx *gorm.DB, profile *DeviceProfile) (string, error) {
	latest, found, err := latestProfileVersion(tx, profile.ID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", gorm.ErrRecordNotFound
	}
	since := resolveActiveSince(profile.ActiveSince, profile.ActiveVersion, latest)
	return fmt.Sprintf("%d/%s", profile.ID, since.UTC().Format(time.RFC3339Nano)), nil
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

// OutcomeOffer is historical evidence, including after device deletion. Only
// tenant purge deletes it. No IntentTerms or v1 permit references this table.
type OutcomeOffer struct {
	rdb.TenantScoped
	ReviewDigest, Token, TermsDigest, Review, Reviewers string
	Version                                             int32
	ExpiresAt, CreatedAt                                time.Time
	RevokedAt                                           *time.Time
	Observation                                         *string
	StepNumber                                          int64
	CompleteAt                                          *time.Time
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

// OutcomeStarterStanding asks about exactly one personal sign-in outside SQL
// transactions. Only an explicit negative answer can revoke a running wave.
func (api *Api) OutcomeStarterStanding(ctx context.Context, pair PrincipalSession, required []string) (allowed, answered bool) {
	checker, ok := api.PrincipalStanding.(PrincipalSessionStandingChecker)
	if !ok || strings.TrimSpace(pair.Principal) == "" || strings.TrimSpace(pair.Sid) == "" {
		return false, false
	}
	ask, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
	defer cancel()
	reply, err := checker.PrincipalSessionStanding(ask, []PrincipalSession{pair}, required)
	if err != nil || ask.Err() != nil || len(reply) != 1 {
		return false, false
	}
	allowed, answered = reply[pair]
	return allowed, answered
}

// LockOutcomeRoute uses the same lock order as a configuration write.
// Read the durable policy even in a build with dormant claims.
func (api *Api) LockOutcomeRoute(tx *gorm.DB, tenant string, r outcome.Review) string {
	if outcomeRoute(tx, tenant) != nil {
		return IntentExecutionClosed
	}
	id := uint(r.Incarnation)
	if !pinOutcomeProfile(tx, r, id) {
		return string(outcome.TargetChanged)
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

// CheckOutcomeReview runs after acquiring the live publication key. A prior
// permit may have closed while the insert waited. Retired offers that never
// became permits do not start another review period.
func CheckOutcomeReview(tx *gorm.DB, r outcome.Review) error {
	var previous OutcomeOffer
	err := tx.Select("closed_at").Where("token = ? AND version = ? AND permit_id IS NOT NULL AND closed_at IS NOT NULL", r.Token, r.Version).
		Order("closed_at DESC").Limit(1).Find(&previous).Error
	if err != nil || previous.ClosedAt == nil {
		return err
	}
	now, err := fleetDBNow(tx)
	if err != nil {
		return err
	}
	if !r.Report.Last.At.After(*previous.ClosedAt) || r.Report.Last.At.After(now) {
		return fleetErr(IntentExecutionNeedsReview, IntentExecutionNeedsReview)
	}
	return nil
}

// OpenOutcomePermit requires the live review locked for update. No lease
// exists until the first independent confirmation after this transaction.
func (o OutcomeOffer) OpenOutcomePermit(tx *gorm.DB, r outcome.Review, claims *auth.Claims) error {
	if o.PermitId != nil || o.ClosedAt != nil {
		return fleetErr(IntentExecutionNeedsReview, "this review was already started")
	}
	if err := CheckOutcomeReview(tx, r); err != nil {
		return err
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
		"started_session": string(claims.SessionID), "started_at": fleetTimestamp(tx), "observation": o.Observation}).Error; err != nil {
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

// ConfirmOutcomePermit serializes with Stop and revoke. A lapsed lease cannot be renewed.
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
		if !now.Before(row.ExpiresAt) || row.LeaseUntil != nil && !now.Before(*row.LeaseUntil) {
			reason = IntentExecutionExpired
		}
		if reason != "" {
			return CloseOutcomePermits(tx, tx.Where("review_digest = ?", review), reason)
		}
		if !api.OutcomePreview {
			return fleetErr(OutcomePreviewOff, OutcomePreviewOff)
		}
		if !api.IntentActing {
			return fleetErr(IntentExecutionUnavailable, IntentExecutionUnavailable)
		}
		return tx.Model(&row).Where("review_digest = ?", review).Update("lease_until", fleetTimestampAfter(tx, intentPermitLease, now)).Error
	})
	if err == nil && reason == "" && api.OutcomeObserver != nil {
		return api.driveOutcome(ctx, id, true)
	}
	return err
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

func outcomeWave(op *FleetOperation) bool { return op.DriverProtocol == int32(ledger.OutcomeProtocol) }

// Include already closed rows. A repeated USER stop must find its permit
// while the sweep cancels the remaining line, preserving the first reason.
func (op *FleetOperation) closeOutcomePermit(tx *gorm.DB, reason string) error {
	if !op.IntentPermitId.Valid || reason == "" {
		return errFleetClaimLost
	}
	return CloseOutcomePermits(tx, tx.Where("permit_id = ?", op.IntentPermitId.Int64), reason)
}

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
	last     *OutcomePost
	response outcome.Response
	postedAt time.Time
	next     int64
}

func (o OutcomeOffer) lockStep(tx *gorm.DB, id int64) (OutcomeOffer, error) {
	var live OutcomeOffer
	err := openOutcomes(tx).Where("permit_id = ? AND step_number = ?", id, o.StepNumber).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("review_digest = ? AND terms_digest = ?", o.ReviewDigest, o.TermsDigest).Where(map[string]any{"observation": o.Observation}).Take(&live).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && (live.StartedBy == nil || live.StartedSession == nil) {
		err = errFleetClaimLost
	}
	return live, err
}

// Confirmation has committed. Neither an SQL session nor a standing lease
// spans the bounded stream scan.
func (api *Api) driveOutcome(ctx context.Context, id int64, act bool) error {
	db := api.RDB.DB(ctx)
	var s outcomeStep
	if act && !api.OutcomePreview {
		return fleetErr(OutcomePreviewOff, OutcomePreviewOff)
	}
	if act && !api.IntentActing || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	now := fleetTimestamp(db)
	q := openOutcomes(db).Where("permit_id = ?", id)
	if act {
		q = q.Where("lease_until > ? AND expires_at > ?", now, now)
	}
	res := q.Session(&gorm.Session{}).Limit(1).Find(&s.OutcomeOffer)
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	r, err := outcome.ParseReview([]byte(s.Review), s.ReviewDigest)
	if err != nil || r.Tenant != s.TenantId || !api.OutcomeApproved(r.Spec.ProfileVersion) || s.StartedBy == nil || s.StartedSession == nil {
		return errFleetClaimLost
	}
	r.Baseline.ReportedAt = r.Baseline.ReportedAt.UTC()
	s.review = r
	t, err := r.Target()
	if err != nil {
		return err
	}
	var prev outcome.Answer
	// Never let a legacy permit repin the head and skip intervening edits.
	if s.Observation == nil || !outcome.Decode(*s.Observation, &prev) || len(prev.Rows) != 1 ||
		!prev.Complete || prev.Position.Generation.IsZero() || prev.Rows[0].Window.High == nil {
		return db.Transaction(func(tx *gorm.DB) error {
			return CloseOutcomePermits(tx, openOutcomes(tx).Where("permit_id = ?", id), string(outcome.ResetRequired))
		})
	}
	t.Window = prev.Rows[0].Window
	if err := s.loadHistory(db); err != nil {
		return err
	}
	if s.last != nil {
		t.Response = &s.response
		s.response.AppliedAt, _, err = s.ack(db)
		if err != nil {
			return err
		}
	}
	// A complete read covers the deadline only if it began that late.
	// The clock after the locks below still governs expiry and freshness.
	readAt, err := fleetDBNow(db)
	if err != nil {
		return err
	}
	a := api.OutcomeObserver(ctx, outcome.Batch{Epoch: r.Epoch, After: prev.Position, Targets: []outcome.Target{t}})
	var d outcome.Decision
	err = db.Transaction(func(tx *gorm.DB) error {
		live, err := s.lockStep(tx, id)
		if err != nil {
			return err
		}
		s.OutcomeOffer = live
		if err := lockDeviceConfiguration(ctx, tx, uint(r.Incarnation)); err != nil {
			return err
		}
		d, err = s.judge(tx, a, readAt)
		if err != nil {
			return err
		}
		if d.Action == outcome.Refuse {
			return CloseOutcomePermits(tx, openOutcomes(tx).Where("permit_id = ?", id), d.Reason)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The response sweep can retire a stale step too. Leave the permit
	// transaction before taking the operation fence, as a post does the reverse.
	s.next = d.Next
	op, err := api.fleetOperationByToken(ctx, s.stepToken())
	if err != nil {
		return err
	}
	if op != nil {
		if !outcomeWave(op) || op.IntentPermitId.Int64 != id {
			return errFleetClaimLost
		}
		if op.Dispatch == FleetDispatchAborted {
			// A person's abort already closed the permit in fleetControl.
			// An expired plan (or interrupted cleanup) only spent the token.
			return s.advance(db)
		}
		intent, err := fleetIntentFrom(op.Intent)
		if err != nil {
			return err
		}
		if op.Dispatch == FleetDispatchPaused || d.Action != outcome.Step || intent.Value == nil || *intent.Value != strconv.FormatInt(d.Next, 10) {
			aborted, err := api.abortFleetOperation(ctx, op.Token, "intent:"+s.Token, false)
			if err != nil || aborted == nil {
				return err
			}
			return s.advance(db)
		}
	}
	if act && a.Complete && d.Action == outcome.Step {
		return api.runOutcomeStep(ctx, &s)
	}
	return nil
}

func (s *outcomeStep) stepToken() string {
	return fmt.Sprintf("outcome-%d-%d", *s.PermitId, s.StepNumber+1)
}

func (s *outcomeStep) advance(db *gorm.DB) error {
	return openOutcomes(db).Where("permit_id = ? AND step_number = ?", s.PermitId, s.StepNumber).Update("step_number", s.StepNumber+1).Error
}

func (s *outcomeStep) loadHistory(db *gorm.DB) error {
	r := &s.review
	var rows []OutcomePost
	// Include the last older post, or enough recent charges to refuse.
	err := db.Where("incarnation = ? AND config_key = ?", r.Incarnation, r.Spec.ConfigKey).Order("posted_at DESC").Limit(int(r.Spec.MaxPosts) + 1).Find(&rows).Error
	if err != nil {
		return err
	}
	for i, p := range slices.Backward(rows) {
		post := outcome.Post{At: p.PostedAt, From: p.Before, To: p.After}
		if p.PermitId == *s.PermitId {
			if p.AppliedAt != nil {
				post.AppliedAt = *p.AppliedAt
			}
			if i == 0 {
				s.last = &p
				s.response = outcome.Response{Post: post, BeforeReading: p.BeforeReading, Rising: p.Rising, Progress: p.Progress}
				f := &r.Baseline
				// Posts store the raw device digest. A step changes configuration,
				// but cannot change the profile activation the person reviewed.
				f.Digest = OutcomeActivation(*f) + "#" + p.Digest
				f.Revision, f.Value, f.KeyGeneration = p.Revision, p.After, p.KeyGeneration
			}
		}
		s.history = append(s.history, post)
	}
	return nil
}

// Read the immutable verdicts, not just the latest projection. Repeat under
// the configuration lock before committing a cursor or another setting.
func (s *outcomeStep) ack(db *gorm.DB) (time.Time, string, error) {
	p := s.last
	if p == nil {
		p = baselineRevision(s.review.Baseline)
	}
	var state DeviceConfigurationState
	if err := db.Where("device_id = ?", p.Incarnation).Limit(1).Find(&state).Error; err != nil {
		return time.Time{}, "", err
	}
	return outcomeAck(db, &state, p)
}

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

func (s *outcomeStep) judge(tx *gorm.DB, a outcome.Answer, readAt time.Time) (outcome.Decision, error) {
	refuse := func(code string) outcome.Decision { return outcome.Decision{Action: outcome.Refuse, Reason: code} }
	if a.Reason == outcome.ResetRequired {
		return refuse(string(a.Reason)), nil
	}
	// A rejected own post also invalidates the observation snapshot.
	// Preserve the immutable refusal reason before checking that snapshot.
	if s.last != nil {
		applied, code, err := s.ack(tx)
		if err != nil || code != "" {
			return refuse(code), err
		}
		if !applied.Equal(s.response.AppliedAt) {
			// A report arrived during the scan. Replay from the old cursor.
			return outcome.Decision{Action: outcome.Wait}, nil
		}
		s.history[len(s.history)-1].AppliedAt = applied
	}
	var row outcome.Result
	complete := a.Complete && len(a.Rows) == 1
	if complete {
		row = a.Rows[0]
		if row.Reason == outcome.TargetChanged {
			return refuse(string(row.Reason)), nil
		}
		if row.Reason == outcome.Unavailable {
			return refuse(string(outcome.BaselineChanged)), nil
		}
		f := &s.review.Baseline
		row.ReportedAt = row.ReportedAt.UTC()
		if row.Incarnation != f.Incarnation || row.Generation != f.Generation ||
			row.Digest != "" && OutcomeActivation(row.Facts) != OutcomeActivation(*f) {
			return refuse(string(outcome.TargetChanged)), nil
		}
		if s.last != nil {
			f.ReportStatus, f.ReportRevision, f.ReportDigest, f.ReportedAt = row.ReportStatus, row.ReportRevision, row.ReportDigest, row.ReportedAt
		}
		if row.Facts != *f {
			return refuse(string(outcome.BaselineChanged)), nil
		}
		complete = row.Reason == ""
	}
	if s.last == nil && complete {
		applied, code, err := s.ack(tx)
		if err != nil || code != "" || applied.IsZero() {
			return refuse(string(outcome.BaselineChanged)), err
		}
	}
	now, err := fleetDBNow(tx)
	if err != nil || !now.Before(s.ExpiresAt) || s.LeaseUntil != nil && !now.Before(*s.LeaseUntil) {
		return refuse(IntentExecutionExpired), err
	}
	if s.last != nil && (s.response.AppliedAt.After(now) || row.ReportRevision == s.last.Revision && row.ReportedAt.After(now)) {
		// Replay from the same cursor when the database clock catches up.
		return outcome.Decision{Action: outcome.Wait, Reason: "TIME"}, nil
	}
	s.evidence.BaselineAppliedAt = s.review.Baseline.AppliedAt()
	fields := map[string]any{}
	if complete {
		wire, err := json.Marshal(a)
		if err != nil {
			return outcome.Decision{}, err
		}
		s.Observation = new(string(wire))
		fields["observation"] = s.Observation
		s.evidence = row.Window.Evidence(row.AppliedAt())
	}
	d := s.decision(now)
	if p := s.last; p != nil {
		resp := &s.response
		if resp.Conflict != "" {
			d = refuse(resp.Conflict)
		}
		if !resp.AppliedAt.IsZero() {
			if p.AppliedAt == nil || p.Progress != resp.Progress {
				if err := tx.Model(p).Where("line_id = ?", p.LineId).Updates(map[string]any{"applied_at": resp.AppliedAt, "progress": resp.Progress}).Error; err != nil {
					return d, err
				}
			}
			if !resp.Progress && d.Action != outcome.Refuse {
				if complete && !readAt.Before(resp.Deadline(s.review.Rule())) {
					d = refuse("PROGRESS")
				} else if d.Action == outcome.Step {
					d = outcome.Decision{Action: outcome.Wait, Reason: "PROGRESS"}
				}
			}
		}
	}
	if row.Window.Conflict != nil && d.Action != outcome.Refuse {
		d = refuse("CONFLICT")
	}
	if d.Action != outcome.Refuse {
		if last := cmp.Or(s.CompleteAt, s.StartedAt); last == nil || now.Sub(*last) >= 30*time.Minute {
			d = refuse(string(outcome.Unavailable))
		} else if complete && s.evidence.FreshReadings(s.review.Rule(), now) && (d.Action != outcome.Wait || slices.Contains([]string{"SETTLE", "STREAK", "INTERVAL", "APPLIED", "PROGRESS"}, d.Reason)) {
			fields["complete_at"] = now
		}
	}
	return d, tx.Model(&s.OutcomeOffer).Where("permit_id = ?", s.PermitId).Updates(fields).Error
}

func (s *outcomeStep) decision(now time.Time) outcome.Decision {
	if s.last == nil {
		return outcome.FirstStep(s.review.Rule(), s.review.Baseline.Value, s.evidence, s.history, now)
	}
	s.response.Observe(s.review.Rule(), s.evidence, now)
	return outcome.Evaluate(s.review.Rule(), s.review.Baseline.Value, s.evidence, s.history, now)
}

func (s *outcomeStep) evaluate(db *gorm.DB) (outcome.Decision, error) {
	now, err := fleetDBNow(db)
	if err != nil || s.LeaseUntil == nil || !now.Before(*s.LeaseUntil) || !now.Before(s.ExpiresAt) || now.Before(s.postedAt) {
		return outcome.Decision{}, errors.Join(errFleetClaimLost, err)
	}
	return s.decision(now), nil
}

func (api *Api) runOutcomeStep(ctx context.Context, s *outcomeStep) error {
	one, settle := int32(1), int32(intentWaveSettleSeconds)
	req := &FleetOperationCreateRequest{Token: s.stepToken(), Name: "Outcome step", Kind: FleetKindConfigSet, outcome: &s.OutcomeOffer,
		DeviceTokens: []string{s.review.Spec.DeviceToken}, ConfigSet: &FleetConfigSetIntent{Key: s.review.Spec.ConfigKey, ValueType: "LONG", Value: new(strconv.FormatInt(s.next, 10))},
		Safety: FleetSafetyRequest{MaxPostsPerSecond: &one, FailureThreshold: &one, AmbiguityThreshold: &one, SettleDeadlineSeconds: &settle}}
	op, err := api.CreateFleetOperation(ctx, req, "intent:"+s.Token)
	if err != nil {
		return err
	}
	if op.Dispatch == FleetDispatchReady {
		if _, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, FleetApprover{Name: *s.StartedBy, Session: *s.StartedSession, Authorities: intentStartAuthorities, outcome: &s.OutcomeOffer}); err != nil {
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

// Offer, Start and post hold the activation stable through commit. Pin the
// profile and type before the device, in the order used by a reassignment.
func pinOutcomeProfile(tx *gorm.DB, r outcome.Review, id uint) bool {
	profile, _, _ := strings.Cut(r.Spec.ProfileVersion, "@")
	var p DeviceProfile
	var dev Device
	return uint64(id) == r.Incarnation && tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("token = ?", profile).Take(&p).Error == nil &&
		tx.Select("device_type_id").First(&dev, id).Error == nil && pinDeviceTypeProfile(tx, dev.DeviceTypeId, &p.ID) == nil
}

func (api *Api) pinOutcome(tx *gorm.DB, s *outcomeStep, id uint) error {
	r := s.review
	if !pinOutcomeProfile(tx, r, id) ||
		AdmitUnit(tx, id, uint(r.Generation)) != nil || api.outcomeParent(tx, id) != "" {
		return errFleetClaimLost
	}
	return nil
}

func (api *Api) outcomeGate(tx *gorm.DB, s *outcomeStep, op *FleetOperation, l *FleetOperationLine, id uint, lease FleetLease) error {
	r := s.review
	intent, err := fleetIntentFrom(op.Intent)
	if err != nil || op.Token != s.stepToken() || intent.Unset || intent.Reverse || l.ReversesLineId.Valid || intent.ValueType != "LONG" || intent.Key != r.Spec.ConfigKey ||
		intent.Value == nil || *intent.Value != strconv.FormatInt(s.next, 10) || l.TargetKey != r.Spec.DeviceToken || !l.TargetIncarnation.Valid || l.TargetIncarnation.Int64 != int64(id) ||
		l.IntentPermitId != op.IntentPermitId || op.TargetCount != 1 || op.Grantee != *s.StartedBy {
		return errFleetClaimLost
	}
	live, err := s.lockStep(tx, l.IntentPermitId.Int64)
	if err != nil {
		return err
	}
	if live.PermitId == nil || *live.PermitId != lease.outcomePermit || *live.StartedBy != lease.Grantee ||
		*live.StartedSession != lease.outcomeSession || lease.outcomeSession == "" {
		return errFleetClaimLost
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
	if s.last != nil {
		applied, code, err := s.ack(tx)
		if err != nil || code != "" || !applied.Equal(s.response.AppliedAt) || !s.response.Progress {
			return errFleetClaimLost
		}
	}
	s.OutcomeOffer = live
	d, err := s.evaluate(tx)
	if err != nil || d.Action != outcome.Step || d.Next != s.next {
		return errFleetClaimLost
	}
	return nil
}

func (s *outcomeStep) charge(tx *gorm.DB, line uint, rev *DeviceConfigurationRevision, generation int64, lease FleetLease) error {
	if rev == nil || generation <= 0 || rev.Revision <= s.review.Baseline.Revision {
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
		StepNumber: s.StepNumber + 1, Digest: rev.Digest, KeyGeneration: generation,
		BeforeReading: s.evidence.Readings[1].Value, Rising: s.evidence.Readings[1].Value < s.review.Spec.Low,
		Before: s.review.Baseline.Value, After: s.next, Revision: rev.Revision, PostedAt: claimed.PostedAt.Time}).Error; err != nil {
		return err
	}
	if err := s.advance(tx); err != nil {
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
