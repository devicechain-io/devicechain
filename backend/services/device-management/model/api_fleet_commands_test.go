// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// commandOwner answers as command-delivery does: one decision per line, whatever is asked later.
type commandOwner struct {
	decided  map[string]fleetCommandDecision
	outcome  map[string]fleetCommandOutcome // by device
	refuse   map[string]string
	device   map[string]string // line to device
	sent     []fleetCommandRequest
	loseNext bool
	down     bool
	asked    []string
}

// lockedOwner lets concurrent drivers share one owner.
type lockedOwner struct {
	*commandOwner
	mu *sync.Mutex
}

func (o lockedOwner) Decide(ctx context.Context, r fleetCommandRequest, action string) (*fleetCommandDecision, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.commandOwner.Decide(ctx, r, action)
}

func (o lockedOwner) Outcomes(ctx context.Context, op fleetCommandOperation, lines []string) ([]fleetCommandOutcome, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.commandOwner.Outcomes(ctx, op, lines)
}

type heldStanding struct{}

func (heldStanding) PrincipalStanding(_ context.Context, principals, _ []string) (map[string]bool, error) {
	return map[string]bool{principals[0]: true}, nil
}

func newCommandOwner() *commandOwner {
	return &commandOwner{decided: map[string]fleetCommandDecision{}, outcome: map[string]fleetCommandOutcome{},
		refuse: map[string]string{}, device: map[string]string{}}
}

func (o *commandOwner) Decide(_ context.Context, r fleetCommandRequest, action string) (*fleetCommandDecision, error) {
	o.asked = append(o.asked, action)
	if o.down {
		return nil, errors.New("command delivery is away")
	}
	d, ok := o.decided[r.LineID]
	switch {
	case ok:
	case action == "LOOKUP":
		return nil, nil
	case action == "WITHDRAW":
		d = fleetCommandDecision{RefusalCode: fleetCommandAborted, RefusalDetail: "aborted"}
	case o.refuse[r.DeviceToken] != "":
		d = fleetCommandDecision{RefusalCode: o.refuse[r.DeviceToken], RefusalDetail: strings.Repeat("é", 400)}
	default:
		d = fleetCommandDecision{CommandToken: "cmd-" + r.LineID}
		o.sent = append(o.sent, r)
	}
	o.decided[r.LineID], o.device[r.LineID] = d, r.DeviceToken
	if o.loseNext {
		o.loseNext = false
		return nil, errors.New("the reply was lost")
	}
	return &d, nil
}

func (o *commandOwner) Outcomes(_ context.Context, _ fleetCommandOperation, lines []string) ([]fleetCommandOutcome, error) {
	var out []fleetCommandOutcome
	for _, id := range lines {
		if d := o.decided[id]; d.CommandToken != "" {
			found := o.outcome[o.device[id]]
			found.LineID, found.CommandToken = id, d.CommandToken
			if found.Version == "" {
				found.Version = "1"
			}
			out = append(out, found)
		}
	}
	return out, nil
}

func commandWriter(ctx context.Context, authorities ...string) context.Context {
	tenant, _ := core.TenantFromContext(ctx)
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: alice.Name, Tenant: tenant,
		Authorities: append([]string{"device:write", "fleet:operate"}, authorities...)})
}

func commandRequest(tokens ...string) *FleetOperationCreateRequest {
	return &FleetOperationCreateRequest{Token: "restart", Name: "Restart", Kind: FleetKindCommandsSend, DeviceTokens: tokens,
		CommandsSend: &FleetCommandsSendIntent{Command: "reboot", Payload: `{"delay":3}`}}
}

func commandFixture(t *testing.T) (*Api, context.Context, *commandOwner) {
	t.Helper()
	api, ctx := otaFixture(t)
	owner := newCommandOwner()
	api.CommandHandoff = owner
	api.RDB.Microservice = &core.Microservice{InstanceId: "inst"}
	require.NoError(t, api.RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))
	api.PrincipalStanding = heldStanding{}
	return api, commandWriter(ctx, "command:write", "command:read"), owner
}

func startCommands(t *testing.T, api *Api, ctx context.Context, tokens ...string) *FleetOperation {
	t.Helper()
	op, err := api.CreateFleetOperation(ctx, commandRequest(tokens...), alice.Name)
	require.NoError(t, err)
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	return op
}

func driveCommands(t *testing.T, api *Api, ctx context.Context, op *FleetOperation) error {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).
		UpdateColumn("next_attempt_at", nil).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).
		UpdateColumns(map[string]any{"pace_window_start": nil, "pace_issued": 0}).Error)
	_, err := api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
	return err
}

func commandLines(t *testing.T, api *Api, ctx context.Context, op *FleetOperation) []FleetOperationLine {
	t.Helper()
	var lines []FleetOperationLine
	require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	return lines
}

func reloadCommands(t *testing.T, api *Api, ctx context.Context, op *FleetOperation) *FleetOperation {
	t.Helper()
	got, err := api.FleetOperationByToken(ctx, op.Token)
	require.NoError(t, err)
	return got
}

func TestFleetCommandsPreview(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where("token = ?", "d2").Update("disabled_at", time.Now()).Error)
	plan, err := api.PlanFleetOperation(ctx, commandRequest("d1", "d2", "other1", "absent", "d3"))
	require.NoError(t, err)
	require.Equal(t, 2, plan.Admitted)
	require.Equal(t, map[string]int{string(RejectDeviceDisabled): 1, FleetLineTargetNotFound: 2}, plan.RefusalCounts)
	require.Positive(t, plan.Lines[0].TargetIncarnation, "the plan names the exact device")
	require.Contains(t, plan.ContractBody, `"command":"reboot"`)
	digest, err := ledger.Digest(json.RawMessage(plan.ContractBody))
	require.NoError(t, err)
	require.Equal(t, digest, plan.ContractDigest)
	require.Empty(t, owner.asked, "a preview sends nothing")

	for _, change := range []func(*FleetOperationCreateRequest){
		func(r *FleetOperationCreateRequest) { r.CommandsSend = nil },
		func(r *FleetOperationCreateRequest) { r.CommandsSend.Command = " " },
		func(r *FleetOperationCreateRequest) { r.CommandsSend.Payload = "{" },
		func(r *FleetOperationCreateRequest) { r.ConfigSet = setReq("c").ConfigSet },
		func(r *FleetOperationCreateRequest) { r.OTAAssign = otaRequest().OTAAssign },
		func(r *FleetOperationCreateRequest) { r.Kind, r.ConfigSet = FleetKindConfigSet, setReq("c").ConfigSet },
	} {
		r := commandRequest("d1")
		change(r)
		_, err := normalizeFleetRequest(r)
		requireFleetCode(t, err, FleetCodeInvalidRequest)
	}
}

// One pass sends every line; the device's own answer is the line's result.
func TestFleetCommandsRunToExactResults(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	owner.refuse["d2"] = "HELD_CEILING_EXCEEDED"
	op := startCommands(t, api, ctx, "d1", "d2", "d3", "absent")
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Len(t, owner.sent, 2)
	first := owner.sent[0]
	require.Equal(t, "reboot", first.Command)
	require.JSONEq(t, `{"delay":3}`, *first.Payload)
	require.Equal(t, alice.Name, first.Approver)
	require.Equal(t, op.SettleDeadlineS, first.TTLSeconds)
	require.Equal(t, op.Token, first.ChangeToken)
	lines := commandLines(t, api, ctx, op)
	require.Equal(t, "cmd-"+first.LineID, lines[0].OTAAssignmentToken.String)
	require.Equal(t, FleetPostingRefused, lines[1].Posting)
	require.Equal(t, "HELD_CEILING_EXCEEDED", lines[1].Code)
	require.LessOrEqual(t, len(lines[1].Detail), 512)
	require.Equal(t, FleetPostingRefused, lines[3].Posting)

	require.NoError(t, driveCommands(t, api, ctx, op))
	require.False(t, commandLines(t, api, ctx, op)[0].Settlement.Valid, "still in flight")
	require.Equal(t, "OPEN", reloadCommands(t, api, ctx, op).Evidence)

	owner.outcome["d1"] = fleetCommandOutcome{Outcome: "SUCCEEDED", Version: "3"}
	owner.outcome["d3"] = fleetCommandOutcome{Outcome: "NOT_DELIVERED", Detail: "expired", Version: "3"}
	require.NoError(t, driveCommands(t, api, ctx, op))
	lines = commandLines(t, api, ctx, op)
	require.Equal(t, string(ledger.SettlementConfirmed), lines[0].Settlement.String)
	require.Equal(t, string(ledger.SettlementFailed), lines[2].Settlement.String)
	require.Equal(t, "NOT_DELIVERED", lines[2].Code)
	done := reloadCommands(t, api, ctx, op)
	require.Equal(t, FleetDispatchDispatched, done.Dispatch)
	require.Equal(t, "CLOSED", done.Evidence)
	require.Len(t, owner.sent, 2)

	_, err := api.ReverseFleetOperation(ctx, &FleetReversalRequest{Original: op.Token, Token: "undo", Name: "undo"}, alice.Name)
	require.Error(t, err)
}

// A lost reply is asked again and answered from the receipt.
func TestFleetCommandsLostReplySendsOnce(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1")
	owner.loseNext = true
	require.Error(t, driveCommands(t, api, ctx, op))
	require.Equal(t, fleetOTAPending, commandLines(t, api, ctx, op)[0].Posting)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, FleetPostingPosted, commandLines(t, api, ctx, op)[0].Posting)
	require.Len(t, owner.sent, 1)
}

// An unknown outcome is ambiguous; pausing and resuming never sends it again, and a late answer wins.
func TestFleetCommandsUnknownIsNeverSentAgain(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	owner.outcome["d1"] = fleetCommandOutcome{Outcome: "UNKNOWN", Version: "2"}
	op := startCommands(t, api, ctx, "d1", "d2")
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 2", op.ID).
		UpdateColumn("next_attempt_at", time.Now().Add(time.Hour)).Error)
	_, err := api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Len(t, owner.sent, 1)
	_, err = api.PauseFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, string(ledger.SettlementAmbiguous), commandLines(t, api, ctx, op)[0].Settlement.String)
	_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, driveCommands(t, api, ctx, op))
	}
	require.Len(t, owner.sent, 2, "only the planned line was sent")
	require.Equal(t, "d2", owner.sent[1].DeviceToken)
	owner.outcome["d1"] = fleetCommandOutcome{Outcome: "SUCCEEDED", Version: "3"}
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, string(ledger.SettlementConfirmed), commandLines(t, api, ctx, op)[0].Settlement.String)
}

// Pausing keeps an unanswered reservation back; aborting closes it without sending.
func TestFleetCommandsPausedAsksAndAbortWithdraws(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1", "d2")
	owner.down = true
	require.Error(t, driveCommands(t, api, ctx, op))
	owner.down = false
	_, err := api.PauseFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	owner.asked = nil
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.NotEmpty(t, owner.asked)
	require.NotContains(t, owner.asked, "SEND")
	require.Equal(t, fleetOTAPending, commandLines(t, api, ctx, op)[0].Posting)

	_, err = api.AbortFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Empty(t, owner.sent)
	for _, line := range commandLines(t, api, ctx, op) {
		require.Equal(t, FleetPostingCancelled, line.Posting)
	}
	require.Equal(t, "CLOSED", reloadCommands(t, api, ctx, op).Evidence)
}

func TestFleetCommandsNeedCommandAuthority(t *testing.T) {
	api, ctx, _ := commandFixture(t)
	weak := commandWriter(ctx)
	_, err := api.PlanFleetOperation(weak, commandRequest("d1"))
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = api.CreateFleetOperation(weak, commandRequest("d1"), alice.Name)
	require.ErrorIs(t, err, auth.ErrForbidden)
	op, err := api.CreateFleetOperation(ctx, commandRequest("d1"), alice.Name)
	require.NoError(t, err)
	_, err = api.StartFleetOperation(weak, op.Token, op.ContractDigest, alice)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = api.FleetOperationByToken(weak, op.Token)
	require.ErrorIs(t, err, auth.ErrForbidden)
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	standing := &otaStanding{}
	api.PrincipalStanding = standing
	_, _, err = api.fleetLease(ctx, op)
	require.NoError(t, err)
	require.Equal(t, []string{"device:write", "fleet:operate", "command:write"}, standing.grants)
	api.CommandHandoff = nil
	_, err = api.PauseFleetOperation(weak, op.Token, alice.Name)
	require.NoError(t, err)
	_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNotActivated)
}
