// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const (
	CodeActuationOff            = "INTENT_ACTUATION_OFF"
	CodeShadowDwell             = "SHADOW_DWELL_TOO_SHORT"
	CodeStaleEvidence           = "STALE_SHADOW_EVIDENCE"
	CodeVersionMismatch         = "INTENT_VERSION_MISMATCH"
	CodeInvalidStanding         = "INVALID_STANDING"
	CodeUnknownAuthors          = "INTENT_DRAFT_AUTHORS_UNKNOWN"
	CodePromotionDigestMismatch = "APPROVAL_DIGEST_MISMATCH"
)

// Current intent values are constant. The 24-hour floor covers their full value cycle.
const promotionDwell = 24 * time.Hour

// PromotionSubject pins the compiled publication and the exact observation and cohort.
// The spec digest covers the key, typed value, target, and per-intent limits.
type PromotionSubject struct {
	Tenant                                                      string
	IntentID                                                    uint
	Token                                                       string
	Owner, Publisher                                            string
	Authors                                                     []string
	Version                                                     int32
	Epoch                                                       int64
	PlanID                                                      uint
	ShadowSince                                                 time.Time
	PolicyGeneration                                            int64
	SpecDigest, CompilerBuild                                   string
	InputsDigest, ObservationDigest, PlanDigest, ContractDigest string
	Members                                                     []byte
	CohortSize                                                  int32
	RequiredApprovals                                           int32
	MaxDevicesPerWave                                           int32
	MaxWavesPerHour                                             int32
	MaxOpenWaves                                                int32
}

// PromotionEvidence is the digest-covered review record. Members are the exact encoded
// device IDs from the completed observation and stay in the area database.
type PromotionEvidence struct {
	Subject PromotionSubject
	Report  ShadowReport
}

type PromotionPreview struct {
	Digest   string
	Evidence PromotionEvidence
}

func promotionDigest(doc []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(doc)) }

// PreviewIntentActivation builds fresh evidence and requires the journal to cover the full
// 24-hour evidence window.
func (api *Api) PreviewIntentActivation(ctx context.Context, token string, version int32) (PromotionPreview, error) {
	var out PromotionPreview
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(_ context.Context, tx *gorm.DB) error {
		subject, from, to, err := api.promotionSubject(tx, tenant, token, version, false)
		if err != nil {
			return err
		}
		out, _, err = api.promotionPreview(tx, subject, from, to)
		return err
	})
	return out, err
}

func (api *Api) promotionSubject(db *gorm.DB, tenant, token string, version int32, lock bool) (PromotionSubject, time.Time, time.Time, error) {
	var subject PromotionSubject
	var from, to time.Time
	in, err := findIntent(db, tenant, token)
	if err != nil {
		return subject, from, to, err
	}
	if !in.PublishedVersion.Valid || in.PublishedVersion.Int32 != version {
		return subject, from, to, refuse(CodeVersionMismatch, "review requires the current published version")
	}
	policy, err := api.currentActuationPolicy(db, tenant)
	if err != nil {
		return subject, from, to, err
	}
	if !policy.Enabled {
		return subject, from, to, refuse(CodeActuationOff, "this tenant has not opted into intent promotion")
	}
	// A publication whose draft authors were not recorded cannot be reviewed however long it
	// has run, so this comes before the dwell and observation checks and names the remedy.
	v, err := versionOf(db, tenant, int64(in.ID), version)
	if err != nil {
		return subject, from, to, err
	}
	authors, err := in.authors(db, version)
	if err != nil {
		return subject, from, to, err
	}
	if authors == nil {
		return subject, from, to, refuse(CodeUnknownAuthors,
			"version %d did not record who wrote its draft (it predates author recording): edit the draft and publish again, then review the new version", version)
	}
	if in.Lifecycle != string(intent.LifecycleShadow) || !in.ShadowSince.Valid {
		return subject, from, to, refuse(CodeNotInState, "review requires a continuous SHADOW window")
	}
	now, err := api.dbNow(db)
	if err != nil {
		return subject, from, to, err
	}
	firstEnd := in.ShadowSince.Time.Add(promotionDwell)
	if now.Before(firstEnd) {
		return subject, from, to, refuse(CodeShadowDwell, "review requires at least 24 hours in SHADOW on this version and epoch")
	}

	var rt *IntentRuntime
	if lock {
		rt, err = rdb.LockPinned[IntentRuntime](db.Where("tenant_id = ?", tenant), in.ID, "SHARE")
	} else {
		rt = new(IntentRuntime)
		err = db.Where("tenant_id = ? AND intent_id = ?", tenant, in.ID).Take(rt).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return subject, from, to, refuse(CodeStaleEvidence, "the intent has no completed shadow observation")
	}
	if err != nil {
		return subject, from, to, err
	}
	if lock {
		now, err = api.dbNow(db)
		if err != nil {
			return subject, from, to, err
		}
	}
	spec, err := api.parseStored.read([]byte(v.Spec))
	if err != nil || spec.Value.Unset {
		return subject, from, to, refuse(CodeInvalidSpec, "review requires one declared typed configuration value")
	}
	digest, err := intent.SpecDigest(spec)
	if err != nil || digest != v.SpecDigest || v.CompilerBuild != intent.CompilerBuild {
		return subject, from, to, refuse(CodeStaleEvidence, "the published spec or compiler binding has changed")
	}
	freshFor := min(approval.MaxEvidenceAge, max(5*time.Minute,
		2*time.Duration(max(spec.Reconcile.MinIntervalSeconds, int64(rt.EffectiveIntervalSeconds)))*time.Second))
	if !rt.StatusEpoch.Valid || rt.StatusEpoch.Int64 != in.Epoch || rt.Health != string(intent.HealthOK) || rt.DiscardStreak != 0 ||
		!rt.LastPlanId.Valid || !rt.ObservedAt.Valid || rt.ObservedAt.Time.Before(firstEnd) ||
		rt.ObservedAt.Time.After(now) || !now.Before(rt.ObservedAt.Time.Add(freshFor)) {
		return subject, from, to, refuse(CodeStaleEvidence, "the current version needs a fresh completed observation after the dwell window")
	}
	if !rt.OwnerQualifies.Valid || !rt.OwnerQualifies.Bool {
		return subject, from, to, refuse(CodeInvalidStanding, "the latest evaluation did not confirm the intent owner's standing")
	}
	var plan IntentPlan
	err = db.Where("tenant_id = ? AND intent_id = ? AND id = ? AND version = ? AND epoch = ?",
		tenant, in.ID, rt.LastPlanId.Int64, version, in.Epoch).Take(&plan).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return subject, from, to, refuse(CodeStaleEvidence, "the current shadow plan is missing")
	}
	if err != nil {
		return subject, from, to, err
	}
	members, memberErr := intent.DecodeMemberSet(rt.LastMemberIds)
	bucket, err := intent.InstantBucket(spec, plan.EvaluatedAt)
	if err != nil {
		return subject, from, to, err
	}
	inputs, err := intent.InputsDigest(v.SpecDigest, plan.ObservationDigest, bucket, intent.CompilerBuild)
	if err != nil || plan.Mode != string(intent.LifecycleShadow) || plan.CompilerBuild != intent.CompilerBuild ||
		plan.InputsDigest != rt.LastInputsDigest || plan.InputsDigest != inputs || plan.EvaluatedAt.Before(in.ShadowSince.Time) ||
		plan.EvaluatedAt.After(rt.ObservedAt.Time) || plan.TargetRejectedCode != "" || plan.CeilingExceeded ||
		memberErr != nil || len(members) == 0 || len(members) != int(plan.TargetCount) || int64(len(members)) > spec.Ceiling.MaxDevices {
		return subject, from, to, refuse(CodeStaleEvidence, "the current plan does not prove a complete shadow observation of the cohort")
	}
	count := int64(len(members))
	required := approval.RequiredFloor(approval.Terms{Kind: approval.KindIntentStanding,
		Scope: approval.Scope{Count: count, MaxDevices: count}})
	subject = PromotionSubject{
		Tenant: tenant, IntentID: in.ID, Token: token, Owner: in.Owner, Publisher: v.PublishedBy, Version: version, Epoch: in.Epoch,
		Authors: authors, PlanID: plan.ID, ShadowSince: in.ShadowSince.Time.UTC(), PolicyGeneration: policy.Generation,
		SpecDigest: v.SpecDigest, CompilerBuild: v.CompilerBuild, InputsDigest: inputs, ObservationDigest: plan.ObservationDigest,
		PlanDigest: plan.PlanDigest, ContractDigest: plan.ContractDigest, Members: rt.LastMemberIds, CohortSize: plan.TargetCount,
		RequiredApprovals: int32(required), MaxDevicesPerWave: int32(min(50, count, spec.Reconcile.MaxLinesPerReconcile)),
		MaxWavesPerHour: 4, MaxOpenWaves: 1,
	}
	// Reports are half-open. Include the completion's own journal entries (and a
	// plan acquired at the same instant) by advancing one PostgreSQL timestamp tick.
	to = rt.ObservedAt.Time.UTC().Add(time.Microsecond)
	return subject, to.Add(-promotionDwell), to, nil
}

func (api *Api) promotionPreview(db *gorm.DB, subject PromotionSubject, from, to time.Time) (PromotionPreview, []byte, error) {
	// promotionSubject already verified the pinned plan's publication, compiler,
	// eligibility and evaluation time against this observation.
	report, err := api.readShadowReport(db, subject.Tenant, subject.Token, from, &to)
	if err != nil {
		return PromotionPreview{}, nil, err
	}
	if !report.From.Equal(from) || !report.To.Equal(to) {
		return PromotionPreview{}, nil, refuse(CodeStaleEvidence, "the full shadow report window is unavailable")
	}
	dwell := to.Sub(subject.ShadowSince).Seconds()
	report.ShadowDwellSeconds = &dwell
	evidence := PromotionEvidence{Subject: subject, Report: *report}
	doc, err := json.Marshal(evidence)
	if err != nil {
		return PromotionPreview{}, nil, err
	}
	return PromotionPreview{Digest: promotionDigest(doc), Evidence: evidence}, doc, nil
}
