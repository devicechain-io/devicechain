// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Validation runs after the initial eligibility check and before the tenant lock.
type retryBarrier func(context.Context) error

func (wait retryBarrier) ValidateEnqueueBatch(ctx context.Context, _ []string, _ string, _ []byte) ([]BatchDeviceRefusal, map[string]uint64, error) {
	return nil, identitiesOf(deviceTokens(6)), wait(ctx)
}

func TestRetryRechecksCoverageAfterValidation(t *testing.T) {
	f := newRetryFixture(t)
	f.api.BatchValidator = retryBarrier(func(context.Context) error {
		f.api.BatchValidator = f.gate
		_, err := f.retry("winner", false, false, "pump-0002")
		return err
	})
	batch, err := f.retry("loser", false, false, "pump-0002")
	wantCode(t, err, RejectRetryNotEligible)
	require.Nil(t, batch)
	require.Len(t, commandsOf(t, f.api, f.ctx, "winner"), 1)
}

func TestRetryInsertConflictChecksWinner(t *testing.T) {
	for _, parent := range []string{"", "other", "fleet-reboot"} {
		t.Run("parent="+parent, func(t *testing.T) {
			f := newRetryFixture(t)
			db := f.api.RDB.DB(f.ctx)
			winner := &CommandBatch{Name: "reboot", TargetKind: BatchTargetDeviceList.String(),
				RetryOf: sql.NullString{String: parent, Valid: parent != ""}}
			winner.TenantId, winner.Token = "A", "contested"
			// Insert after both replay probes, just before ON CONFLICT.
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:win_retry", func(tx *gorm.DB) {
				if tx.Statement.Table == "command_batches" && tx.Statement.Dest != winner {
					tx.AddError(tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).Create(withOriginClass(winner)).Error)
				}
			}))
			got, err := f.retry(winner.Token, false, false, "pump-0002")
			require.NotZero(t, winner.ID)
			if parent == f.original.Token {
				require.NoError(t, err)
				require.NotNil(t, got)
				require.Equal(t, winner.ID, got.ID)
			} else {
				wantCode(t, err, RejectRetryTokenInUse)
				require.Nil(t, got)
			}
			var count int64
			require.NoError(t, db.Model(&Command{}).Where("batch_id = ?", winner.ID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}
