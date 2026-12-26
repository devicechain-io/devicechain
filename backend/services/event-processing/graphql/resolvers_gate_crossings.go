// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

// GateCrossings reads the passages through a gate, newest first. A passage says where a device was, so
// it takes location:read, as the device's positions do.
func (r *SchemaResolver) GateCrossings(ctx context.Context, args struct {
	GateToken   string
	DeviceToken *string
	StartTime   string
	EndTime     string
	PageSize    *int32
	After       *string
}) (*GateCrossingPageResolver, error) {
	if err := auth.Authorize(ctx, auth.LocationRead); err != nil {
		return nil, err
	}
	query := model.GateCrossingQuery{GateToken: args.GateToken, DeviceToken: args.DeviceToken}
	for _, bound := range []struct {
		name, text string
		to         *time.Time
	}{{"startTime", args.StartTime, &query.Start}, {"endTime", args.EndTime, &query.End}} {
		at, err := time.Parse(time.RFC3339Nano, bound.text)
		if err != nil {
			return nil, fmt.Errorf("%s %q is not an RFC 3339 timestamp", bound.name, bound.text)
		}
		*bound.to = at
	}
	if args.PageSize != nil {
		query.PageSize = *args.PageSize
	}
	if args.After != nil {
		query.After = *args.After
	}
	rows, more, next, err := r.Crossings.Passages(ctx, query)
	if err != nil {
		return nil, err
	}
	return &GateCrossingPageResolver{rows, more, next}, nil
}

// GateCrossingPageResolver exposes one page of passages.
type GateCrossingPageResolver struct {
	rows []model.GateCrossing
	more bool
	next *string
}

func (r *GateCrossingPageResolver) HasMore() bool      { return r.more }
func (r *GateCrossingPageResolver) EndCursor() *string { return r.next }
func (r *GateCrossingPageResolver) Crossings() []*GateCrossingResolver {
	out := make([]*GateCrossingResolver, len(r.rows))
	for i := range r.rows {
		out[i] = &GateCrossingResolver{r.rows[i]}
	}
	return out
}

// GateCrossingResolver exposes one passage.
type GateCrossingResolver struct{ m model.GateCrossing }

func (r *GateCrossingResolver) GateToken() string   { return r.m.GateToken }
func (r *GateCrossingResolver) DeviceToken() string { return r.m.DeviceToken }
func (r *GateCrossingResolver) CrossedAt() string {
	return r.m.CrossedAt.UTC().Format(time.RFC3339Nano)
}
func (r *GateCrossingResolver) Direction() string  { return strings.ToUpper(r.m.Direction) }
func (r *GateCrossingResolver) Side() float64      { return r.m.Side }
func (r *GateCrossingResolver) Up() float64        { return r.m.Up }
func (r *GateCrossingResolver) Speed() float64     { return r.m.Speed }
func (r *GateCrossingResolver) GapMillis() float64 { return r.m.GapMillis }
