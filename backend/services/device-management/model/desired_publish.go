// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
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
	if err := db.Transaction(func(tx *gorm.DB) error {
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
	}, opts...); err != nil {
		return err // An unknown commit must never authorize publication.
	}

	outcome := DesiredNotSent
	err = db.Transaction(func(tx *gorm.DB) error {
		b, err := api.desiredHandoffBinding(tx, tenant, placement)
		if err != nil || b.epoch != row.ErasureEpoch {
			return errors.Join(errControlDeferred, err)
		}
		if err := api.requireShadowRoute(tx); err != nil {
			return err
		}
		if err := path.check(tx, row, rev, true); err != nil {
			return err
		}
		attemptCtx := context.WithValue(publishCtx, desiredAttemptKey{}, row.AttemptID)
		if path.via != nil {
			attemptCtx = context.WithValue(attemptCtx, gatewayDeliveryKey{}, path.delivery)
		}
		outcome = api.DeviceDesiredPublisher.PublishDesiredConfiguration(attemptCtx, token, rev)
		return nil
	}, opts...)
	if outcome == DesiredNotSent || outcome == DesiredSentAndFlushed {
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
