// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

type bulkValidator struct {
	incarnation uint64
	err         error
	calls       int
}

func (v *bulkValidator) ValidateEnqueue(context.Context, string, string, []byte) ([]string, uint64, error) {
	v.calls++
	return nil, v.incarnation, v.err
}

func bulkFixture(t *testing.T) (*Api, *bulkValidator, context.Context, BulkCommandRequest) {
	t.Helper()
	api := newTestApi(t)
	api.RDB.Microservice = &core.Microservice{InstanceId: "inst"}
	require.NoError(t, NewBulkCommandReceiptsSchema().Migrate(api.RDB.Database))
	require.NoError(t, NewBulkCommandReceiptsSchema().Migrate(api.RDB.Database), "the migration can run again")
	v := &bulkValidator{incarnation: 17}
	api.EnqueueValidator = v
	peer := &auth.Claims{TokenType: auth.TokenTypeService, Username: auth.FleetCommandsCaller}
	peer.Subject = auth.FleetCommandsCaller
	payload := `{"level":3}`
	return api, v, auth.WithClaims(gateCtx("A"), peer), BulkCommandRequest{
		BulkCommandOperation: BulkCommandOperation{SourceInstance: "inst", OperationID: 4}, LineID: 9,
		ChangeToken: "night-dim", Approver: "ana@example.com", DeviceToken: "lamp-1", DeviceIncarnation: 17,
		Command: "dim", Payload: &payload, TTL: time.Hour, ValidUntil: time.Now().Add(time.Minute),
	}
}

func countCommands(t *testing.T, api *Api, ctx context.Context) (n int64) {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Count(&n).Error)
	return n
}

// The command is the approver's own, and asking again returns it instead of sending another.
func TestBulkCommandIsCreatedOnceAsTheApprover(t *testing.T) {
	api, v, ctx, req := bulkFixture(t)
	first, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.NotEmpty(t, first.CommandToken)
	v.err = errors.New("the owner is away") // a replay must not depend on it
	again, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, first, again)
	require.EqualValues(t, 1, countCommands(t, api, ctx))
	require.Equal(t, 1, v.calls)

	var cmd Command
	require.NoError(t, api.RDB.DB(ctx).Take(&cmd, "token = ?", first.CommandToken).Error)
	require.Equal(t, string(control.ClassManual), cmd.OriginClass.String)
	require.Equal(t, "principal:ana@example.com", cmd.ControlWriter.String)
	require.Equal(t, CommandQueued.String(), cmd.Status)
	require.WithinDuration(t, time.Now().Add(time.Hour), cmd.ExpiresAt.Time, time.Minute)
	var note map[string]string
	require.NoError(t, json.Unmarshal([]byte(*cmd.Metadata), &note))
	require.Equal(t, "night-dim", note["bulkChange"])

	handedOver := req
	handedOver.Approver = "ben@example.com"
	again, err = api.DecideBulkCommand(ctx, handedOver, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, first, again, "a second approver inherits the lines of the first")
	again, err = api.DecideBulkCommand(ctx, req, BulkCommandWithdraw)
	require.NoError(t, err)
	require.Equal(t, first, again, "a command already sent cannot be withdrawn")

	changed := req
	changed.Command = "reboot"
	_, err = api.DecideBulkCommand(ctx, changed, BulkCommandSend)
	require.ErrorIs(t, err, ErrBulkCommandConflict)
}

// A verdict is final for the line; a failure to reach one decides nothing.
func TestBulkCommandRefusalIsRecordedAndOutageIsNot(t *testing.T) {
	api, v, ctx, req := bulkFixture(t)
	v.err = errors.New("the owner is away")
	_, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.Error(t, err)
	out, err := api.BulkCommandOutcomes(ctx, req.BulkCommandOperation, []int64{req.LineID})
	require.NoError(t, err)
	require.Empty(t, out)

	v.err = rejected(RejectDeviceNotFound, "no such device")
	refused, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, string(RejectDeviceNotFound), refused.RefusalCode)
	v.err = nil
	again, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, refused, again, "the first verdict stands")
	require.Zero(t, countCommands(t, api, ctx))
}

func TestBulkCommandRefusesAnotherDeviceUnderTheSameToken(t *testing.T) {
	api, v, ctx, req := bulkFixture(t)
	v.incarnation = 18
	refused, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, string(RejectDeviceReplaced), refused.RefusalCode)
	require.Zero(t, countCommands(t, api, ctx))

	api.EnqueueValidator, req.LineID = nil, 10
	_, err = api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.Error(t, err, "with nothing to confirm the device, nothing is decided")
}

// A person's limit applies, not the whole ceiling a service token gets.
func TestBulkCommandUsesThePersonsUndeliveredLimit(t *testing.T) {
	api, _, ctx, req := bulkFixture(t)
	api.DefaultHeldCommandCeiling, api.DeliveryMachineryReserve = 2, 1
	_, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	req.LineID, req.DeviceToken = 10, "lamp-2"
	refused, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, string(RejectHeldCeilingExceeded), refused.RefusalCode)
}

func TestBulkCommandOfAnotherTenantLifeIsRefused(t *testing.T) {
	api, _, ctx, req := bulkFixture(t)
	req.TenantEpoch = time.Now()
	_, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	req.TenantEpoch, req.SourceInstance = time.Time{}, "other"
	_, err = api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.ErrorIs(t, err, ErrBulkCommandInvalid)
	require.Zero(t, countCommands(t, api, ctx))
}

func TestBulkCommandOutcomesOrderWhatIsKnown(t *testing.T) {
	receipt := bulkCommandReceipt{LineID: 9, BulkCommandDecision: BulkCommandDecision{CommandToken: "c"}}
	cmd := func(status CommandStatus, outcome CommandOutcome) *Command {
		return &Command{Status: status.String(), Outcome: sql.NullString{String: string(outcome), Valid: outcome != ""}}
	}
	for _, tc := range []struct {
		name    string
		cmd     *Command
		outcome string
		version int64
	}{
		{"waiting", cmd(CommandQueued, ""), "", 1},
		{"sent", cmd(CommandSent, ""), "", 1},
		{"no answer", cmd(CommandTimeout, OutcomeUnknown), "UNKNOWN", 2},
		{"unclassified", cmd(CommandFailed, ""), "UNKNOWN", 2},
		{"row gone", nil, "UNKNOWN", 2},
		{"late answer", cmd(CommandSuccessful, OutcomeSucceeded), "SUCCEEDED", 3},
		{"expired unsent", cmd(CommandExpired, OutcomeNotDelivered), "NOT_DELIVERED", 3},
		{"device refused", cmd(CommandFailed, OutcomeRejected), "REJECTED", 3},
	} {
		got := bulkCommandOutcome(receipt, tc.cmd)
		require.Equal(t, tc.outcome, got.Outcome, tc.name)
		require.Equal(t, tc.version, got.Version, tc.name)
	}
	receipt.CommandToken, receipt.RefusalCode = "", "DEVICE_NOT_FOUND"
	require.EqualValues(t, 3, bulkCommandOutcome(receipt, nil).Version)

	api, _, ctx, req := bulkFixture(t)
	made, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	out, err := api.BulkCommandOutcomes(ctx, req.BulkCommandOperation, []int64{8, req.LineID})
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Equal(t, made.CommandToken, out[0].CommandToken)
	require.Equal(t, CommandQueued.String(), out[0].Status)
}

// A paused change only asks; an aborted one closes the line, and no later send can reopen it.
func TestBulkCommandLookupAndWithdraw(t *testing.T) {
	api, v, ctx, req := bulkFixture(t)
	none, err := api.DecideBulkCommand(ctx, req, BulkCommandLookup)
	require.NoError(t, err)
	require.Nil(t, none)
	withdrawn, err := api.DecideBulkCommand(ctx, req, BulkCommandWithdraw)
	require.NoError(t, err)
	require.Equal(t, string(RejectChangeAborted), withdrawn.RefusalCode)
	late, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, withdrawn, late)
	require.Zero(t, v.calls)
	require.Zero(t, countCommands(t, api, ctx))
	req.LineID = 10
	_, err = api.DecideBulkCommand(ctx, req, "")
	require.ErrorIs(t, err, ErrBulkCommandInvalid)
}

// A send that arrives after its permission ran out decides nothing, whatever the verdict would have been.
func TestBulkCommandLateSendDecidesNothing(t *testing.T) {
	api, v, ctx, req := bulkFixture(t)
	late := req
	late.ValidUntil = time.Now()
	for _, verdict := range []error{nil, rejected(RejectDeviceNotFound, "no such device")} {
		v.err = verdict
		none, err := api.DecideBulkCommand(ctx, late, BulkCommandSend)
		require.NoError(t, err)
		require.Nil(t, none)
		require.Zero(t, countCommands(t, api, ctx))
		found, err := api.DecideBulkCommand(ctx, req, BulkCommandLookup)
		require.NoError(t, err)
		require.Nil(t, found, "no receipt either")
	}
	v.err = nil
	sent, err := api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.NoError(t, err)
	require.NotEmpty(t, sent.CommandToken)
	again, err := api.DecideBulkCommand(ctx, late, BulkCommandSend)
	require.NoError(t, err)
	require.Equal(t, sent, again, "a recorded decision is answered at any time")
	req.LineID, req.ValidUntil = 10, time.Time{}
	_, err = api.DecideBulkCommand(ctx, req, BulkCommandSend)
	require.ErrorIs(t, err, ErrBulkCommandInvalid)
}

func TestBulkCommandOutcomeCutsTheDevicesWords(t *testing.T) {
	cmd := &Command{Status: CommandFailed.String(), Outcome: sql.NullString{String: string(OutcomeRejected), Valid: true},
		Error: sql.NullString{String: strings.Repeat("x", 3000), Valid: true}}
	got := bulkCommandOutcome(bulkCommandReceipt{BulkCommandDecision: BulkCommandDecision{CommandToken: "c"}}, cmd)
	require.Len(t, got.Detail, 512)
}
