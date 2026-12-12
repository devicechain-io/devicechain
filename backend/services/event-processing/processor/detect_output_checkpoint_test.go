// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOracleBaselineCheckpointsBeyondOnePublishBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fx := outputFixture{tenants: []string{"acme"}, devices: 1, rulesPerTenant: 1, firePeriod: 1}
		w := &slowWriter{inner: &lockedRecorder{}}
		w.delay.Store(int64(6 * time.Second))
		stats := latencyStatStore{inner: newSqliteRuleStatStore(t, nil), rtt: time.Second}
		r := newOutputRig(t, outputRigSpec{fx: fx, broker: w, stats: stats, variant: oracleBaseline})

		// Two publishes, plus two inline stats writes, exceed the 10s budget in total.
		const inputs = 3
		r.run(t, fx.messages(t, inputs, r.log))
		require.Equal(t, 1, r.checkpoints)
		require.Greater(t, r.checkpointTime, r.rp.checkpointTimeout())
		require.Equal(t, uint64(inputs), r.rp.committedSeq)
		events := r.log.snapshot()
		require.Contains(t, events, outputEvent{kind: evInputAck, seq: inputs})
		v := judgeOutput(fx, inputs, events)
		require.True(t, v.clean(), "%s", v)
		require.Equal(t, 2, v.published)
		require.Equal(t, v.published, v.stats)
	})
}

func TestOutputCheckpointReportsStageAndCause(t *testing.T) {
	fx := outputFixture{tenants: []string{"acme"}, devices: 1, rulesPerTenant: 1, firePeriod: 1}
	newRig := func(t *testing.T, variant outputVariant, broker messaging.MessageWriter) (*outputRig, *gorm.DB) {
		t.Helper()
		snaps := newSqliteSnapshotManager(t)
		r := newOutputRig(t, outputRigSpec{fx: fx, broker: broker, snapshots: snaps, variant: variant})
		for _, m := range fx.messages(t, 2, r.log) {
			r.rp.handle(m)
		}
		return r, snaps.Database
	}

	for _, variant := range []outputVariant{oracleBaseline, variantProduction} {
		t.Run("publish/"+variant.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &slowWriter{inner: &lockedRecorder{}}
				w.delay.Store(int64(hang))
				r, _ := newRig(t, variant, w)
				err := r.checkpointResult(t.Context())
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, ": publish:")
				require.Equal(t, r.rp.checkpointTimeout(), r.checkpointTime)
				require.Zero(t, r.rp.committedSeq)
				require.Empty(t, r.log.snapshot())
			})
		})
	}

	t.Run("save", func(t *testing.T) {
		r, db := newRig(t, oracleBaseline, nil)
		refused := errors.New("snapshot write refused")
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:refuse_snapshot", func(tx *gorm.DB) {
			_ = tx.AddError(refused)
		}))
		err := r.checkpointResult(t.Context())
		require.ErrorIs(t, err, refused)
		require.ErrorContains(t, err, ": save:")
		require.Zero(t, r.rp.committedSeq)
		require.NotContains(t, r.log.snapshot(), outputEvent{kind: evInputAck, seq: 2})
	})

	t.Run("ack", func(t *testing.T) {
		r, _ := newRig(t, oracleBaseline, nil)
		r.rp.pendingAcks = append(r.rp.pendingAcks, messaging.Message{})
		err := r.checkpointResult(t.Context())
		require.ErrorIs(t, err, messaging.ErrNotAckFloorMessage)
		require.ErrorContains(t, err, ": ack:")
		require.Equal(t, uint64(2), r.rp.committedSeq)
		require.NotContains(t, r.log.snapshot(), outputEvent{kind: evInputAck, seq: 2})
	})
}
