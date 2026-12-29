// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LocalFramePlacement says where a local frame sits: its origin on the WGS84 ellipsoid and the
// compass heading its y axis points at.
type LocalFramePlacement struct {
	Latitude        float64 `gorm:"not null"`
	Longitude       float64 `gorm:"not null"`
	ElevationMeters float64 `gorm:"not null"`
	YawDegrees      float64 `gorm:"not null"`
}

// Geo is the placement as core/geo computes with it.
func (p LocalFramePlacement) Geo() geo.Frame {
	return geo.Frame{OriginLat: p.Latitude, OriginLon: p.Longitude, OriginElevation: p.ElevationMeters, YawDegrees: p.YawDegrees}
}

// LocalFrame is a named local coordinate frame of a tenant. The row holds the current placement;
// its newest placements are each a LocalFrameRevision.
type LocalFrame struct {
	gorm.Model
	rdb.TenantScoped
	rdb.TokenReference
	rdb.NamedEntity
	// Revision counts placements, from 1. A label edit does not change it.
	Revision int32 `gorm:"not null"`
	LocalFramePlacement
}

// DefaultOrder implements rdb.Sortable: newest first, token as the unique tiebreak.
func (LocalFrame) DefaultOrder() string {
	return "local_frames.created_at DESC, local_frames.token ASC"
}

// LocalFrameRevision is one immutable placement of a frame. Nothing updates a row here.
type LocalFrameRevision struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	rdb.TenantScoped
	LocalFrameId uint  `gorm:"not null"`
	Revision     int32 `gorm:"not null"`
	LocalFramePlacement
}

// LocalFrameCreateRequest describes a new frame.
type LocalFrameCreateRequest struct {
	Token           string
	Name            *string
	Description     *string
	Latitude        float64
	Longitude       float64
	ElevationMeters float64
	YawDegrees      *float64
}

// LocalFrameUpdateRequest is a partial update: an omitted field keeps its value.
type LocalFrameUpdateRequest struct {
	Name            dcgraphql.OptionalString
	Description     dcgraphql.OptionalString
	Latitude        dcgraphql.OptionalFloat64
	Longitude       dcgraphql.OptionalFloat64
	ElevationMeters dcgraphql.OptionalFloat64
	YawDegrees      dcgraphql.OptionalFloat64
}

// LocalFrameSearchCriteria pages the frames.
type LocalFrameSearchCriteria struct {
	rdb.Pagination
}

// LocalFrameSearchResults is one page of frames.
type LocalFrameSearchResults struct {
	Results    []LocalFrame
	Pagination rdb.SearchResultsPagination
}

func (f *LocalFrame) revisionRow() *LocalFrameRevision {
	return &LocalFrameRevision{LocalFrameId: f.ID, Revision: f.Revision, LocalFramePlacement: f.LocalFramePlacement}
}

// CreateLocalFrame creates a frame with its first revision.
func (api *Api) CreateLocalFrame(ctx context.Context, request *LocalFrameCreateRequest) (*LocalFrame, error) {
	if err := core.ValidateToken(request.Token); err != nil {
		return nil, fmt.Errorf("invalid local frame token %q: %w", request.Token, err)
	}
	created := &LocalFrame{
		TokenReference: rdb.TokenReference{Token: request.Token},
		NamedEntity: rdb.NamedEntity{Name: rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description)},
		Revision: 1,
		LocalFramePlacement: LocalFramePlacement{Latitude: request.Latitude, Longitude: request.Longitude,
			ElevationMeters: request.ElevationMeters},
	}
	if request.YawDegrees != nil {
		created.YawDegrees = *request.YawDegrees
	}
	if err := created.Geo().Validate(); err != nil {
		return nil, err
	}
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		return tx.Create(created.revisionRow()).Error
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateLocalFrame applies a partial update. A changed placement appends a revision. Fences drawn
// in the frame keep the placement they were saved with until they are saved again.
func (api *Api) UpdateLocalFrame(ctx context.Context, token string, request *LocalFrameUpdateRequest) (*LocalFrame, error) {
	var frame LocalFrame
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// The row lock orders concurrent edits, so each appends its own revision number.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", token).First(&frame).Error; err != nil {
			return err
		}
		cols := map[string]any{}
		if request.Name.Set {
			cols["name"] = request.Name.ApplyToNullString(frame.Name)
		}
		if request.Description.Set {
			cols["description"] = request.Description.ApplyToNullString(frame.Description)
		}
		before := frame.LocalFramePlacement
		for _, edit := range []struct {
			name, column string
			to           *float64
			from         dcgraphql.OptionalFloat64
		}{
			{"latitude", "latitude", &frame.Latitude, request.Latitude},
			{"longitude", "longitude", &frame.Longitude, request.Longitude},
			{"elevationMeters", "elevation_meters", &frame.ElevationMeters, request.ElevationMeters},
			{"yawDegrees", "yaw_degrees", &frame.YawDegrees, request.YawDegrees},
		} {
			if edit.from.Set && edit.from.Value == nil {
				return fmt.Errorf("%s cannot be cleared", edit.name)
			}
			if edit.from.Set {
				*edit.to = *edit.from.Value
				cols[edit.column] = *edit.to
			}
		}
		if frame.LocalFramePlacement != before {
			if err := frame.Geo().Validate(); err != nil {
				return err
			}
			frame.Revision++
			cols["revision"] = frame.Revision
			if err := tx.Create(frame.revisionRow()).Error; err != nil {
				return err
			}
			if err := tx.Where("local_frame_id = ? AND revision <= ?", frame.ID, frame.Revision-maxLocalFrameRevisions).
				Delete(&LocalFrameRevision{}).Error; err != nil {
				return err
			}
		}
		if err := rdb.UpdateLoaded(tx, &frame, frame.UpdatedAt, cols); err != nil {
			return err
		}
		return tx.First(&frame).Error // the stored version, as UpdateLoaded asks
	})
	if err != nil {
		return nil, err
	}
	return &frame, nil
}

// DeleteLocalFrame removes a frame and its revisions. Fences drawn in it are unaffected: each holds
// the placement it was saved with.
func (api *Api) DeleteLocalFrame(ctx context.Context, token string) (bool, error) {
	deleted := false
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		var frame LocalFrame
		found := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", token).Limit(1).Find(&frame)
		if found.Error != nil || found.RowsAffected == 0 {
			return found.Error
		}
		// CreateBuilding holds SHARE through insertion. Count in a fresh
		// statement after UPDATE has waited for any such creator.
		n, err := countReferencingOnTx(tx, &Building{}, "frame_id", frame.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrEntityInUse
		}
		if err := tx.Where("local_frame_id = ?", frame.ID).Delete(&LocalFrameRevision{}).Error; err != nil {
			return err
		}
		deleted = true
		return tx.Unscoped().Delete(&frame).Error
	}, readCommittedTx(db)...)
	return deleted && err == nil, err
}

// LocalFramesByToken gets frames by token.
func (api *Api) LocalFramesByToken(ctx context.Context, tokens []string) ([]*LocalFrame, error) {
	found := make([]*LocalFrame, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// LocalFrames lists frames.
func (api *Api) LocalFrames(ctx context.Context, criteria LocalFrameSearchCriteria) (*LocalFrameSearchResults, error) {
	results := make([]LocalFrame, 0)
	db, pag := api.RDB.ListOf(ctx, &LocalFrame{}, nil, criteria.Pagination)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}
	return &LocalFrameSearchResults{Results: results, Pagination: pag}, nil
}

// maxLocalFrameRevisions is how many placements of a frame are kept, the newest ones. A stored box
// holds its own copy of the placement, so it needs no revision.
const maxLocalFrameRevisions = 200

// LocalFrameRevisions lists the placements of a frame, newest first, up to 200. An unknown frame
// has none.
func (api *Api) LocalFrameRevisions(ctx context.Context, token string) ([]LocalFrameRevision, error) {
	found := make([]LocalFrameRevision, 0)
	frames, err := api.LocalFramesByToken(ctx, []string{token})
	if err != nil || len(frames) == 0 {
		return found, err
	}
	err = api.RDB.DB(ctx).Where("local_frame_id = ?", frames[0].ID).Order("revision DESC").
		Limit(maxLocalFrameRevisions).Find(&found).Error
	return found, err
}
