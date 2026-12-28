// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

// Publish freezes the intent's draft as a new version and puts the intent in SHADOW, when the
// draft's digest is still draftDigest. Rollback re-publishes an earlier version as a new one.
// Both run in two phases (Api):
//
//   - Phase A, with no transaction open, under the per-tenant in-pod admission slot and
//     PublishDeadline: PhaseA decides from the intent, its overlap candidates and
//     device-management's answers.
//   - Phase B, one short lifecycle transaction with no remote call: the intent and the candidate
//     group are re-read under the tenant lock and must be what Phase A decided over (else
//     CONFLICT), the observed-devices quota is checked, and the version, the intent's new state
//     and the event are written together.
func (api *Api) Publish(ctx context.Context, token, draftDigest, actor string) (*Intent, error) {
	return api.publish(ctx, OpPublish, token, 0, draftDigest, actor)
}

// Rollback re-publishes version as the intent's next version. It is allowed from SHADOW only;
// the draft is left as it is.
func (api *Api) Rollback(ctx context.Context, token string, version int32, actor string) (*Intent, error) {
	return api.publish(ctx, OpRollback, token, version, "", actor)
}

// phaseAView is what Phase A read about the intent; Phase B requires it unchanged.
type phaseAView struct {
	id          uint
	epoch       int64
	lifecycle   string
	draftDigest sql.NullString
}

func viewOf(in *Intent) phaseAView {
	return phaseAView{id: in.ID, epoch: in.Epoch, lifecycle: in.Lifecycle, draftDigest: in.DraftDigest}
}

func (api *Api) publish(ctx context.Context, op Op, token string, rollbackTo int32, draftDigest, actor string) (*Intent, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkActor(actor); err != nil {
		return nil, err
	}
	release, err := api.admission.Enter(tenant)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := WithPublishDeadline(ctx)
	defer cancel()

	// ---- Phase A: read, then decide with no transaction open.
	policy := api.admissionSnapshot()
	db := api.RDB.DB(ctx)
	in, err := findIntent(db, tenant, token)
	if err != nil {
		return nil, err
	}
	if _, err := Transition(intent.Lifecycle(in.Lifecycle), op); err != nil {
		return nil, err
	}
	seen := viewOf(in)
	spec, expected := []byte(in.DraftSpec.String), draftDigest
	if op == OpRollback {
		v, err := versionOf(db, tenant, int64(in.ID), rollbackTo)
		if err != nil {
			return nil, err
		}
		spec, expected = []byte(v.Spec), v.SpecDigest
	}
	publishedDigest, err := publishedDigestOf(db, in)
	if err != nil {
		return nil, err
	}
	var candidates []Candidate
	if s, perr := policy.parse(spec); perr == nil {
		// An unparseable spec needs no candidates: PhaseA refuses it INVALID_SPEC first.
		if candidates, err = candidateGroup(db, tenant, s.Point.ConfigKey, string(s.Class)); err != nil {
			return nil, err
		}
	}
	prep, err := phaseA(ctx, Request{
		Intent: Draft{IntentID: int64(in.ID), Token: in.Token, Lifecycle: intent.Lifecycle(in.Lifecycle),
			Spec: spec, PublishedDigest: publishedDigest},
		ExpectedDraftDigest: expected,
		Candidates:          candidates,
	}, api.Seam, api.Rulings, policy, api.parseStored)
	if err != nil {
		return nil, err
	}
	if api.betweenPhases != nil {
		api.betweenPhases()
	}

	// ---- Phase B: re-read under the lock, then write.
	var out *Intent
	err = api.writeAdmitted(ctx, tenant, policy, func(tx *gorm.DB, now time.Time) error {
		cur, err := findIntent(tx, tenant, token)
		if err != nil {
			return err
		}
		if viewOf(cur) != seen {
			return refuse(CodeConflict, "intent %s changed while its publish was being decided; re-read it and publish again", token)
		}
		if prep.Idempotent {
			out = cur
			return nil
		}
		out = cur
		return api.commitPublish(tx, now, cur, op, rollbackTo, prep, actor)
	})
	if err != nil {
		return nil, err
	}
	if in.PublishedVersion.Valid { // it replaced a version that may be acting
		api.stopActing(ctx, tenant, token)
	}
	return out, nil
}

// commitPublish is Phase B's write: with the tenant lock held and cur re-read, it checks that the
// candidates Phase A decided over are still what they were and that the observed-devices budget
// holds, then writes the version, the intent's new state and the event. cur ends as stored.
func (api *Api) commitPublish(tx *gorm.DB, now time.Time, cur *Intent, op Op, rollbackTo int32, prep Prepared, actor string) error {
	tenant := cur.TenantId
	group, err := candidateGroup(tx, tenant, prep.Spec.Point.ConfigKey, string(prep.Spec.Class))
	if err != nil {
		return err
	}
	if !SnapshotOf(group, int64(cur.ID)).Equal(prep.Candidates) {
		return refuse(CodeConflict, "another intent on the same key and class changed while this publish was being decided; publish again")
	}
	quota, err := quotaEntries(tx, tenant)
	if err != nil {
		return err
	}
	if err := api.parseStored.checkObservedDevices(quota, int64(cur.ID), prep.Spec); err != nil {
		return err
	}
	outcome, err := Transition(intent.Lifecycle(cur.Lifecycle), op)
	if err != nil {
		return err
	}
	authors, err := cur.authors(tx, 0)
	if err != nil {
		return err
	}
	// A publish freezes the draft's authors with the version, so the next draft starts with
	// none. A rollback leaves the draft and its unpublished work as they were.
	draftAuthors := []string{}
	if op == OpRollback {
		draftAuthors = authors
		sourceAuthors, err := cur.authors(tx, rollbackTo)
		if err != nil {
			return err
		}
		if authors == nil || sourceAuthors == nil {
			authors = nil
		} else {
			// Two known-empty sets merge to empty, never to unknown.
			merged := append(slices.Clone(authors), sourceAuthors...)
			slices.Sort(merged)
			authors = append([]string{}, slices.Compact(merged)...)
		}
	}
	v, err := insertVersion(tx, cur, prep, encodeAuthors(authors), actor, now)
	if err != nil {
		return err
	}
	set := map[string]any{
		"lifecycle": string(outcome.To), "epoch": cur.Epoch + 1, "published_version": v,
		"shadow_since": now, "state_changed_by": actor, "state_changed_at": now, "updated_at": now,
	}
	if err := casUpdate(tx, cur, set); err != nil {
		return err
	}
	// After the update: moving the published version clears the stored authors.
	if err := cur.saveDraftAuthors(tx, draftAuthors); err != nil {
		return err
	}
	if err := tx.Where("tenant_id = ? AND id = ?", tenant, cur.ID).Take(cur).Error; err != nil {
		return err
	}
	return recordEvent(tx, cur, outcome.Event, actor, now, sql.NullInt32{Int32: v, Valid: true}, nil)
}

// versionOf loads one published version of an intent, or NOT_FOUND.
func versionOf(db *gorm.DB, tenant string, intentID int64, version int32) (*IntentVersion, error) {
	var rows []IntentVersion
	if err := db.Where("tenant_id = ? AND intent_id = ? AND version = ?", tenant, intentID, version).
		Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, refuse(CodeNotInState, "the intent has no version %d to roll back to", version)
	}
	return &rows[0], nil
}

// publishedDigestOf is the spec digest of the intent's current published version, or "".
func publishedDigestOf(db *gorm.DB, in *Intent) (string, error) {
	if !in.PublishedVersion.Valid {
		return "", nil
	}
	v, err := versionOf(db, in.TenantId, int64(in.ID), in.PublishedVersion.Int32)
	if err != nil {
		return "", fmt.Errorf("intent %s names published version %d, which cannot be read: %w", in.Token, in.PublishedVersion.Int32, err)
	}
	return v.SpecDigest, nil
}

// versionKey is one (intent, version) pair.
type versionKey struct {
	IntentId int64
	Version  int32
}

// candidateGroup loads the observing intents on (pointKey, class) with their
// current published specs in one query. Retired history does not participate
// in the overlap decision or its snapshot.
func candidateGroup(db *gorm.DB, tenant, pointKey, class string) ([]Candidate, error) {
	var out []Candidate
	if err := db.Model(&Intent{}).
		Select("intents.id AS intent_id, intents.token, intents.lifecycle, v.version AS published_version, v.spec AS published_spec").
		Joins(`JOIN intent_versions v ON v.tenant_id = intents.tenant_id
			AND v.intent_id = intents.id AND v.version = intents.published_version`).
		Where("intents.tenant_id = ? AND intents.lifecycle IN ?", tenant, observingLifecycles).
		Where("v.point_key = ? AND v.class = ?", pointKey, class).
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// specsOf loads the spec of every named (intent, version).
func specsOf(db *gorm.DB, tenant string, want map[versionKey]Intent) (map[versionKey][]byte, error) {
	out := map[versionKey][]byte{}
	if len(want) == 0 {
		return out, nil
	}
	pairs := make([][]any, 0, len(want))
	for k := range want {
		pairs = append(pairs, []any{k.IntentId, k.Version})
	}
	var rows []IntentVersion
	if err := db.Where("tenant_id = ? AND (intent_id, version) IN ?", tenant, pairs).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[versionKey{r.IntentId, r.Version}] = []byte(r.Spec)
	}
	for k := range want {
		if _, ok := out[k]; !ok {
			return nil, fmt.Errorf("intent %d names published version %d, which does not exist", k.IntentId, k.Version)
		}
	}
	return out, nil
}

// quotaEntries is every intent of the tenant that counts against the observed-devices budget,
// with its current published spec.
func quotaEntries(db *gorm.DB, tenant string) ([]QuotaEntry, error) {
	var intents []Intent
	if err := db.Where("tenant_id = ? AND lifecycle IN ? AND published_version IS NOT NULL", tenant, observingLifecycles).
		Find(&intents).Error; err != nil {
		return nil, err
	}
	want := map[versionKey]Intent{}
	for _, in := range intents {
		want[versionKey{int64(in.ID), in.PublishedVersion.Int32}] = in
	}
	specs, err := specsOf(db, tenant, want)
	if err != nil {
		return nil, err
	}
	out := make([]QuotaEntry, 0, len(want))
	for k, in := range want {
		out = append(out, QuotaEntry{IntentID: k.IntentId, Token: in.Token, Lifecycle: intent.Lifecycle(in.Lifecycle),
			PublishedSpec: specs[k]})
	}
	return out, nil
}

// insertVersion freezes prep as the intent's next version and returns its number.
func insertVersion(tx *gorm.DB, in *Intent, prep Prepared, authors sql.NullString, actor string, now time.Time) (int32, error) {
	var latest sql.NullInt32
	if err := tx.Model(&IntentVersion{}).Select("max(version)").
		Where("tenant_id = ? AND intent_id = ?", in.TenantId, int64(in.ID)).Scan(&latest).Error; err != nil {
		return 0, err
	}
	if latest.Int32 == math.MaxInt32 {
		return 0, fmt.Errorf("intent %s has no version number left", in.Token)
	}
	if prep.Spec.Target.GroupVersion > math.MaxInt32 {
		return 0, refuse(CodeInvalidSpec, "group version %d does not fit the stored version column", prep.Spec.Target.GroupVersion)
	}
	canonical, err := intent.Canonical(prep.Spec)
	if err != nil {
		return 0, refuse(CodeInvalidSpec, "%v", err)
	}
	v := IntentVersion{
		CreatedAt: now, TenantId: in.TenantId, IntentId: int64(in.ID), Version: latest.Int32 + 1,
		Spec: string(canonical), SpecDigest: prep.SpecDigest, SpecSchema: intent.SpecSchema,
		CompilerBuild: intent.CompilerBuild, GroupToken: prep.Spec.Target.GroupToken,
		GroupVersion: int32(prep.Spec.Target.GroupVersion), PointKey: prep.Spec.Point.ConfigKey,
		Class: string(prep.Spec.Class), PublishedBy: actor,
	}
	if err := tx.Create(&v).Error; err != nil {
		return 0, err
	}
	row := intentAuthorship{TenantId: in.TenantId, IntentId: int64(in.ID), Version: v.Version, Authors: authors}
	if err := tx.Create(&row).Error; err != nil {
		return 0, err
	}
	return v.Version, nil
}
