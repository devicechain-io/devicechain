// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrAreaConflict refuses an area save made from a stale copy.
var ErrAreaConflict = rdb.NewStaleWriteError("area")

// Create a new area type.
func (api *Api) CreateAreaType(ctx context.Context, request *AreaTypeCreateRequest) (*AreaType, error) {
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	semanticTypes, err := api.semanticTypesOnCreate(ctx, request.SemanticTypes)
	if err != nil {
		return nil, err
	}
	created := &AreaType{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		BrandedEntity: rdb.BrandedEntity{
			ImageUrl:        rdb.NullStrOf(request.ImageUrl),
			Icon:            rdb.NullStrOf(request.Icon),
			BackgroundColor: rdb.NullStrOf(request.BackgroundColor),
			ForegroundColor: rdb.NullStrOf(request.ForegroundColor),
			BorderColor:     rdb.NullStrOf(request.BorderColor),
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		SemanticTypes: semanticTypes,
	}
	result := api.RDB.DB(ctx).Create(created)
	if result.Error != nil {
		return nil, result.Error
	}
	return created, nil
}

// Update an existing area type, applying only the fields the caller actually
// sent. The entity is looked up by the `token` ARGUMENT — the request payload no
// longer carries one, which closes two defects at once: an update can no longer
// move an area type's token, and the mandatory `token` argument is no longer dead.
// It used to be ignored entirely in favour of request.Token, so a caller naming one
// type in the argument and another in the payload silently updated the second and
// got a 200 back for it.
//
// Only named columns are written; omitted fields remain untouched even when
// another writer changes them after the read. Null clears a nullable field.
func (api *Api) UpdateAreaType(ctx context.Context, token string,
	request *AreaTypeUpdateRequest) (*AreaType, error) {
	matches, err := api.AreaTypesByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	found := matches[0]
	assignments := map[string]any{}
	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(found.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(found.Description)
	}
	if request.ImageUrl.Set {
		assignments["image_url"] = request.ImageUrl.ApplyToNullString(found.ImageUrl)
	}
	if request.Icon.Set {
		assignments["icon"] = request.Icon.ApplyToNullString(found.Icon)
	}
	if request.BackgroundColor.Set {
		assignments["background_color"] = request.BackgroundColor.ApplyToNullString(found.BackgroundColor)
	}
	if request.ForegroundColor.Set {
		assignments["foreground_color"] = request.ForegroundColor.ApplyToNullString(found.ForegroundColor)
	}
	if request.BorderColor.Set {
		assignments["border_color"] = request.BorderColor.ApplyToNullString(found.BorderColor)
	}
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(found.Metadata)))
	if err != nil {
		return nil, err
	}
	if request.Metadata.Set {
		assignments["metadata"] = metadataJSON
	}
	semanticTypes, err := api.semanticTypesOnUpdate(ctx, request.SemanticTypes, found.SemanticTypes)
	if err != nil {
		return nil, err
	}

	if request.SemanticTypes.Set {
		assignments["semantic_types"] = semanticTypes
	}

	if len(assignments) == 0 {
		return found, nil
	}
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		res := rdb.AdvancingFrom(tx, found.UpdatedAt).Model(found).Omit(clause.Associations).
			Where("id = ?", found.ID).Updates(assignments)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}); err != nil {
		return nil, err
	}
	matches, err = api.AreaTypesById(ctx, []uint{found.ID})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return matches[0], nil
}

// Get area types by id.
func (api *Api) AreaTypesById(ctx context.Context, ids []uint) ([]*AreaType, error) {
	return rdb.FindByIds[AreaType](api.RDB.DB(ctx), ids)
}

// Get area types by token.
func (api *Api) AreaTypesByToken(ctx context.Context, tokens []string) ([]*AreaType, error) {
	found := make([]*AreaType, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Search for area types that meet criteria.
func (api *Api) AreaTypes(ctx context.Context, criteria AreaTypeSearchCriteria) (*AreaTypeSearchResults, error) {
	results := make([]AreaType, 0)
	db, pag := api.RDB.ListOf(ctx, &AreaType{}, nil, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	// Wrap as search results.
	return &AreaTypeSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// Create a new area.
func (api *Api) CreateArea(ctx context.Context, request *AreaCreateRequest) (*Area, error) {
	atmatches, err := api.AreaTypesByToken(ctx, []string{request.AreaTypeToken})
	if err != nil {
		return nil, err
	}
	if len(atmatches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	created := &Area{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		AreaTypeId: atmatches[0].ID,
		AreaType:   atmatches[0],
	}
	if request.BoundaryFenceToken != nil {
		created.BoundaryFenceToken = rdb.NullStrOf(request.BoundaryFenceToken)
	}
	// The fence is checked and the area written in ONE transaction holding the fence's row lock,
	// so a concurrent delete of the fence cannot slip between them (see DeleteGeoFence).
	var change membershipChange
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if created.BoundaryFenceToken.Valid {
			if err := lockGeoFenceOnTx(tx, created.BoundaryFenceToken.String); err != nil {
				return err
			}
		}
		// Never the association: the parent was read before this write, and saving it back would
		// insert it again if it was deleted meanwhile.
		if err := tx.Omit(clause.Associations).Create(created).Error; err != nil {
			return err
		}
		change, err = api.enrollNewEntitiesOnTx(ctx, tx, "area", []uint{created.ID})
		if err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}
	api.afterMembershipRecompute(ctx, "area", created.ID, change)
	return created, nil
}

// Update an existing area, applying only the fields the caller actually sent.
// Looked up by the `token` ARGUMENT; the payload no longer carries a token, so the
// argument is no longer dead and a token move is unrepresentable rather than merely
// refused.
//
// When expectedUpdatedAt is supplied, refuse a stale copy before validation and
// guard the write against another writer moving the row after the read.
func (api *Api) UpdateArea(ctx context.Context, token string, expectedUpdatedAt *string,
	request *AreaUpdateRequest) (*Area, error) {
	matches, err := api.AreasByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	current := matches[0]
	if err := rdb.RefuseIfMoved(current.UpdatedAt, expectedUpdatedAt, ErrAreaConflict); err != nil {
		return nil, err
	}
	assignments := map[string]any{}

	// The type hop resolves BEFORE anything is written, so an unknown area type
	// refuses the WHOLE update rather than applying the fields it liked first. The
	// nil guard is not decoration: the preload comes back nil for a dangling FK, and
	// the comparison this replaces dereferenced it unconditionally.
	currentTypeToken := ""
	if current.AreaType != nil {
		currentTypeToken = current.AreaType.Token
	}
	retypeTo, retype, err := resolveRequiredTypeRef(request.AreaTypeToken, currentTypeToken, "areaTypeToken")
	if err != nil {
		return nil, err
	}
	if retype {
		types, err := api.AreaTypesByToken(ctx, []string{retypeTo})
		if err != nil {
			return nil, err
		}
		if len(types) == 0 {
			return nil, gorm.ErrRecordNotFound
		}
		assignments["area_type_id"] = types[0].ID
	}

	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(current.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(current.Description)
	}
	if request.Metadata.Set {
		metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(current.Metadata)))
		if err != nil {
			return nil, err
		}
		assignments["metadata"] = metadataJSON
	}

	// A NEW link is checked, and the area written, in one transaction holding the fence's row lock
	// (see DeleteGeoFence); an unknown fence refuses the whole update.
	linkTo := ""
	if request.BoundaryFenceToken.Set {
		proposed := request.BoundaryFenceToken.ApplyToNullString(current.BoundaryFenceToken)
		assignments["boundary_fence_token"] = nil
		if proposed.Valid {
			assignments["boundary_fence_token"] = proposed.String
		}
		if proposed.Valid {
			linkTo = proposed.String
		}
	}
	if len(assignments) == 0 {
		return current, nil
	}

	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if linkTo != "" {
			if err := lockGeoFenceOnTx(tx, linkTo); err != nil {
				return err
			}
		}
		// Only requested columns are written: an omitted boundary must never restore
		// a stale link after another writer unlinked the area and deleted the fence.
		if expectedUpdatedAt != nil {
			return rdb.UpdateIfUnmoved(tx, current, current.UpdatedAt, assignments, ErrAreaConflict)
		}
		res := rdb.AdvancingFrom(tx, current.UpdatedAt).Model(current).Omit(clause.Associations).
			Where("id = ?", current.ID).Updates(assignments)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}); err != nil {
		return nil, err
	}
	matches, err = api.AreasByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return matches[0], nil
}

// Get areas by id.
func (api *Api) AreasById(ctx context.Context, ids []uint) ([]*Area, error) {
	return rdb.FindByIds[Area](api.RDB.DB(ctx).Preload("AreaType"), ids)
}

// Get areas by token.
func (api *Api) AreasByToken(ctx context.Context, tokens []string) ([]*Area, error) {
	found := make([]*Area, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Preload("AreaType"), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Search for areas that meet criteria.
func (api *Api) Areas(ctx context.Context, criteria AreaSearchCriteria) (*AreaSearchResults, error) {
	results := make([]Area, 0)
	db, pag := api.RDB.ListOf(ctx, &Area{}, func(result *gorm.DB) *gorm.DB {
		if criteria.AreaTypeToken != nil {
			result = result.Where("area_type_id = (?)",
				api.RDB.DB(ctx).Model(&AreaType{}).Select("id").Where("token = ?", criteria.AreaTypeToken))
		}
		return result.Preload("AreaType")
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	// Wrap as search results.
	return &AreaSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// lockGeoFenceOnTx refuses an area boundary that names no fence (a link to nothing would read back
// as "this area has a boundary" and then fail where it is used), and holds the fence's row lock for
// the rest of tx. DeleteGeoFence takes the same lock before it looks for areas naming the fence, so
// the check and the area write cannot be split by a delete.
func lockGeoFenceOnTx(tx *gorm.DB, token string) error {
	var fence GeoFence
	res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", token).Limit(1).Find(&fence)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: boundaryFenceToken %q names no geofence", gorm.ErrRecordNotFound, token)
	}
	return nil
}
