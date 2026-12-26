// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type testBoundary struct {
	mqtt5Open      bool
	reply          func(unitswap.Receipt) (unitswap.Receipt, error)
	clear          func(unitswap.Binding) error
	drain, qualify error
}

func (f testBoundary) Exchange(_ context.Context, owner string, b unitswap.Binding, g uint) (unitswap.Receipt, error) {
	ack := unitswap.NewReceipt(b, owner, g)
	if f.reply != nil {
		return f.reply(ack)
	}
	return ack, nil
}
func (f testBoundary) Admit(*gorm.DB) (control.PolicyStamp, error) {
	return control.PolicyStamp{Epoch: 1, Revision: 1}, nil
}
func (f testBoundary) Drain(context.Context, unitswap.Binding, string, control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	return nil, f.drain
}
func (f testBoundary) ClearMQTT(_ context.Context, b unitswap.Binding, _ string, _ func(context.Context) error) error {
	if f.clear != nil {
		return f.clear(b)
	}
	return nil
}
func (f testBoundary) ClosedRoutes(*gorm.DB, string, bool) (bool, bool, error) {
	return false, !f.mqtt5Open, nil
}
func (f testBoundary) Qualify(*gorm.DB, unitswap.Binding, control.PolicyStamp) error {
	return f.qualify
}

func TestReplacementOffSkipsRouteSQL(t *testing.T) {
	api, ctx := replacementTestApi(t)
	d := seedReplacementDevice(t, api, ctx, "off")
	api.Replacement = nil
	stmts := countQueries(t, api)
	_, err := api.prepareUnit(ctx, d, "operator", nil, nil)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.Empty(t, stmts.taken())
}

// A gateway signs in with its own credential, so it is replaceable. Its children are
// separate units and replacing it must not touch them.
func TestReplacingGatewayLeavesChildUnits(t *testing.T) {
	api, ctx := replacementTestApi(t)
	api.Replacement = testBoundary{}
	gw := seedReplacementDevice(t, api, ctx, "gateway")
	child := seedReplacementDevice(t, api, ctx, "child")
	seedCredential(t, api, ctx, gw.Token, "gw-old", "old-gateway-0123456789abcdefgh", true, nil)
	kept := seedCredential(t, api, ctx, child.Token, "child-cred", "child-unit-0123456789abcdefgh", true, nil)
	_, err := api.AssignDeviceGateway(ctx, child.Token, gw.Token)
	require.NoError(t, err)

	result, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: gw.Token}, "tech", time.Now())
	require.NoError(t, err)
	require.Equal(t, gw.ID, result.Replacement.DeviceId)

	db := api.RDB.DB(ctx)
	var generation uint
	require.NoError(t, db.Unscoped().Model(&DeviceReplacement{}).Select("COALESCE(MAX(id), 0)").
		Where("device_id = ?", child.ID).Scan(&generation).Error)
	require.Zero(t, generation)
	var saved Device
	require.NoError(t, db.Take(&saved, child.ID).Error)
	require.NotNil(t, saved.GatewayId)
	require.Equal(t, gw.ID, *saved.GatewayId)
	require.NoError(t, db.Take(&kept, kept.ID).Error)
	require.True(t, kept.Enabled)
}

func TestReplacementRechecksFenceAfterMQTTClearance(t *testing.T) {
	api, ctx := replacementTestApi(t)
	d := seedReplacementDevice(t, api, ctx, "dozer")
	seedCredential(t, api, ctx, d.Token, "old", "old-unit-0123456789abcdefghij", true, nil)
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	db := api.RDB.DB(ctx)
	unexpected := errors.New("qualification ran after the operation changed")
	var binding unitswap.Binding
	api.Replacement = testBoundary{qualify: unexpected, clear: func(b unitswap.Binding) error {
		binding = b
		return operationRow(db, b).Update("operation", "different").Error
	}}
	result, err := api.ReplaceDevice(ctx, req, "tech", time.Now())
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, result)
	require.NoError(t, db.Model(&UnitReplacement{}).Where("operation = ?", "different").
		Update("operation", binding.Operation).Error)
	proofs := 0
	api.Replacement = testBoundary{clear: func(b unitswap.Binding) error {
		proofs++
		require.Equal(t, binding, b)
		return nil
	}}
	_, err = api.ResumeReplacement(ctx, req, "tech", time.Now(), binding)
	require.NoError(t, err)
	require.Equal(t, 1, proofs)
	// A retry after commit returns the recorded swap and proves nothing again.
	again, err := api.ResumeReplacement(ctx, req, "tech", time.Now(), binding)
	require.NoError(t, err)
	require.NotNil(t, again.Replacement)
	require.Nil(t, again.NewCredential)
	require.Equal(t, 1, proofs)
}

func TestReplacementRecoveryAndAcknowledgements(t *testing.T) {
	api, ctx := replacementTestApi(t)
	d := seedReplacementDevice(t, api, ctx, "dozer")
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	swap := func() (*DeviceReplaceResult, error) { return api.ReplaceDevice(ctx, req, "tech", time.Now()) }
	admit := func(gen uint) error {
		return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error { return AdmitUnit(tx, d.ID, gen) })
	}
	api.Replacement = nil
	_, err := swap()
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.NoError(t, admit(0))
	var first unitswap.Receipt
	api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		if r.Owner == unitswap.Updates {
			return unitswap.Receipt{}, unitswap.ErrUnavailable
		}
		first = r
		return r, nil
	}}
	_, err = swap()
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ErrorIs(t, admit(0), unitswap.ErrBlocked)
	_, err = swap()
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	var op UnitReplacement
	require.NoError(t, operationRow(api.RDB.DB(ctx), first.Binding).Take(&op).Error)
	require.NotNil(t, op.CommandsClosed)
	require.Nil(t, op.UpdatesClosed)
	require.Nil(t, op.Generation)
	// A restarted coordinator only resends the missing owner request.
	restarted := NewApi(api.RDB)
	restarted.DeviceSecretKey = api.DeviceSecretKey
	restarted.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		require.Equal(t, unitswap.Updates, r.Owner)
		return r, nil
	}}
	require.NoError(t, restarted.RecoverReplacements(ctx))
	retry := func() (*DeviceReplaceResult, error) {
		return restarted.ResumeReplacement(ctx, req, "tech", time.Now(), first.Binding)
	}
	for _, fail := range []testBoundary{{drain: unitswap.ErrBlocked}, {qualify: unitswap.ErrBlocked}} {
		restarted.Replacement = fail
		_, err = retry()
		require.ErrorIs(t, err, unitswap.ErrBlocked)
		require.ErrorIs(t, admit(0), unitswap.ErrBlocked)
	}
	var releaseAttempts int
	restarted.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		releaseAttempts++
		require.Positive(t, r.Generation)
		if r.Owner == unitswap.Commands {
			return unitswap.Receipt{}, unitswap.ErrUnavailable
		}
		return r, nil
	}}
	result, err := retry()
	require.NoError(t, err)
	gen := result.Replacement.ID
	require.Positive(t, gen)
	require.ErrorIs(t, admit(gen), unitswap.ErrBlocked)
	replayed, err := retry()
	require.NoError(t, err)
	require.Equal(t, gen, replayed.Replacement.ID)
	require.Nil(t, replayed.NewCredential)
	require.Equal(t, 3, releaseAttempts, "replay must resend only the missing release")
	restarted.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		require.Equal(t, unitswap.Commands, r.Owner)
		require.Equal(t, gen, r.Generation)
		return r, nil
	}}
	require.NoError(t, restarted.RecoverReplacements(ctx))
	require.NoError(t, admit(gen))
	require.ErrorIs(t, admit(0), unitswap.ErrBlocked)

	// During B -> C inject the actual durable reply from A -> B.
	api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		if r.Owner == unitswap.Commands {
			return first, nil
		}
		return r, nil
	}}
	_, err = swap()
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	var next UnitReplacement
	require.NoError(t, api.RDB.DB(ctx).Where("expected = ?", gen).Take(&next).Error)
	require.NotEqual(t, first.Operation, next.Operation)
	require.Nil(t, next.CommandsClosed)
	require.Nil(t, next.Generation)
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&DeviceReplacement{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestCommandUnitSnapshot(t *testing.T) {
	api, ctx := replacementTestApi(t)
	schemaDB := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, schemaDB.AutoMigrate(&DeviceProfile{}, &DeviceProfileVersion{}))
	d := seedReplacementDevice(t, api, ctx, "dozer")
	seedReplacementDevice(t, api, core.WithTenant(context.Background(), "other"), "foreign")
	for _, id := range []uint{0, 17, 39} {
		if id != 0 {
			journal := DeviceReplacement{ID: id, DeviceId: d.ID, RetiredCredentialTokens: []byte("[]")}
			require.NoError(t, api.RDB.DB(ctx).Create(&journal).Error)
			require.NoError(t, api.RDB.DB(ctx).Delete(&journal).Error)
		}
		rows, err := api.CommandUnits(ctx, []string{d.Token, "foreign", "missing"}, "reboot", nil)
		require.NoError(t, err)
		require.True(t, rows[0].Allowed)
		require.NotNil(t, rows[0].Unit)
		require.Equal(t, unitswap.ResolvedUnit{Tenant: "acme", DeviceID: d.ID, Generation: id, Anchors: []string{}}, *rows[0].Unit)
		for _, row := range rows[1:] {
			require.False(t, row.Allowed)
			require.Equal(t, RejectDeviceNotFound, row.Code)
			require.Nil(t, row.Unit)
		}
	}
	require.NoError(t, schemaDB.Migrator().DropTable(&DeviceReplacement{}))
	rows, err := api.CommandUnits(ctx, []string{d.Token}, "reboot", nil)
	require.Error(t, err)
	require.Nil(t, rows)
	api.Replacement = nil
	_, err = api.CommandUnits(ctx, []string{d.Token}, "reboot", nil)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
}

// A resume is only as good as the receipt it carries: a binding of another swap of the same
// device, or of another tenant epoch, must not finish this one.
func TestResumeRequiresTheReceiptBoundToThisSwap(t *testing.T) {
	api, ctx := replacementTestApi(t)
	d := seedReplacementDevice(t, api, ctx, "grader")
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	var first unitswap.Receipt
	api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		if r.Owner == unitswap.Updates {
			return unitswap.Receipt{}, unitswap.ErrUnavailable
		}
		first = r
		return r, nil
	}}
	_, err := api.ReplaceDevice(ctx, req, "tech", time.Now())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	api.Replacement = testBoundary{}
	resume := func(b unitswap.Binding) error {
		_, err := api.ResumeReplacement(ctx, req, "tech", time.Now(), b)
		return err
	}
	wrongNext := first.Binding
	wrongNext.Next++
	require.Error(t, resume(wrongNext), "another swap's generation must not match this one")
	wrongEpoch := first.Binding
	wrongEpoch.Incarnation.Epoch = wrongEpoch.Incarnation.Epoch.Add(time.Second)
	require.ErrorIs(t, resume(wrongEpoch), unitswap.ErrBlocked)
	require.NoError(t, resume(first.Binding))
}

// The recovery task of any replica asks the same owners as a running swap. Whichever records an
// answer first, the other must go on.
func TestReplacementGoesOnWhenRecoveryRecordsAnAnswerFirst(t *testing.T) {
	api, ctx := replacementTestApi(t)
	d := seedReplacementDevice(t, api, ctx, "dozer")
	other := NewApi(api.RDB)
	other.Replacement = testBoundary{}
	raced := map[string]bool{}
	api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		if step := fmt.Sprintf("%s %t", r.Owner, r.Generation != 0); !raced[step] {
			raced[step] = true
			require.NoError(t, other.RecoverReplacements(ctx))
		}
		return r, nil
	}}
	result, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now())
	require.NoError(t, err)
	require.Len(t, raced, 4, "both owners, close and release")
	var op UnitReplacement
	require.NoError(t, api.RDB.DB(ctx).Take(&op).Error)
	require.Equal(t, result.Replacement.ID, *op.Generation)
	require.NotNil(t, op.UpdatesReleased)

	// A row that is no longer this operation still refuses.
	op.CommandsReleased, op.UpdatesReleased = nil, nil
	require.NoError(t, api.RDB.DB(ctx).Model(&UnitReplacement{}).Where("operation = ?", op.Operation).Update("generation", nil).Error)
	require.ErrorIs(t, api.exchangeUnit(ctx, op), unitswap.ErrBlocked)
}
