// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

const (
	// fleetCommandUnknown is the code of a command nobody can tell the end of, as command-delivery's own.
	fleetCommandUnknown = "UNKNOWN"
	// fleetCommandAborted is command-delivery's code for a line withdrawn before it was sent.
	fleetCommandAborted = "CHANGE_ABORTED"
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
	ValidUntil        *time.Time            `json:"validUntil"`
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

// A pod of the previous release lists every kind but its own handoff kind to anyone with device:read,
// and serves the intent and the contract. Both columns therefore hold only this for a command change;
// its sealed contract is in planning_spec, which no release serves.
const fleetCommandsHidden = "{}"

func (op *FleetOperation) hideCommands(contract string) {
	if op.Kind == FleetKindCommandsSend {
		op.Intent, op.PlanningSpec = fleetCommandsHidden, sql.NullString{String: contract, Valid: true}
	}
}

// AfterFind restores what hideCommands moved.
func (op *FleetOperation) AfterFind(*gorm.DB) error {
	if op.Kind != FleetKindCommandsSend || !op.PlanningSpec.Valid {
		return nil
	}
	var contract struct{ Intent json.RawMessage }
	err := json.Unmarshal([]byte(op.PlanningSpec.String), &contract)
	op.Intent = string(contract.Intent)
	return err
}
