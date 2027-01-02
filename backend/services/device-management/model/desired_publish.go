// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var desiredPublisherBootID = uuid.NewString()

type desiredAttemptKey struct{}

// DesiredConfigurationMessage frames a revision and carries its attempt ID
// when this publish was admitted with a durable obligation.
func DesiredConfigurationMessage(ctx context.Context, rev *DeviceConfigurationRevision) (messaging.Message, error) {
	body, err := ota.EncodeConfigRevision(rev.Revision, rev.Digest, rev.Document)
	msg := messaging.Message{Value: body}
	if attempt, _ := ctx.Value(desiredAttemptKey{}).(string); attempt != "" {
		msg = msg.WithCorrelationID(attempt)
	}
	return msg, err
}

func (api *Api) sendObligatedDesired(txCtx, publishCtx context.Context, token string, rev *DeviceConfigurationRevision) error {
	tenant, ok := core.TenantFromContext(txCtx)
	if !ok || tenant == "" || core.IsSystemContext(txCtx) || rev == nil {
		return errControlDeferred
	}
	placement := api.RDB.EvidencePlacementOf(txCtx)
	db := api.RDB.DB(controlFactContext(txCtx))
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return errControlDeferred
	}
	row := desiredPublishObligation{TenantId: tenant, AttemptID: uuid.NewString(), BootID: desiredPublisherBootID,
		PlacementGroup: int64(placement.Group), PlacementEpoch: int64(placement.Generation),
		DeviceToken: token, Revision: rev.Revision, Digest: rev.Digest}
	path, err := api.desiredRoute(db, row, rev.DeviceId)
	if err != nil {
		return err
	}
	if path.via != nil {
		path.via.delivery = true
	}
	opts := routeTxOptions(db)
	record := func(tx *gorm.DB) error {
		b, err := api.desiredHandoffBinding(tx, tenant, placement)
		if err != nil {
			return err
		}
		row.ErasureEpoch = b.epoch
		if err := path.check(tx, row, rev, false); err != nil {
			return err
		}
		if err := path.pin(api.GatewayDesiredInstance, &row, rev); err != nil {
			return err
		}
		return recordDesiredPublishObligation(tx, row)
	}
	// Dormant routes have no obligation ledger. Marked revisions still
	// enter the same deciding transaction, with the same publish deadline.
	if routeExclusionEnabled {
		if err := db.Transaction(record, opts...); err != nil {
			return err // An unknown commit must never authorize publication.
		}
		publishCtx = context.WithValue(publishCtx, desiredAttemptKey{}, row.AttemptID)
	} else {
		opts = fencedTxOptions(db, true)
	}

	outcome := DesiredNotSent
	err = db.Transaction(func(tx *gorm.DB) error {
		b, err := api.desiredHandoffBinding(tx, tenant, placement)
		if err != nil || routeExclusionEnabled && b.epoch != row.ErasureEpoch {
			return errors.Join(errControlDeferred, err)
		}
		if !attributeClaimsEnabled && rev.OutcomeSources != nil {
			active, err := api.readAttributeActivation(tx, placement, true)
			if err != nil || active.Verified {
				return errors.Join(errControlDeferred, err)
			}
		} else if err := api.requireShadowRoute(tx); err != nil {
			return err
		}
		var profile *DeviceProfile
		if rev.OutcomeSources != nil {
			if profile, err = pinPendingProfile(tx, rev); err != nil {
				return errors.Join(errControlDeferred, err)
			}
		}
		if err := path.check(tx, row, rev, true); err != nil {
			return err
		}
		attemptCtx := publishCtx
		var pending []int64
		if rev.OutcomeSources != nil {
			var until time.Time
			pending, until, err = api.lockOutcomeHandoff(tx, tenant, token, rev, b, profile)
			if err != nil {
				return err
			}
			if len(pending) != 0 {
				// The writer may wait for the broker. It must not send after the permit ended.
				var stop context.CancelFunc
				attemptCtx, stop = context.WithDeadline(attemptCtx, until)
				defer stop()
			}
		}
		if path.via != nil {
			attemptCtx = context.WithValue(attemptCtx, gatewayDeliveryKey{}, path.delivery)
		}
		outcome = api.DeviceDesiredPublisher.PublishDesiredConfiguration(attemptCtx, token, rev)
		if outcome == DesiredSentAndFlushed && len(pending) != 0 {
			res := tx.Model(&OutcomePost{}).Where("line_id IN ? AND handed_at IS NULL", pending).
				Update("handed_at", fleetTimestamp(tx))
			if res.Error != nil || res.RowsAffected != int64(len(pending)) {
				return errors.Join(errControlDeferred, res.Error)
			}
		}
		return nil
	}, opts...)
	if routeExclusionEnabled && (outcome == DesiredNotSent || outcome == DesiredSentAndFlushed) {
		clearCtx, cancel := context.WithTimeout(context.WithoutCancel(db.Statement.Context), desiredHandoffMargin)
		defer cancel()
		_, clearErr := clearDesiredPublishObligation(db.WithContext(clearCtx), row, outcome)
		return errors.Join(err, clearErr)
	}
	return err
}

func (api *Api) desiredHandoffBinding(tx *gorm.DB, tenant string, placement rdb.EvidencePlacement) (routeBinding, error) {
	if err := fenceDeviceRoute(tx, RouteDesiredConfiguration); err != nil {
		return routeBinding{}, err
	}
	if err := controljournal.LockCaptureFence(tx); err != nil {
		return routeBinding{}, err
	}
	now, err := controlClaimNow(tx)
	if err != nil {
		return routeBinding{}, err
	}
	b, err := readRouteBinding(tx, tenant, placement, now)
	if err == nil && (!b.known || api.RDB.EvidencePlacementOf(tx.Statement.Context) != placement) {
		err = errControlDeferred
	}
	return b, err
}

func checkDesiredTarget(tx *gorm.DB, token string, rev *DeviceConfigurationRevision, tenant string) error {
	var device Device
	revision := tx.Session(&gorm.Session{NewDB: true}).Model(&DeviceConfigurationRevision{}).Select("1").
		Where("tenant_id = ? AND id = ? AND device_id = ? AND revision = ? AND digest = ?",
			tenant, rev.ID, rev.DeviceId, rev.Revision, rev.Digest)
	return tx.Select("id").Where("tenant_id = ? AND id = ? AND token = ? AND disabled_at IS NULL", tenant, rev.DeviceId, token).
		Where("EXISTS (?)", revision).Take(&device).Error
}

// A carry still names the original charge. Validate its immutable revision,
// then check the current SHARED head even if a later revision has the same bytes.
func outcomeHandoffPosts(tx *gorm.DB, rev *DeviceConfigurationRevision) ([]OutcomePost, error) {
	keys, err := parseConfigurationDocument(rev.Document)
	if err != nil {
		return nil, err
	}
	var posts []OutcomePost
	for _, source := range rev.OutcomeSources {
		var p OutcomePost
		if err := tx.Where("line_id = ? AND incarnation = ? AND config_key = ? AND key_generation = ?",
			source.LineId, deviceIncarnationOf(rev.DeviceId), source.ConfigKey, source.KeyGeneration).Take(&p).Error; err != nil {
			return nil, err
		}
		gen, found, err := attributeGeneration(tx, rev.DeviceId, string(AttributeScopeShared), p.ConfigKey)
		if err != nil || !found || gen != p.KeyGeneration || p.KeyGeneration <= 0 || p.Revision > rev.Revision ||
			string(keys[p.ConfigKey]) != strconv.FormatInt(p.After, 10) {
			return nil, errors.Join(errControlDeferred, err)
		}
		origin := rev
		if p.Revision != rev.Revision {
			origin = &DeviceConfigurationRevision{}
			if err := tx.Where("device_id = ? AND revision = ?", rev.DeviceId, p.Revision).Take(origin).Error; err != nil {
				return nil, err
			}
		}
		if p.Digest != origin.Digest || !slices.Contains(origin.OutcomeSources, source) {
			return nil, errControlDeferred
		}
		posts = append(posts, p)
	}
	return posts, nil
}

// pinPendingProfile holds the device's profile and type until the first delivery of an outcome's
// setting is decided. They come before the device in the lock order. It returns nil when every
// source was handed over before.
func pinPendingProfile(tx *gorm.DB, rev *DeviceConfigurationRevision) (*DeviceProfile, error) {
	lines := make([]int64, 0, len(rev.OutcomeSources))
	for _, source := range rev.OutcomeSources {
		lines = append(lines, source.LineId)
	}
	var posts []OutcomePost
	if err := rdb.FindByKeys(tx, &posts, "line_id", lines); err != nil ||
		!slices.ContainsFunc(posts, func(p OutcomePost) bool { return p.HandedAt == nil }) {
		return nil, err
	}
	var dev Device
	if err := tx.Preload("DeviceType").First(&dev, rev.DeviceId).Error; err != nil {
		return nil, err
	}
	if dev.DeviceType == nil || dev.DeviceType.ProfileId == nil {
		return nil, gorm.ErrRecordNotFound
	}
	var p DeviceProfile
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).First(&p, *dev.DeviceType.ProfileId).Error; err != nil {
		return nil, err
	}
	return &p, pinDeviceTypeProfile(tx, dev.DeviceTypeId, &p.ID)
}

// The device SHARE lock pins the physical generation. The driver takes
// offer before configuration, so never wait for an offer in this direction.
// Stop takes those same offers in review order and waits through publication.
func (api *Api) lockOutcomeHandoff(tx *gorm.DB, tenant, token string, rev *DeviceConfigurationRevision, binding routeBinding, profile *DeviceProfile) ([]int64, time.Time, error) {
	var until time.Time
	if err := lockDeviceConfiguration(tx.Statement.Context, tx, rev.DeviceId); err != nil {
		return nil, until, err
	}
	head, err := latestConfigurationRevision(tx, rev.DeviceId)
	if err != nil || head == nil || head.ID != rev.ID || head.Revision != rev.Revision ||
		head.Digest != rev.Digest || head.Document != rev.Document || len(head.OutcomeSources) == 0 ||
		!slices.Equal(head.OutcomeSources, rev.OutcomeSources) {
		return nil, until, errors.Join(errControlDeferred, err)
	}
	posts, err := outcomeHandoffPosts(tx, head)
	if err != nil {
		return nil, until, err
	}
	byPermit := make(map[int64]OutcomePost, len(posts))
	for _, p := range posts {
		byPermit[p.PermitId] = p
	}
	if slices.ContainsFunc(posts, func(p OutcomePost) bool { return p.HandedAt == nil }) {
		if err := requireIntentPolicy(tx, tenant); err != nil {
			return nil, until, err
		}
	}
	// MaxConfigurationKeys bounds this single, globally ordered lock set.
	var offers []OutcomeOffer
	update := clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}
	if err := rdb.FindByKeys(tx.Clauses(update).Order("review_digest"), &offers, "permit_id", slices.Collect(maps.Keys(byPermit))); err != nil {
		return nil, until, errors.Join(errControlDeferred, err)
	}
	if len(offers) != len(posts) || len(byPermit) != len(posts) {
		return nil, until, errControlDeferred
	}
	var pending []int64
	var live []OutcomeOffer
	var rules []outcome.Review
	for _, o := range offers {
		p := byPermit[*o.PermitId]
		delete(byPermit, *o.PermitId)
		r, err := outcome.ParseReview([]byte(o.Review), o.ReviewDigest)
		if err != nil || r.Tenant != tenant || r.Token != o.Token || r.Version != o.Version ||
			(binding.epoch != 0 || !r.Epoch.IsZero()) && r.Epoch.UnixMicro() != binding.epoch ||
			r.Incarnation != uint64(rev.DeviceId) ||
			r.Spec.DeviceToken != token || r.Spec.ConfigKey != p.ConfigKey || p.PermitId == 0 || p.StepNumber <= 0 || p.StepNumber > o.StepNumber {
			return nil, until, errControlDeferred
		}
		if err := admitLockedUnit(tx, rev.DeviceId, uint(r.Generation)); err != nil {
			return nil, until, err
		}
		if p.HandedAt != nil {
			continue
		}
		if !api.IntentActing || !api.OutcomePreview || !api.OutcomeApproved(r.Spec.ProfileVersion) ||
			o.StartedBy == nil || o.StartedSession == nil || o.StepNumber != p.StepNumber {
			return nil, until, errControlDeferred
		}
		var slot IntentPermitDevice
		if err := tx.Clauses(clause.Locking{Strength: "SHARE", Options: "NOWAIT"}).
			Where("permit_id = ? AND device_id = ? AND incarnation = ? AND token = ? AND config_key = ?",
				p.PermitId, rev.DeviceId, p.Incarnation, token, p.ConfigKey).Take(&slot).Error; err != nil {
			return nil, until, errors.Join(errControlDeferred, err)
		}
		pending = append(pending, p.LineId)
		live = append(live, o)
		rules = append(rules, r)
	}
	if len(pending) != 0 {
		if err := checkPendingOutcomes(tx, rev.DeviceId, profile, rules); err != nil {
			return nil, until, errors.Join(errControlDeferred, err)
		}
		// The database judges the permits. Count what is left of them from before its answer.
		asked := time.Now()
		now, err := fleetDBNow(tx)
		if err != nil {
			return nil, until, err
		}
		for _, o := range live {
			if o.executionState(now) != IntentExecutionActive {
				return nil, until, errControlDeferred
			}
			for _, limit := range []time.Time{o.ExpiresAt, *o.LeaseUntil} {
				if end := asked.Add(limit.Sub(now)); until.IsZero() || end.Before(until) {
					until = end
				}
			}
		}
	}
	return pending, until, nil
}

// checkPendingOutcomes repeats the posting checks on the profile. Its limits or its active version
// can change between the post and the first delivery.
func checkPendingOutcomes(tx *gorm.DB, device uint, profile *DeviceProfile, reviews []outcome.Review) error {
	if profile == nil {
		return errControlDeferred
	}
	var dev Device
	if err := tx.Preload("DeviceType").First(&dev, device).Error; err != nil {
		return err
	}
	if dev.DeviceType == nil || !uintPtrEqual(dev.DeviceType.ProfileId, &profile.ID) {
		return ErrDeviceTypeMoved
	}
	activation, err := profileActivation(tx, profile)
	if err != nil {
		return err
	}
	for _, r := range reviews {
		if _, _, err := activeOutcomeProfile(tx, profile, r.Rule()); err != nil {
			return err
		}
		if activation != OutcomeActivation(r.Baseline) {
			return errControlDeferred
		}
	}
	return nil
}
