// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

const (
	// FleetCommandUnansweredCode is the reason code of a reservation command-delivery never answered.
	FleetCommandUnansweredCode = "COMMAND_HANDOFF_UNANSWERED"
	// fleetCommandAborted is command-delivery's code for a line withdrawn before it was sent.
	fleetCommandAborted = "CHANGE_ABORTED"
	// fleetCommandRecoveries and fleetCommandOutcomes bound one pass's recovered reservations and the
	// lines whose outcome it asks for (in one request).
	fleetCommandRecoveries = 25
	fleetCommandOutcomes   = 500
	// fleetDetailBytes is the size of a line's detail column.
	fleetDetailBytes = 512
)

// FleetCommandsSendIntent is one command, the same for every device.
type FleetCommandsSendIntent struct {
	Command string `json:"command"`
	// Payload is the command's parameters as JSON, or empty for none.
	Payload string `json:"payload,omitempty"`
}

func normalizeFleetCommands(in FleetCommandsSendIntent) (FleetCommandsSendIntent, error) {
	in.Command, in.Payload = strings.TrimSpace(in.Command), strings.TrimSpace(in.Payload)
	if in.Command == "" || len(in.Command) > 128 {
		return in, fleetErr(FleetCodeInvalidRequest, "commandsSend requires a command of at most 128 characters")
	}
	if in.Payload != "" && !json.Valid([]byte(in.Payload)) {
		return in, fleetErr(FleetCodeInvalidRequest, "the command's payload is not valid JSON")
	}
	return in, nil
}

func (in FleetCommandsSendIntent) payload() *string {
	if in.Payload == "" {
		return nil
	}
	return &in.Payload
}

// planFleetCommands asks for each device what sending this one command to it would ask first: whether
// it exists, is enabled, and declares this command with these parameters. What can only be decided when
// a command is sent (its maintenance window, control claims, the undelivered-command limit) is decided
// then, and shows on the line.
func (api *Api) planFleetCommands(ctx context.Context, n *fleetNormalized) (*FleetPlan, error) {
	in := n.intent.(FleetCommandsSendIntent)
	var payload []byte
	if in.Payload != "" {
		payload = []byte(in.Payload)
	}
	refused, err := api.ValidateCommandEnqueueBatch(ctx, n.tokens, in.Command, payload)
	if err != nil {
		return nil, err
	}
	refusals := make(map[string]string, len(refused))
	for _, r := range refused {
		if r.Code != RejectDeviceNotFound { // the plan's own code for a token that names nothing
			refusals[r.DeviceToken] = string(r.Code)
		}
	}
	ids, generations := make(map[string]uint, len(n.tokens)), map[uint]int64{}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		return rdb.ForEachKeyBatch(n.tokens, func(batch []string) error {
			var rows []Device
			if err := rdb.FindByKeys(tx.Session(&gorm.Session{}).Select("id", "token"), &rows, "token", batch); err != nil {
				return err
			}
			for _, d := range rows {
				ids[d.Token] = d.ID
			}
			_, err := api.fleetUnitGenerations(tx, batch, generations)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return buildFleetPlanWithDecisions(n, ids, refusals, generations)
}

type fleetCommandOperation struct {
	SourceInstance string    `json:"sourceInstance"`
	OperationID    string    `json:"operationID"`
	TenantEpoch    time.Time `json:"tenantEpoch"`
}

type fleetCommandRequest struct {
	Operation         fleetCommandOperation `json:"operation"`
	LineID            string                `json:"lineID"`
	ChangeToken       string                `json:"changeToken"`
	Approver          string                `json:"approver"`
	DeviceToken       string                `json:"deviceToken"`
	DeviceIncarnation string                `json:"deviceIncarnation"`
	UnitGeneration    *string               `json:"unitGeneration"`
	Command           string                `json:"command"`
	Payload           *string               `json:"payload"`
	TTLSeconds        int32                 `json:"ttlSeconds"`
}

type fleetCommandDecision struct {
	CommandToken, RefusalCode, RefusalDetail string
}

type fleetCommandOutcome struct {
	LineID, CommandToken, Status, Outcome, Detail, Version string
}

// fleetCommandPeer is command-delivery as a bulk change needs it.
type fleetCommandPeer interface {
	Decide(ctx context.Context, request fleetCommandRequest, action string) (*fleetCommandDecision, error)
	Outcomes(ctx context.Context, op fleetCommandOperation, lines []string) ([]fleetCommandOutcome, error)
}

// FleetCommandPeer uses the mounted credential for device-management's calls about bulk commands.
type FleetCommandPeer struct{ svcclient.Seam }

func NewFleetCommandPeer(um config.UserManagementConfiguration, url string) FleetCommandPeer {
	return FleetCommandPeer{svcclient.NewFleetCommandsSeam(um, url)}
}

func (p FleetCommandPeer) ask(ctx context.Context, query string, variables map[string]any, out any) error {
	tenant, err := ctxTenant(ctx)
	if err != nil || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	return p.Client.Query(ctx, p.URL, tenant, query, variables, out)
}

func (p FleetCommandPeer) Decide(ctx context.Context, request fleetCommandRequest, action string) (*fleetCommandDecision, error) {
	var out struct{ Decision *fleetCommandDecision }
	err := p.ask(ctx, `mutation($request:BulkCommandRequestInput!,$action:BulkCommandAction!){
		decision:decideBulkCommand(request:$request,action:$action){ commandToken refusalCode refusalDetail } }`,
		map[string]any{"request": request, "action": action}, &out)
	return out.Decision, err
}

func (p FleetCommandPeer) Outcomes(ctx context.Context, op fleetCommandOperation, lines []string) ([]fleetCommandOutcome, error) {
	var out struct{ Outcomes []fleetCommandOutcome }
	err := p.ask(ctx, `query($operation:BulkCommandOperationInput!,$lines:[String!]!){
		outcomes:bulkCommandOutcomes(operation:$operation,lineIDs:$lines){ lineID commandToken status outcome detail version } }`,
		map[string]any{"operation": op, "lines": lines}, &out)
	return out.Outcomes, err
}

func fleetCommandOperationOf(line *FleetOperationLine) fleetCommandOperation {
	return fleetCommandOperation{SourceInstance: line.OTASourceInstance.String,
		OperationID: strconv.FormatInt(line.OperationId, 10), TenantEpoch: line.OTATenantEpoch.Time.UTC()}
}

// decideFleetCommand hands one reserved line to command-delivery. The operation is read again first: a
// change aborted meanwhile withdraws the line, and a paused one only asks what is already decided.
func (api *Api) decideFleetCommand(ctx context.Context, op *FleetOperation, line *FleetOperationLine) (*fleetHandoffDecision, error) {
	var now FleetOperation
	if err := api.RDB.DB(ctx).Select("dispatch", "grantee").Take(&now, op.ID).Error; err != nil {
		return nil, err
	}
	action := "SEND"
	switch now.Dispatch {
	case FleetDispatchAborted:
		action = "WITHDRAW"
	case FleetDispatchPaused:
		action = "LOOKUP"
	}
	var intent FleetCommandsSendIntent
	if err := json.Unmarshal([]byte(op.Intent), &intent); err != nil {
		return nil, err
	}
	if !line.OTATenantEpoch.Valid {
		return nil, errors.New("the reservation is missing its tenant epoch")
	}
	request := fleetCommandRequest{
		Operation: fleetCommandOperationOf(line), LineID: strconv.FormatUint(uint64(line.ID), 10),
		ChangeToken: op.Token, Approver: now.Grantee, DeviceToken: line.TargetKey,
		DeviceIncarnation: strconv.FormatInt(line.TargetIncarnation.Int64, 10),
		Command:           intent.Command, Payload: intent.payload(), TTLSeconds: op.SettleDeadlineS,
	}
	if line.PostedValue.Valid { // the sealed physical unit; see sealFleetOperation
		request.UnitGeneration = &line.PostedValue.String
	}
	decision, err := api.CommandHandoff.Decide(ctx, request, action)
	if err != nil {
		return nil, err
	}
	if decision == nil {
		if action != "LOOKUP" {
			return nil, errors.New("missing command decision")
		}
		return nil, nil
	}
	// A command has one token and no separate attempt; both columns name it.
	return &fleetHandoffDecision{assignment: decision.CommandToken, attempt: decision.CommandToken,
		refusalCode: decision.RefusalCode, refusalDetail: decision.RefusalDetail,
		withdrawn: decision.RefusalCode == fleetCommandAborted}, nil
}

// settleFleetCommands reads what became of the lines' commands, in one request.
func (api *Api) settleFleetCommands(ctx context.Context, db *gorm.DB, op *FleetOperation, lines []FleetOperationLine) error {
	ids := make([]string, len(lines))
	for i := range lines {
		ids[i] = strconv.FormatUint(uint64(lines[i].ID), 10)
	}
	ask, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
	found, failures := api.CommandHandoff.Outcomes(ask, fleetCommandOperationOf(&lines[0]), ids)
	cancel()
	answered := make(map[string]*fleetCommandOutcome, len(found))
	for i := range found {
		answered[found[i].LineID] = &found[i]
	}
	asked := failures == nil
	for i := range lines {
		line := &lines[i]
		outcome := answered[ids[i]]
		if asked && (outcome == nil || outcome.CommandToken != line.OTAAssignmentToken.String) {
			failures = errors.Join(failures, markFleetOTAUnreadable(db, line))
			outcome = nil
		}
		failures = errors.Join(failures, applyFleetHandoffEvidence(db, line, outcome.evidence()))
	}
	return failures
}

// evidence maps a command's end onto the line. NOT_DELIVERED and REJECTED are answers: the device did
// not do it. UNKNOWN is not an answer, so the line waits for a person or for the device's late one.
func (o *fleetCommandOutcome) evidence() *fleetHandoffEvidence {
	if o == nil {
		return nil
	}
	version, err := strconv.ParseInt(o.Version, 10, 64)
	if err != nil {
		return nil
	}
	out := &fleetHandoffEvidence{code: o.Outcome, detail: o.Detail, version: version}
	switch o.Outcome {
	case "SUCCEEDED":
		out.settlement = ledger.SettlementConfirmed
	case "NOT_DELIVERED", "REJECTED":
		out.settlement = ledger.SettlementFailed
	case "UNKNOWN":
		out.settlement = ledger.SettlementAmbiguous
	default:
		return nil // still in flight, or an outcome this release does not know: ask again
	}
	return out
}

// truncateFleetDetail keeps another service's words inside the detail column, on a character boundary.
func truncateFleetDetail(s string) string {
	if len(s) <= fleetDetailBytes {
		return s
	}
	s = s[:fleetDetailBytes]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
