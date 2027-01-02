// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

type DwellBandInput struct{ MinZ, MaxZ float64 }

func (r *SchemaResolver) LocalDwellGrid(ctx context.Context, args struct {
	DeviceTokens []string
	StartTime    string
	EndTime      string
	Frame        PathFrameInput
	MinX, MaxX   float64
	MinY, MaxY   float64
	CellSize     float64
	Band         DwellBandInput
}) (*DwellGridResolver, error) {
	if err := auth.Authorize(ctx, auth.LocationRead); err != nil {
		return nil, err
	}
	start, end, err := pathWindow(args.StartTime, args.EndTime)
	if err != nil {
		return nil, err
	}
	grid := model.DwellGrid{
		Frame:    *args.Frame.frame(),
		CellSize: args.CellSize,
		Band:     &model.DwellBand{MinZ: args.Band.MinZ, MaxZ: args.Band.MaxZ},
		MinX:     args.MinX,
		MaxX:     args.MaxX,
		MinY:     args.MinY,
		MaxY:     args.MaxY,
	}
	result, err := r.GetApi(ctx).LocalDwellGrid(ctx, model.DwellQuery{
		DeviceTokens: args.DeviceTokens, Start: start, End: end, Grid: grid,
	})
	if err != nil {
		return nil, err
	}
	return &DwellGridResolver{result}, nil
}

type DwellGridResolver struct{ result *model.DwellResult }

func (r *DwellGridResolver) Coverage() float64        { return r.result.Coverage }
func (r *DwellGridResolver) CreditedSeconds() float64 { return r.result.Credited.Seconds() }
func (r *DwellGridResolver) Excluded() *DwellExcludedResolver {
	return &DwellExcludedResolver{r.result.Excluded}
}

func (r *DwellGridResolver) Cells() []*DwellCellResolver {
	cells := make([]*DwellCellResolver, 0, len(r.result.Cells))
	for cell, duration := range r.result.Cells {
		cells = append(cells, &DwellCellResolver{cell, duration})
	}
	slices.SortFunc(cells, func(a, b *DwellCellResolver) int {
		if a.cell.Y != b.cell.Y {
			return a.cell.Y - b.cell.Y
		}
		return a.cell.X - b.cell.X
	})
	return cells
}

type DwellCellResolver struct {
	cell     model.DwellCell
	duration time.Duration
}

func (r *DwellCellResolver) X() int32               { return int32(r.cell.X) }
func (r *DwellCellResolver) Y() int32               { return int32(r.cell.Y) }
func (r *DwellCellResolver) DeviceSeconds() float64 { return r.duration.Seconds() }

type DwellExcludedResolver struct{ e model.DwellExcluded }

func (r *DwellExcludedResolver) Unsupported() float64 { return r.e.Unsupported.Seconds() }
func (r *DwellExcludedResolver) LongGap() float64     { return r.e.LongGap.Seconds() }
func (r *DwellExcludedResolver) InvalidFix() float64  { return r.e.InvalidFix.Seconds() }
func (r *DwellExcludedResolver) OutsideXY() float64   { return r.e.OutsideXY.Seconds() }
func (r *DwellExcludedResolver) OutsideZ() float64    { return r.e.OutsideZ.Seconds() }
