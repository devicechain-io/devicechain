// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Retain the statement and lock clauses, omitting data specific to a run.
type replacementDeleteTrace struct{ *sqlCapture }

func (replacementDeleteTrace) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

// Captured before the delete guard, at 50a92b9d9, then re-captured after deletes were
// pinned to the resolved ID, tenant and token (the row lock and the final DELETE carry the
// token and tenant predicates), then with the diagnostics clean-up: a delete takes the tenant quota row, if any,
// and queues stored files even with the Previews off. Compare all statements, including the device locks, in order. Line endings differ across checkouts.
//
//go:embed testdata/replacement_delete_dormant.txt
var dormantReplacementDelete string

func TestClaimsV20DMReplacementDeleteDormantPostgres(t *testing.T) {
	f := newPgFixture(t)
	// The subject is the switched-off build's statements, so its gates are switched off.
	enableAttributeClaims(t, false)
	enableRouteExclusion(t, false)
	require.Nil(t, f.api.Replacement)
	f.api.SessionKicker = nil
	d := seedReplacementDevice(t, f.api, f.ctx, "off")
	writer := NewApi(f.mgr)
	writer.Replacement = testBoundary{}
	op, err := writer.prepareUnit(f.ctx, d, "tech", nil, nil)
	require.NoError(t, err)

	_, trace := capturing(f.mgr.Database)
	f.mgr.Database = f.mgr.Database.Session(&gorm.Session{Logger: replacementDeleteTrace{trace}})
	logs := logSink.Capture(t)
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	_, err = f.api.ReplaceDevice(f.ctx, req, "tech", time.Now())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	_, err = f.api.ResumeReplacement(f.ctx, req, "tech", time.Now(), op.binding())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ErrorIs(t, f.api.RecoverReplacements(f.ctx), unitswap.ErrUnavailable)
	deleted, err := f.api.DeleteDevice(f.ctx, d.Token)
	require.NoError(t, err)
	require.True(t, deleted)
	require.Equal(t, strings.Fields(dormantReplacementDelete), strings.Fields(strings.Join(trace.statements, "\n")))
	require.Empty(t, logs.String())
}

// Park prepare with its INSERT still invisible. Even a connection defaulting to
// repeatable read must see that row after waiting on the device.
func TestClaimsV20DMReplacementDeleteWaitsPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "waiting")
	seedCredential(t, f.api, f.ctx, d.Token, "old", "original-"+f.tenant, true, nil)
	held, release := parkDeleteRace(t, f.api, f.ctx, "create", "prepare", func(tx *gorm.DB) bool {
		return tx.Statement.Table == "unit_replacements"
	})
	defer release()
	prepared := make(chan error, 1)
	var op UnitReplacement
	go func() {
		var err error
		op, err = f.api.prepareUnit(context.WithValue(f.ctx, deleteRaceRole{}, "prepare"), d, "tech", nil, nil)
		prepared <- err
	}()
	pid := deleteRacePID(t, f.ctx, held)
	db := f.mgr.DB(f.ctx)
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer conn.Exec("RESET default_transaction_isolation")
		deleter := NewApi(&rdb.RdbManager{Database: conn})
		deleter.Replacement = testBoundary{}
		done := make(chan error, 1)
		var deleted bool
		go func() {
			var err error
			deleted, err = deleter.DeleteDevice(f.ctx, d.Token)
			done <- err
		}()
		waitBlockedBy(t, db, pid, "%devices%FOR UPDATE%")
		release()
		require.NoError(t, <-prepared)
		require.ErrorIs(t, <-done, unitswap.ErrBlocked)
		require.False(t, deleted)
		return nil
	}))
	require.Zero(t, f.count(&PendingEntityDeletion{}))
	require.EqualValues(t, 1, f.count(&DeviceCredential{}))

	// A committed but unreleased swap still needs its owner. After recovery
	// the history alone must not prevent deletion.
	f.api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		if r.Generation != 0 && r.Owner == unitswap.Updates {
			return r, unitswap.ErrUnavailable
		}
		return r, nil
	}}
	result, err := f.api.ResumeReplacement(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now(), op.binding())
	require.NoError(t, err)
	require.Len(t, result.RetiredCredentials, 1)
	deleted, err := f.api.DeleteDevice(f.ctx, d.Token)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	require.False(t, deleted)
	f.api.Replacement = testBoundary{}
	require.NoError(t, f.api.RecoverReplacements(f.ctx))
	deleted, err = f.api.DeleteDevice(f.ctx, d.Token)
	require.NoError(t, err)
	require.True(t, deleted)
}

func TestClaimsV20DMReplacementDeleteRecoveryPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d, live := esimPostgresDevices(t, f.api, f.ctx)
	op, err := f.api.prepareUnit(f.ctx, d, "tech", nil, nil)
	require.NoError(t, err)
	other, err := f.api.prepareUnit(f.ctx, live, "tech", nil, nil)
	require.NoError(t, err)
	_, err = f.api.ResumeReplacement(f.ctx, &DeviceReplaceRequest{DeviceToken: live.Token}, "tech", time.Now(), op.binding())
	require.ErrorIs(t, err, gorm.ErrRecordNotFound, "a binding must still match the requested token")
	// A pod without the boundary can delete despite the outstanding operation.
	deleted, err := NewApi(f.mgr).DeleteDevice(f.ctx, d.Token)
	require.NoError(t, err)
	require.True(t, deleted)
	var calls []unitswap.Receipt
	f.api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		calls = append(calls, r)
		return r, nil
	}}
	require.NoError(t, f.api.RecoverReplacements(f.ctx))
	// A tenant that was never erased has a zero epoch; the database returns it in the local
	// zone, the prepared binding in UTC. Compare the instant, not the location pointer.
	for i := range calls {
		calls[i].Incarnation.Epoch = calls[i].Incarnation.Epoch.UTC()
	}
	require.Equal(t, []unitswap.Receipt{
		unitswap.NewReceipt(other.binding(), unitswap.Commands, 0),
		unitswap.NewReceipt(other.binding(), unitswap.Updates, 0),
	}, calls)
	calls = nil
	fresh := recreateDeviceAfterTokenQuarantine(t, f.api, f.ctx, &DeviceCreateRequest{Token: d.Token, DeviceTypeToken: "modem"})
	require.NotEqual(t, d.ID, fresh.ID)
	cred := seedCredential(t, f.api, f.ctx, fresh.Token, "successor", "successor-"+f.tenant, true, nil)
	require.NoError(t, f.api.RecoverReplacements(f.ctx))
	// Also exercise a driver that read the outbox before deletion.
	require.ErrorIs(t, f.api.exchangeUnit(f.ctx, op), gorm.ErrRecordNotFound)
	require.Empty(t, calls)
	var stored UnitReplacement
	require.NoError(t, operationRow(f.mgr.DB(f.ctx), op.binding()).Take(&stored).Error)
	require.Nil(t, stored.CommandsClosed)
	require.Nil(t, stored.UpdatesClosed)
	require.Nil(t, stored.Generation)

	// A retry must not even queue on the successor's row.
	holder, _ := holdDeviceRow(t, f.api, f.ctx, fresh.ID)
	requireNotBlockedBy(t, f.mgr.DB(f.ctx), unitBackend(t, holder), "%devices%", func() error {
		_, err := f.api.ResumeReplacement(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now(), op.binding())
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return fmt.Errorf("expected missing original, got %v", err)
	}, "resume on a reused token")
	require.NoError(t, holder.Rollback().Error)
	var saved DeviceCredential
	require.NoError(t, f.mgr.DB(f.ctx).Take(&saved, cred.ID).Error)
	require.True(t, saved.Enabled)
	require.Equal(t, fresh.ID, saved.DeviceId)
	require.Zero(t, f.count(&DeviceReplacement{}))
}

type deletingBoundary struct {
	testBoundary
	onDrain   func()
	qualified bool
}

func (b *deletingBoundary) Drain(context.Context, unitswap.Binding, string, control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	b.onDrain()
	return nil, nil
}

func (b *deletingBoundary) Qualify(*gorm.DB, unitswap.Binding, control.PolicyStamp) error {
	b.qualified = true
	return nil
}

// Delete on either side of the last close and inside drain. A call already
// issued may return, but there must be no next call against the old binding.
func TestClaimsV20DMReplacementDeleteDuringExchangePostgres(t *testing.T) {
	for _, stage := range []string{unitswap.Commands, unitswap.Updates, "drain"} {
		t.Run(stage, func(t *testing.T) {
			f := newPgFixture(t)
			replacementFixture(t, f)
			d, _ := esimPostgresDevices(t, f.api, f.ctx)
			var fresh *Device
			step := func(name string) {
				require.Nil(t, fresh, "unexpected call after deletion: %s", name)
				if name == stage {
					ok, err := NewApi(f.mgr).DeleteDevice(f.ctx, d.Token)
					require.NoError(t, err)
					require.True(t, ok)
					fresh = recreateDeviceAfterTokenQuarantine(t, f.api, f.ctx, &DeviceCreateRequest{Token: d.Token, DeviceTypeToken: "modem"})
				}
			}
			b := &deletingBoundary{onDrain: func() { step("drain") }}
			b.reply = func(r unitswap.Receipt) (unitswap.Receipt, error) {
				step(r.Owner)
				return r, nil
			}
			f.api.Replacement = b
			result, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now())
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			require.Nil(t, result)
			require.NotNil(t, fresh)
			require.NotEqual(t, d.ID, fresh.ID)
			require.False(t, b.qualified)
			require.Zero(t, f.count(&DeviceReplacement{}))
			require.Zero(t, f.count(&DeviceCredential{}))
			require.NoError(t, f.api.RecoverReplacements(f.ctx))
		})
	}
}
