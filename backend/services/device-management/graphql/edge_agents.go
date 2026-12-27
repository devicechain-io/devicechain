// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// EdgeAgents lists the gateway devices with what their edge agents last reported.
func (r *SchemaResolver) EdgeAgents(ctx context.Context, args struct {
	Criteria rdb.Pagination
}) (*EdgeAgentSearchResultsResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).EdgeGateways(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	return &EdgeAgentSearchResultsResolver{M: found, S: r, C: ctx}, nil
}

// EdgeAgentSearchResultsResolver is a page of gateways.
type EdgeAgentSearchResultsResolver struct {
	M *model.EdgeGatewaySearchResults
	S *SchemaResolver
	C context.Context
}

func (r *EdgeAgentSearchResultsResolver) Results() []*EdgeAgentResolver {
	out := make([]*EdgeAgentResolver, len(r.M.Results))
	for i := range r.M.Results {
		out[i] = &EdgeAgentResolver{M: &r.M.Results[i], S: r.S, C: r.C}
	}
	return out
}

func (r *EdgeAgentSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.M.Pagination, S: r.S, C: r.C}
}

// EdgeAgentResolver is one gateway.
type EdgeAgentResolver struct {
	M *model.EdgeGateway
	S *SchemaResolver
	C context.Context
}

func (r *EdgeAgentResolver) Gateway() *DeviceResolver {
	return &DeviceResolver{M: r.M.Device, S: r.S, C: r.C}
}
func (r *EdgeAgentResolver) DeviceCount() int32 { return int32(r.M.Devices) }
func (r *EdgeAgentResolver) Status() *EdgeAgentStatusResolver {
	if r.M.Status == nil {
		return nil
	}
	return &EdgeAgentStatusResolver{M: r.M.Status}
}

// EdgeAgentStatusResolver is an agent's last report. Counts that can pass 32 bits are Floats.
type EdgeAgentStatusResolver struct{ M *model.EdgeAgent }

func (r *EdgeAgentStatusResolver) Version() string   { return r.M.Version }
func (r *EdgeAgentStatusResolver) Os() string        { return r.M.OS }
func (r *EdgeAgentStatusResolver) Arch() string      { return r.M.Arch }
func (r *EdgeAgentStatusResolver) StartedAt() string { return r.M.StartedAt.UTC().Format(time.RFC3339) }
func (r *EdgeAgentStatusResolver) ReportedAt() string {
	return r.M.ReportedAt.UTC().Format(time.RFC3339)
}
func (r *EdgeAgentStatusResolver) Overdue() bool            { return r.M.Overdue(time.Now()) }
func (r *EdgeAgentStatusResolver) BacklogEvents() float64   { return float64(r.M.BacklogEvents) }
func (r *EdgeAgentStatusResolver) BacklogBytes() float64    { return float64(r.M.BacklogBytes) }
func (r *EdgeAgentStatusResolver) DroppedEvents() float64   { return float64(r.M.DroppedEvents) }
func (r *EdgeAgentStatusResolver) CommandsEnabled() bool    { return r.M.CommandsEnabled }
func (r *EdgeAgentStatusResolver) WaitingCommands() float64 { return float64(r.M.WaitingCommands) }
