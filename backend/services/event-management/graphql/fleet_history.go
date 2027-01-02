// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/internal/grouphistory"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/limit"
)

func (s *SchemaResolver) FleetMeasurementSeries(ctx context.Context, args struct {
	GroupToken, Name, Unit, From, To string
	IntervalSeconds, MaxAgeSeconds   int32
}) (*fleetHistory, error) {
	if !gqlcore.TakeRequestBudget(ctx, "fleetMeasurementSeries", 1, 1) {
		return nil, limit.Exceeded("fleet series per operation", 2, 1)
	}
	from, err := time.Parse(time.RFC3339, args.From)
	if err != nil {
		return nil, err
	}
	to, err := time.Parse(time.RFC3339, args.To)
	if err != nil {
		return nil, err
	}
	result, err := s.History.Series(ctx, args.GroupToken, fleetseries.Grid{
		Name: args.Name, Unit: args.Unit, From: from, To: to,
		Interval: wholeSeconds(args.IntervalSeconds), MaxAge: wholeSeconds(args.MaxAgeSeconds),
	})
	if err != nil {
		return nil, err
	}
	return &fleetHistory{result}, nil
}

// wholeSeconds cannot overflow: a GraphQL Int has 32 bits, and that many seconds fit in a Duration.
func wholeSeconds(n int32) time.Duration { return time.Duration(n) * time.Second }

type fleetHistory struct{ series *grouphistory.Series }

func (r *fleetHistory) Membership() string   { return "members as of today" }
func (r *fleetHistory) CalculatedAt() string { return r.series.CalculatedAt.Format(time.RFC3339Nano) }
func (r *fleetHistory) Revisable() bool      { return true }
func (r *fleetHistory) EmptyGroup() bool     { return r.series.Points[0].Expected == 0 }
func (r *fleetHistory) Points() []*historyPoint {
	out := make([]*historyPoint, len(r.series.Points))
	for i, point := range r.series.Points {
		out[i] = &historyPoint{point}
	}
	return out
}

type historyPoint struct{ p fleetseries.Point }

func (r *historyPoint) At() string      { return r.p.At.Format(time.RFC3339Nano) }
func (r *historyPoint) Expected() int32 { return int32(r.p.Expected) }
func (r *historyPoint) Count() int32    { return int32(r.p.Count) }
func (r *historyPoint) Stale() int32    { return int32(r.p.Stale) }
func (r *historyPoint) Missing() int32  { return int32(r.p.Missing) }
func (r *historyPoint) Partial() bool   { return r.p.Partial }
func (r *historyPoint) Statistics() *historyStats {
	if r.p.Stats == nil {
		return nil
	}
	return &historyStats{r.p.Stats}
}

type historyStats struct{ stats *fleetseries.Statistics }

func (r *historyStats) Sum() float64     { return r.stats.Sum }
func (r *historyStats) Average() float64 { return r.stats.Average }
func (r *historyStats) Min() float64     { return r.stats.Min }
func (r *historyStats) Max() float64     { return r.stats.Max }
