// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

type bulkCommandOperation struct {
	SourceInstance, OperationID, TenantEpoch string
}

func (in bulkCommandOperation) operation() (model.BulkCommandOperation, error) {
	id, e1 := strconv.ParseInt(in.OperationID, 10, 64)
	epoch, e2 := time.Parse(time.RFC3339Nano, in.TenantEpoch)
	return model.BulkCommandOperation{SourceInstance: in.SourceInstance, OperationID: id, TenantEpoch: epoch}, errors.Join(e1, e2)
}

type bulkCommandRequest struct {
	Operation                      bulkCommandOperation
	LineID, ChangeToken, Approver  string
	DeviceToken, DeviceIncarnation string
	UnitGeneration                 *string
	Command                        string
	Payload                        *string
	TTLSeconds                     int32
	ValidUntil                     *string
}

func (in bulkCommandRequest) request() (model.BulkCommandRequest, error) {
	op, e1 := in.Operation.operation()
	line, e2 := strconv.ParseInt(in.LineID, 10, 64)
	device, e3 := strconv.ParseInt(in.DeviceIncarnation, 10, 64)
	var generation sql.NullInt64
	var e4 error
	if in.UnitGeneration != nil {
		generation.Int64, e4 = strconv.ParseInt(*in.UnitGeneration, 10, 64)
		generation.Valid = true
	}
	ttl, e5 := time.ParseDuration(strconv.FormatInt(int64(in.TTLSeconds), 10) + "s")
	var until time.Time
	var e6 error
	if in.ValidUntil != nil {
		until, e6 = time.Parse(time.RFC3339Nano, *in.ValidUntil)
	}
	return model.BulkCommandRequest{BulkCommandOperation: op, LineID: line, ChangeToken: in.ChangeToken,
		Approver: in.Approver, DeviceToken: in.DeviceToken, DeviceIncarnation: device, UnitGeneration: generation,
		Command: in.Command, Payload: in.Payload, TTL: ttl, ValidUntil: until}, errors.Join(e1, e2, e3, e4, e5, e6)
}

// bulkCommandAPI admits only device-management's bound peer, for one tenant at a time.
func (r *SchemaResolver) bulkCommandAPI(ctx context.Context) (*model.Api, error) {
	if err := auth.AuthorizeService(ctx, auth.CommandFleetHandoff); err != nil {
		return nil, err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, _ := core.TenantFromContext(ctx)
	if claims.Subject != auth.FleetCommandsCaller || auth.IsAgentOrigin(claims) ||
		tenant == "" || claims.Tenant != "" || core.IsSystemContext(ctx) ||
		!slices.Contains(claims.Authorities, string(auth.CommandFleetHandoff)) {
		return nil, auth.ErrForbidden
	}
	return r.GetApi(ctx), nil
}

type bulkCommandOutcome struct{ m model.BulkCommandOutcome }

func (o *bulkCommandOutcome) LineID() string        { return strconv.FormatInt(o.m.LineID, 10) }
func (o *bulkCommandOutcome) CommandToken() string  { return o.m.CommandToken }
func (o *bulkCommandOutcome) RefusalCode() string   { return o.m.RefusalCode }
func (o *bulkCommandOutcome) RefusalDetail() string { return o.m.RefusalDetail }
func (o *bulkCommandOutcome) Status() string        { return o.m.Status }
func (o *bulkCommandOutcome) Outcome() string       { return o.m.Outcome }
func (o *bulkCommandOutcome) Detail() string        { return o.m.Detail }
func (o *bulkCommandOutcome) Version() string       { return strconv.FormatInt(o.m.Version, 10) }

type bulkCommandDecision struct{ m model.BulkCommandDecision }

func (d *bulkCommandDecision) CommandToken() string  { return d.m.CommandToken }
func (d *bulkCommandDecision) RefusalCode() string   { return d.m.RefusalCode }
func (d *bulkCommandDecision) RefusalDetail() string { return d.m.RefusalDetail }

func (r *SchemaResolver) DecideBulkCommand(ctx context.Context, args struct {
	Request bulkCommandRequest
	Action  string
}) (*bulkCommandDecision, error) {
	api, err := r.bulkCommandAPI(ctx)
	if err != nil {
		return nil, err
	}
	request, err := args.Request.request()
	if err != nil {
		return nil, model.ErrBulkCommandInvalid
	}
	decision, err := api.DecideBulkCommand(ctx, request, model.BulkCommandAction(args.Action))
	if err != nil || decision == nil {
		return nil, err
	}
	return &bulkCommandDecision{*decision}, nil
}

func (r *SchemaResolver) BulkCommandOutcomes(ctx context.Context, args struct {
	Operation bulkCommandOperation
	LineIDs   []string
}) ([]*bulkCommandOutcome, error) {
	api, err := r.bulkCommandAPI(ctx)
	if err != nil {
		return nil, err
	}
	op, err := args.Operation.operation()
	if err != nil || len(args.LineIDs) > rdb.MaxLookupKeys {
		return nil, model.ErrBulkCommandInvalid
	}
	lines := make([]int64, len(args.LineIDs))
	for i, id := range args.LineIDs {
		if lines[i], err = strconv.ParseInt(id, 10, 64); err != nil {
			return nil, model.ErrBulkCommandInvalid
		}
	}
	found, err := api.BulkCommandOutcomes(ctx, op, lines)
	if err != nil {
		return nil, err
	}
	out := make([]*bulkCommandOutcome, len(found))
	for i := range found {
		out[i] = &bulkCommandOutcome{found[i]}
	}
	return out, nil
}
