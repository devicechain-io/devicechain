// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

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
	unread   bool          // the outcomes cannot be read
	late     time.Duration // how long after it was given a request is carried out
	slow     time.Duration // how long a lookup takes
	room     time.Duration // the time the last SEND was given
	onSend   func()        // runs while a SEND is on its way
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

func (o *commandOwner) Decide(ctx context.Context, r fleetCommandRequest, action string) (*fleetCommandDecision, error) {
	o.asked = append(o.asked, action)
	if o.down {
		return nil, errors.New("command delivery is away")
	}
	if action == "LOOKUP" {
		time.Sleep(o.slow) // sleep-ok: the slow lookup under test
	}
	if end, ok := ctx.Deadline(); ok && action == "SEND" {
		o.room = time.Until(end)
	}
	if action == "SEND" && o.onSend != nil {
		o.onSend()
	}
	d, ok := o.decided[r.LineID]
	switch {
	case ok:
	case action == "LOOKUP":
		return nil, nil
	case action == "SEND" && !time.Now().Add(o.late).Before(*r.ValidUntil):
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
	if o.unread {
		return nil, errors.New("the answer is too large")
	}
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

// A worker that stalls between its decision and its call must not send after a pause or an abort.
func TestFleetCommandsStalledSendCreatesNothingLater(t *testing.T) {
	for _, stop := range []string{"pause", "abort"} {
		t.Run(stop, func(t *testing.T) {
			api, ctx, owner := commandFixture(t)
			op := startCommands(t, api, ctx, "d1")
			owner.late = fleetSendWindow + time.Second
			owner.onSend = func() {
				var err error
				if stop == "pause" {
					_, err = api.PauseFleetOperation(ctx, op.Token, alice.Name)
				} else {
					_, err = api.AbortFleetOperation(ctx, op.Token, alice.Name)
				}
				require.NoError(t, err)
			}
			require.NoError(t, driveCommands(t, api, ctx, op))
			require.Equal(t, []string{"SEND"}, owner.asked)
			require.Empty(t, owner.sent)
			owner.onSend, owner.late = nil, 0
			require.NoError(t, driveCommands(t, api, ctx, op))
			require.Empty(t, owner.sent)
			if stop == "abort" {
				require.Equal(t, FleetPostingCancelled, commandLines(t, api, ctx, op)[0].Posting)
				return
			}
			require.Equal(t, []string{"SEND", "LOOKUP"}, owner.asked)
			_, err := api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
			require.NoError(t, err)
			require.NoError(t, driveCommands(t, api, ctx, op))
			require.Len(t, owner.sent, 1, "a resumed change decides again")
		})
	}
}

type switchedStanding bool

func (a *switchedStanding) PrincipalStanding(_ context.Context, principals, _ []string) (map[string]bool, error) {
	return map[string]bool{principals[0]: bool(*a)}, nil
}

// A reservation left by an outage is not sent once its approver has lost the authority.
func TestFleetCommandsRecoveryChecksTheApprover(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	held := switchedStanding(true)
	api.PrincipalStanding = &held
	op := startCommands(t, api, ctx, "d1")
	owner.down = true
	require.Error(t, driveCommands(t, api, ctx, op))
	owner.down, held = false, false
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Empty(t, owner.sent)
	paused := reloadCommands(t, api, ctx, op)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)
	require.Equal(t, FleetPauseAuthorityRevoked, paused.PauseReason)
	require.Equal(t, fleetOTAPending, commandLines(t, api, ctx, op)[0].Posting)

	held = true
	_, err := api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
	require.NoError(t, err)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Len(t, owner.sent, 1)
}

func ageCommands(t *testing.T, api *Api, ctx context.Context, op *FleetOperation, age time.Duration) {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).
		UpdateColumn("posted_at", time.Now().Add(-age)).Error)
}

// A reservation first answered after seven days is not sent then, and nobody claims that it never was.
func TestFleetCommandsOldReservationIsNeverFirstSent(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1")
	owner.down = true
	require.Error(t, driveCommands(t, api, ctx, op))
	owner.down, owner.asked = false, nil
	ageCommands(t, api, ctx, op, fleetOTAUnreadableAfter+time.Second)
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).UpdateColumn("last_error_at", nil).Error)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, []string{"LOOKUP"}, owner.asked)
	line := commandLines(t, api, ctx, op)[0]
	require.Equal(t, FleetPostingPosted, line.Posting)
	require.Equal(t, string(ledger.SettlementAmbiguous), line.Settlement.String)
	require.Equal(t, "UNKNOWN", line.Code)
}

// A threshold holds back the recovery of a reserved line too, with nothing left to plan.
func TestFleetCommandsThresholdHoldsBackRecovery(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	req, limit := commandRequest("d1", "d2"), int32(1)
	req.Safety.FailureThreshold = &limit
	op, err := api.CreateFleetOperation(ctx, req, alice.Name)
	require.NoError(t, err)
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	owner.down = true
	require.Error(t, driveCommands(t, api, ctx, op))
	owner.down, owner.asked = false, nil
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 1", op.ID).
		UpdateColumns(map[string]any{"posting": FleetPostingPosted, "settlement": ledger.SettlementFailed}).Error)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Empty(t, owner.asked)
	paused := reloadCommands(t, api, ctx, op)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)
	require.Equal(t, FleetPauseFailureThreshold, paused.PauseReason)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Empty(t, owner.sent)
}

// A refusal found by recovery counts at once: the lines recovered after it in the same pass are not sent.
func TestFleetCommandsRecoveredRefusalHoldsBackTheNextSend(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	req, limit := commandRequest("d1", "d2"), int32(1)
	req.Safety.FailureThreshold = &limit
	op, err := api.CreateFleetOperation(ctx, req, alice.Name)
	require.NoError(t, err)
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	owner.down = true
	require.Error(t, driveCommands(t, api, ctx, op))
	lines := commandLines(t, api, ctx, op)
	require.Equal(t, fleetOTAPending, lines[0].Posting)
	require.Equal(t, fleetOTAPending, lines[1].Posting)
	owner.down, owner.asked = false, nil
	owner.decided[strconv.FormatUint(uint64(lines[0].ID), 10)] = fleetCommandDecision{RefusalCode: "DEVICE_HELD", RefusalDetail: "held"}

	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, []string{"LOOKUP", "LOOKUP"}, owner.asked)
	lines = commandLines(t, api, ctx, op)
	require.Equal(t, FleetPostingRefused, lines[0].Posting)
	require.Equal(t, fleetOTAPending, lines[1].Posting)

	require.NoError(t, driveCommands(t, api, ctx, op))
	paused := reloadCommands(t, api, ctx, op)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)
	require.Equal(t, FleetPauseFailureThreshold, paused.PauseReason)
	require.Empty(t, owner.sent)
}

// A slow lookup takes nothing from the send; a pass with no room left leaves the line where it was.
func TestFleetCommandsRecoveredSendHasItsOwnTime(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1")
	owner.down = true
	require.Error(t, driveCommands(t, api, ctx, op))
	owner.down, owner.asked, owner.slow = false, nil, 300*time.Millisecond
	budget := fleetHandoffBudget
	t.Cleanup(func() { fleetHandoffBudget = budget })
	fleetHandoffBudget = 200 * time.Millisecond
	before := commandLines(t, api, ctx, op)[0].Attempts
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, []string{"LOOKUP"}, owner.asked)
	line := commandLines(t, api, ctx, op)[0]
	require.Equal(t, fleetOTAPending, line.Posting)
	require.False(t, line.NextAttemptAt.Valid, "the line kept its place")
	require.Equal(t, before, line.Attempts)

	fleetHandoffBudget = budget
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Len(t, owner.sent, 1)
	require.Greater(t, owner.room, FleetStandingTimeout-100*time.Millisecond)
}

// With no time left for calls, a pass still hands over what was asked in vain after seven days, and
// starts nothing else.
func TestFleetCommandsAgeOutNeedsNoCallAndTheBudgetHolds(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1", "d2", "d3")
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 3", op.ID).
		UpdateColumn("next_attempt_at", time.Now().Add(time.Hour)).Error)
	owner.down = true
	_, err := api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
	require.Error(t, err)
	ageCommands(t, api, ctx, op, fleetOTAUnreadableAfter+time.Hour)
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 2", op.ID).
		UpdateColumn("last_error_at", time.Now().Add(-2*time.Hour)).Error)
	owner.asked = nil
	budget := fleetHandoffBudget
	t.Cleanup(func() { fleetHandoffBudget = budget })
	fleetHandoffBudget = 0
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Empty(t, owner.asked)
	lines := commandLines(t, api, ctx, op)
	require.Equal(t, FleetPostingPosted, lines[0].Posting)
	require.Equal(t, string(ledger.SettlementAmbiguous), lines[0].Settlement.String)
	require.Equal(t, "UNKNOWN", lines[0].Code)
	require.Equal(t, fleetOTAPending, lines[1].Posting, "not asked since the seven days ran out")
	require.Equal(t, FleetPostingPlanned, lines[2].Posting)
}

// Seven days without a readable outcome go to a person; a command that is still waiting does not.
func TestFleetCommandsUnreadableOutcomeIsAmbiguousAndAWaitingCommandIsNot(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1")
	require.NoError(t, driveCommands(t, api, ctx, op))
	ageCommands(t, api, ctx, op, fleetOTAUnreadableAfter+time.Hour)
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.False(t, commandLines(t, api, ctx, op)[0].Settlement.Valid, "the command is still waiting")
	owner.unread = true
	require.Error(t, driveCommands(t, api, ctx, op))
	require.Equal(t, string(ledger.SettlementAmbiguous), commandLines(t, api, ctx, op)[0].Settlement.String)
	owner.unread = false
	owner.outcome["d1"] = fleetCommandOutcome{Outcome: "SUCCEEDED", Version: "3"}
	require.NoError(t, driveCommands(t, api, ctx, op))
	require.Equal(t, string(ledger.SettlementConfirmed), commandLines(t, api, ctx, op)[0].Settlement.String)
}

// The command ran, its answer was lost and the device was deleted: the line says "unknown", not "skipped".
func TestFleetCommandsErasedReservationStaysUncertain(t *testing.T) {
	api, ctx, owner := commandFixture(t)
	op := startCommands(t, api, ctx, "d1")
	owner.loseNext = true
	require.Error(t, driveCommands(t, api, ctx, op))
	device := uint(commandLines(t, api, ctx, op)[0].TargetId.Int64)
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error { return redactFleetDeviceOnTx(tx, device) }))
	line := commandLines(t, api, ctx, op)[0]
	require.Equal(t, FleetPostingPosted, line.Posting)
	require.Equal(t, string(ledger.SettlementAmbiguous), line.Settlement.String)
	require.Equal(t, "TARGET_ERASED", line.Code)
	require.Empty(t, line.TargetKey)
	require.False(t, line.OTASourceInstance.Valid)
	for range 2 { // one pass finishes the posting, the next closes the evidence
		require.NoError(t, driveCommands(t, api, ctx, op))
	}
	require.Equal(t, "CLOSED", reloadCommands(t, api, ctx, op).Evidence)
}

// The columns a pod of the previous release serves to device:read never hold the command.
func TestFleetCommandsColumnsOfThePreviousReleaseHoldNothing(t *testing.T) {
	api, ctx, _ := commandFixture(t)
	op, err := api.CreateFleetOperation(ctx, commandRequest("d1"), alice.Name)
	require.NoError(t, err)
	var intent, body string
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", op.ID).Pluck("intent", &intent).Error)
	require.NoError(t, db.Model(&FleetOperationContract{}).Where("operation_id = ?", op.ID).Pluck("body", &body).Error)
	require.Equal(t, "{}", intent)
	require.Equal(t, "{}", body)
	read := reloadCommands(t, api, ctx, op)
	require.Equal(t, op.Intent, read.Intent)
	require.JSONEq(t, `{"command":"reboot","payload":"{\"delay\":3}"}`, read.Intent)
	contract, err := api.FleetOperationContractBody(ctx, read)
	require.NoError(t, err)
	digest, err := ledger.Digest(json.RawMessage(contract))
	require.NoError(t, err)
	require.Equal(t, read.ContractDigest, digest)
}
