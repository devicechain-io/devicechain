// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/limit"
	"gorm.io/gorm"
)

type reportedPosition struct{ d model.BuildingDevice }

func (r *reportedPosition) Token() string      { return r.d.Token }
func (r *reportedPosition) Version() string    { return r.d.Version }
func (r *reportedPosition) Status() string     { return string(r.d.Status) }
func (r *reportedPosition) Room() *string      { return optional(r.d.Room) }
func (r *reportedPosition) Accuracy() *float64 { return r.d.Accuracy }
func (r *reportedPosition) FixTime() *string {
	if r.d.FixedAt == nil {
		return nil
	}
	return gql.FormatTime(*r.d.FixedAt)
}

func (r *reportedPosition) Floor() (*int32, error) {
	if r.d.Floor == 0 {
		return nil, nil
	}
	n, err := gql.StoredInt32("visible floor number", r.d.Floor)
	return &n, err
}

func (r *reportedPosition) Position() *localPoint {
	if r.d.Point == nil {
		return nil
	}
	return &localPoint{r.d.Point.X, r.d.Point.Y, r.d.Point.Z}
}

// BuildingReportedPositions needs the general location right: the installed-only one never opens a live fix.
func (r *SchemaResolver) BuildingReportedPositions(ctx context.Context, a struct {
	Token        string
	DeviceTokens []string
}) (*[]*reportedPosition, error) {
	for _, right := range []auth.Authority{auth.DeviceRead, auth.LocationRead} {
		if _, err := auth.AuthorizeScoped(ctx, right); err != nil {
			return nil, err
		}
	}
	if core.IsSystemContext(ctx) {
		return nil, auth.ErrForbidden
	}
	if !model.BuildingsPreview() {
		return nil, nil
	}
	rows, err := r.GetApi(ctx).BuildingDevices(ctx, a.Token, a.DeviceTokens)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if over, ok := limit.As(err); ok {
		return nil, over
	}
	if errors.Is(err, model.ErrReportedPositionsUnavailable) {
		return nil, model.ErrReportedPositionsUnavailable
	}
	if err != nil {
		return nil, buildingError(err)
	}
	out := make([]*reportedPosition, len(rows))
	for i, d := range rows {
		out[i] = &reportedPosition{d}
	}
	return &out, nil
}
