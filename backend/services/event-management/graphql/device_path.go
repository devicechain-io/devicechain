// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/geo"
)

// PathFrameInput is where a local frame sits. The caller passes the numbers, so this service needs
// no read of the service that owns the frames.
type PathFrameInput struct {
	Latitude        float64
	Longitude       float64
	ElevationMeters float64
	YawDegrees      *float64
}

// DevicePathResolver exposes one page of a path.
type DevicePathResolver struct {
	M     model.DevicePathPage
	Frame *geo.Frame
	S     *SchemaResolver
	C     context.Context
}

func (r *DevicePathResolver) HasMore() bool      { return r.M.HasMore }
func (r *DevicePathResolver) EndCursor() *string { return r.M.EndCursor }

func (r *DevicePathResolver) Points() []*DevicePathPointResolver {
	return mapResolvers(r.M.Points, func(m model.LocationEvent) *DevicePathPointResolver {
		p := &DevicePathPointResolver{location: &LocationEventResolver{M: m, S: r.S, C: r.C}}
		if r.Frame != nil {
			elevation := r.Frame.OriginElevation
			if m.Elevation.Valid {
				elevation = m.Elevation.Float64
			}
			at := r.Frame.ToLocal(m.Latitude.Float64, m.Longitude.Float64, elevation)
			p.x, p.y = &at.X, &at.Y
			if m.Elevation.Valid {
				p.z = &at.Z
			}
		}
		return p
	})
}

// DevicePathPointResolver exposes one position of a path.
type DevicePathPointResolver struct {
	location *LocationEventResolver
	x, y, z  *float64
}

func (r *DevicePathPointResolver) Location() *LocationEventResolver { return r.location }
func (r *DevicePathPointResolver) X() *float64                      { return r.x }
func (r *DevicePathPointResolver) Y() *float64                      { return r.y }
func (r *DevicePathPointResolver) Z() *float64                      { return r.z }

// DevicePath reads where a device was, oldest first.
func (r *SchemaResolver) DevicePath(ctx context.Context, args struct {
	DeviceToken string
	StartTime   string
	EndTime     string
	Frame       *PathFrameInput
	PageSize    *int32
	After       *string
}) (*DevicePathResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.LocationRead); err != nil {
		return nil, err
	}
	start, end, err := pathWindow(args.StartTime, args.EndTime)
	if err != nil {
		return nil, err
	}
	query := model.DevicePathQuery{DeviceToken: args.DeviceToken, Start: start, End: end}
	if args.PageSize != nil {
		query.PageSize = *args.PageSize
	}
	if args.After != nil {
		query.After = *args.After
	}
	var frame *geo.Frame
	if f := args.Frame; f != nil {
		frame = f.frame()
		if err := frame.Validate(); err != nil {
			return nil, err
		}
	}
	found, err := r.GetApi(ctx).DevicePath(ctx, query)
	if err != nil {
		return nil, err
	}
	return &DevicePathResolver{M: *found, Frame: frame, S: r, C: ctx}, nil
}

func pathWindow(start, end string) (time.Time, time.Time, error) {
	from, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("startTime %q is not an RFC 3339 timestamp", start)
	}
	to, err := time.Parse(time.RFC3339Nano, end)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("endTime %q is not an RFC 3339 timestamp", end)
	}
	return from, to, nil
}

func (f PathFrameInput) frame() *geo.Frame {
	frame := &geo.Frame{OriginLat: f.Latitude, OriginLon: f.Longitude, OriginElevation: f.ElevationMeters}
	if f.YawDegrees != nil {
		frame.YawDegrees = *f.YawDegrees
	}
	return frame
}
