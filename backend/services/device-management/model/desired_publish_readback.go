// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go/jetstream"
	"gorm.io/gorm"
)

// SweepDesiredPublishObligations reads each physical store, including rows for
// tenants that no longer resolve to a serving placement. Only proof can mutate
// the pinned row in that store, and no broker call holds a database connection.
func (api *Api) SweepDesiredPublishObligations(ctx context.Context, broker *messaging.NatsManager) error {
	if !routeExclusionEnabled {
		return nil
	}
	if broker == nil {
		return errors.New("desired publish readback has no broker")
	}
	nc := broker.Conn()
	if nc == nil || !nc.IsConnected() {
		return errors.New("desired publish readback broker is disconnected")
	}
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	var failed error
	for _, db := range api.RDB.EvidenceStores() {
		var tenants []string
		err := db.WithContext(core.WithSystemContext(ctx)).Model(&desiredPublishObligation{}).
			Where("route = ? AND NOT cleared", RouteDesiredConfiguration).
			Distinct().Order("tenant_id").Pluck("tenant_id", &tenants).Error
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		_, err = core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
			return recoverDesiredPublishes(db.WithContext(ctx), tenant, js, broker.Microservice.InstanceId)
		})
		failed = errors.Join(failed, err)
	}
	return failed
}

func recoverDesiredPublishes(db *gorm.DB, tenant string, js jetstream.JetStream, instance string) error {
	const batchSize = 32
	var after string
	var failed error
	for {
		rows, err := listPendingDesiredPublishObligations(db, tenant, after, batchSize)
		if err != nil {
			return errors.Join(failed, err)
		}
		for _, row := range rows {
			_, err := cleanupDesiredPublishObligation(db, row, func(ctx context.Context, pinned desiredPublishObligation) (bool, error) {
				return readDesiredPublishProof(ctx, js, instance, pinned)
			})
			if err != nil && !errors.Is(err, errControlDeferred) {
				failed = errors.Join(failed, err)
			}
			after = row.AttemptID
		}
		if len(rows) < batchSize {
			return failed
		}
	}
}

func readDesiredPublishProof(ctx context.Context, js jetstream.JetStream, instance string, row desiredPublishObligation) (bool, error) {
	if err := errors.Join(core.ValidateToken(row.TenantId), core.ValidateToken(row.DeviceToken)); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, desiredHandoffWindow)
	defer cancel()
	name := messaging.StreamName(instance, streams.DeviceDesired)
	subject := messaging.DeviceScopedSubject(instance, row.TenantId, streams.DeviceDesired, row.DeviceToken)
	if row.GatewaySubject != "" || row.FrameHash != "" {
		gateway, _, ok := messaging.ParseGatewayChildSubject(row.GatewaySubject, messaging.SegmentDesired)
		if !ok || row.FrameHash == "" || !messaging.MatchesGatewayDesiredSubject(row.GatewaySubject, instance, row.TenantId, gateway, row.DeviceToken) {
			return false, errControlDeferred
		}
		name = messaging.StreamName(instance, streams.GatewayDesired)
		subject = row.GatewaySubject
	}
	stream, err := js.Stream(ctx, name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info := stream.CachedInfo()
	if info.Config.Name != name {
		return false, errControlDeferred
	}
	// Search only this device's retained history, up to the observed stream
	// head. A later publish can neither substitute for nor hide a retained proof.
	for seq := max(info.State.FirstSeq, 1); seq <= info.State.LastSeq; {
		msg, err := stream.GetMsg(ctx, seq, jetstream.WithGetMsgSubject(subject))
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if msg.Subject != subject || msg.Sequence < seq || msg.Sequence > info.State.LastSeq {
			return false, errControlDeferred
		}
		if msg.Header.Get(messaging.HeaderCorrelationID) == row.AttemptID {
			if row.GatewaySubject != "" {
				if ConfigurationDigest(msg.Data) == row.FrameHash {
					route, _, err := ota.DecodeGatewayDesired(msg.Data)
					return err == nil && route.AttemptID == row.AttemptID, nil
				}
				seq = msg.Sequence + 1
				continue
			}
			frame, err := ota.DecodeConfigRevision(msg.Data)
			if err != nil {
				return false, nil
			}
			expected, err := ota.EncodeConfigRevision(row.Revision, row.Digest, frame.Document)
			return err == nil && bytes.Equal(msg.Data, expected), nil
		}
		seq = msg.Sequence + 1
	}
	return false, nil
}
