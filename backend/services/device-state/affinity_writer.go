// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-device-state/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/nats-io/nats.go"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errAffinityBucketGap = errors.New("unexplained projection bucket gap")

type affinityBucketCheckpoint struct {
	RoutingVersion int `gorm:"primaryKey"`
	Bucket         int `gorm:"primaryKey"`
	StreamSeq      uint64
	UpdatedAt      time.Time
}

func (affinityBucketCheckpoint) TableName() string { return "projection_affinity_bucket_checkpoints" }

// AuditExempt: the checkpoint is instance-wide writer bookkeeping with no tenant, advanced in
// every bucket transaction; the audit journal would refuse it for naming no tenant.
func (affinityBucketCheckpoint) AuditExempt() bool { return true }

type affinityBucketFence interface {
	MutateTenant(context.Context, *gorm.DB, affinity.Lease, string, func(*gorm.DB) error) error
}

type affinityBucketWriter struct {
	api     *model.Api
	fence   affinityBucketFence
	js      nats.JetStreamContext
	feed    messaging.ProjectionFeed
	created time.Time
}

func ackAffinityDelivery(ctx context.Context, msg *nats.Msg) error {
	return msg.AckSync(nats.Context(ctx))
}

// apply is shared by a delivery's first attempt and every retry. Its ack
// callback runs after the transaction so an unconfirmed ack can replay safely.
func (w *affinityBucketWriter) apply(ctx context.Context, lease affinity.Lease, msg *nats.Msg,
	ack func(context.Context, *nats.Msg) error) error {
	metadata, err := msg.Metadata()
	if err != nil {
		return err
	}
	seq := metadata.Sequence.Stream
	if metadata.Stream != w.feed.Stream || metadata.Consumer != w.feed.Durable || seq == 0 || seq > math.MaxInt64 {
		return fmt.Errorf("invalid projection bucket delivery for %s/%s", w.feed.Stream, w.feed.Durable)
	}
	tenantCtx, tenant, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
	if !ok || msg.Subject != strings.Replace(w.feed.Filter, ".*.", "."+tenant+".", 1) {
		return fmt.Errorf("invalid projection bucket subject %q", msg.Subject)
	}
	position, err := affinity.RelayPosition(msg.Header)
	if err != nil {
		return err
	}
	if position.Seq > math.MaxInt64 || position.Index > math.MaxInt32 {
		return fmt.Errorf("projection source coordinates out of range for %s/%d", w.feed.Stream, seq)
	}
	event, err := resolvedevent.UnmarshalResolvedEvent(msg.Data)
	if err != nil {
		return err
	}
	bucket, err := affinity.Bucket(tenant, event.SourceDeviceToken)
	if err != nil {
		return err
	}
	if bucket != lease.Bucket || w.feed.Durable != fmt.Sprintf("state-projection-v1-b%02d", bucket) {
		return fmt.Errorf("projection bucket %s received a member for bucket %d", w.feed.Stream, bucket)
	}
	update, err := processor.ProjectionUpdateForEvent(tenant, event)
	if err != nil {
		return err
	}
	err = w.fence.MutateTenant(ctx, w.api.RDB.DB(ctx), lease, tenant, func(tx *gorm.DB) error {
		var checkpoint affinityBucketCheckpoint
		if err := tx.Where("routing_version = ? AND bucket = ?", lease.RoutingVersion, bucket).Limit(1).Find(&checkpoint).Error; err != nil {
			return err
		}
		if seq <= checkpoint.StreamSeq {
			return nil
		}
		for missing := checkpoint.StreamSeq + 1; missing < seq; missing++ {
			if err := w.explainGap(ctx, missing); err != nil {
				return err
			}
		}
		if err := w.applyLiveMember(tenantCtx, tx.WithContext(tenantCtx), bucket, seq, metadata.Timestamp, msg, position, update); err != nil {
			return err
		}

		checkpoint = affinityBucketCheckpoint{RoutingVersion: lease.RoutingVersion, Bucket: bucket, StreamSeq: seq, UpdatedAt: tx.NowFunc()}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "routing_version"}, {Name: "bucket"}},
			DoUpdates: clause.AssignmentColumns([]string{"stream_seq", "updated_at"}),
		}).Create(&checkpoint).Error
	})
	if err != nil {
		return err
	}
	return ack(ctx, msg)
}

func (w *affinityBucketWriter) explainGap(ctx context.Context, sequence uint64) error {
	stored, err := w.js.GetMsg(w.feed.Stream, sequence, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return w.requireErasureProof(ctx, sequence)
	}
	if err != nil {
		return err
	}
	tenant, marker := strings.CutPrefix(stored.Subject, strings.TrimSuffix(messaging.ProjectionBucketFenceFilter(w.feed), "*"))
	if marker && len(stored.Data) == 0 && core.ValidateToken(tenant) == nil {
		return nil
	}
	return fmt.Errorf("%w on %s at %d: delivery still exists", errAffinityBucketGap, w.feed.Stream, sequence)
}

func (w *affinityBucketWriter) requireErasureProof(ctx context.Context, sequence uint64) error {
	erased, err := messaging.ProjectionSourcePurged(ctx, w.js, w.feed, w.created, sequence)
	if err != nil {
		return err
	}
	if !erased {
		return fmt.Errorf("%w on %s at %d: no erasure proof", errAffinityBucketGap, w.feed.Stream, sequence)
	}
	return nil
}

func (w *affinityBucketWriter) applyLiveMember(ctx context.Context, tx *gorm.DB, bucket int, seq uint64, timestamp time.Time, msg *nats.Msg,
	position affinity.RelayMember, update model.ProjectionUpdate) error {
	stored, err := w.js.GetMsg(w.feed.Stream, seq, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return w.requireErasureProof(ctx, seq)
	}
	if err != nil {
		return err
	}
	storedPosition, err := affinity.RelayPosition(stored.Header)
	if err != nil || storedPosition != position || stored.Subject != msg.Subject ||
		!stored.Time.Equal(timestamp) || !bytes.Equal(stored.Data, msg.Data) {
		return fmt.Errorf("projection bucket %s delivery %d no longer matches its stored record", w.feed.Stream, seq)
	}

	var existing affinity.SourceDedupRow
	found := tx.Where("source_stream = ? AND source_seq = ? AND member_index = ?", position.Source, position.Seq, position.Index).
		Limit(1).Find(&existing)
	if found.Error != nil || found.RowsAffected > 0 {
		return found.Error
	}
	if err := w.api.MergeProjectionBatchTx(tx, []model.ProjectionUpdate{update}); err != nil {
		if errors.Is(err, rdb.ErrTenantPurged) {
			return nil
		}
		return err
	}
	// apply already refused coordinates outside the ledger's bigint and integer columns;
	// the bound is restated where the values are narrowed.
	if position.Seq > math.MaxInt64 || position.Index > math.MaxInt32 {
		return fmt.Errorf("projection source coordinates out of range for %s/%d", w.feed.Stream, seq)
	}
	return tx.Create(&affinity.SourceDedupRow{
		SourceStream: position.Source, SourceSeq: int64(position.Seq), MemberIndex: int(position.Index),
		TenantId: update.Tenant, RoutingVersion: affinity.RoutingVersion, Bucket: bucket, AppliedAt: tx.NowFunc(),
	}).Error
}
