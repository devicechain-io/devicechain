// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"
)

func authorizeBuilding(ctx context.Context, right auth.Authority) error {
	if err := buildingAuthority(ctx, right); err != nil {
		return err
	}
	if !model.BuildingsPreview() {
		return model.ErrFeatureOff
	}
	return nil
}

func buildingAuthority(ctx context.Context, right auth.Authority) error {
	if err := auth.Authorize(ctx, right); err != nil {
		return err
	}
	if core.IsSystemContext(ctx) {
		return auth.ErrForbidden
	}
	return nil
}

type building struct{ b *model.Building }

func (r *building) Token() string            { return r.b.Token }
func (r *building) Name() string             { return r.b.Name }
func (r *building) UpdatedAt() string        { return *util.FormatTime(r.b.UpdatedAt) }
func (r *building) PublishedVersion() *int32 { return r.b.PublishedVersion }
func (r *building) PlacementEpoch() gql.ID   { return gql.ID(strconv.FormatInt(r.b.PlacementEpoch, 10)) }

type buildingPage struct {
	rows []*building
	page SearchResultsPaginationResolver
}

func (r *buildingPage) Results() []*building                         { return r.rows }
func (r *buildingPage) Pagination() *SearchResultsPaginationResolver { return &r.page }

func buildingRows(rows []model.Building) []*building {
	out := make([]*building, len(rows))
	for i := range rows {
		out[i] = &building{&rows[i]}
	}
	return out
}

func (r *SchemaResolver) Buildings(ctx context.Context, a struct{ Criteria rdb.Pagination }) (*buildingPage, error) {
	if err := authorizeBuilding(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	rows, page, err := r.GetApi(ctx).Buildings(ctx, a.Criteria)
	return &buildingPage{buildingRows(rows), SearchResultsPaginationResolver{M: page}}, err
}

func (r *SchemaResolver) BuildingsByToken(ctx context.Context, a struct{ Tokens []string }) ([]*building, error) {
	if err := authorizeBuilding(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	rows, err := r.GetApi(ctx).BuildingsByToken(ctx, a.Tokens)
	return buildingRows(rows), err
}

type buildingVersion struct{ v *model.BuildingVersion }

func (r *buildingVersion) Version() int32      { return r.v.Version }
func (r *buildingVersion) PublishedAt() string { return *util.FormatTime(r.v.CreatedAt) }
func (r *buildingVersion) PublishedBy() string { return r.v.PublishedBy }

func (r *SchemaResolver) BuildingVersions(ctx context.Context, a struct {
	Token    string
	Criteria *model.VersionListArgs
}) ([]*buildingVersion, error) {
	if err := authorizeBuilding(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	rows, err := r.GetApi(ctx).BuildingVersions(ctx, a.Token, a.Criteria)
	out := make([]*buildingVersion, len(rows))
	for i := range rows {
		out[i] = &buildingVersion{&rows[i]}
	}
	return out, err
}

type buildingDraft struct {
	b   *model.Building
	api *model.Api
}

func (r *buildingDraft) Document() (string, error) { return model.CompactPlan(r.b.Draft) }

func (r *buildingDraft) UpdatedAt() string { return *util.FormatTime(r.b.UpdatedAt) }

func (r *buildingDraft) SeveralFloors() bool { return model.BuildingV2Writes() }

func (r *buildingDraft) EquipmentWrites() bool { return model.BuildingV3Writes() }

func (r *SchemaResolver) BuildingDraft(ctx context.Context, a struct{ Token string }) (*buildingDraft, error) {
	if err := authorizeBuilding(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	b, err := r.GetApi(ctx).BuildingByToken(ctx, a.Token)
	if err != nil {
		return nil, err
	}
	return &buildingDraft{b, r.GetApi(ctx)}, nil
}

func (r *SchemaResolver) BuildingVersion(ctx context.Context, a struct {
	Token   string
	Version int32
}) (*string, error) {
	if err := authorizeBuilding(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	v, err := r.GetApi(ctx).BuildingVersion(ctx, a.Token, a.Version)
	if err != nil {
		return nil, err
	}
	doc, err := model.CompactPlan(v.Document)
	if err != nil {
		return nil, err
	}
	return &doc, nil
}

func (r *SchemaResolver) buildingWriter(ctx context.Context, positions bool) (string, error) {
	if err := authorizeBuilding(ctx, auth.DeviceWrite); err != nil {
		return "", err
	}
	return r.manualBuildingWriter(ctx, positions)
}

func (r *SchemaResolver) manualBuildingWriter(ctx context.Context, positions bool) (string, error) {
	if err := buildingAuthority(ctx, auth.DeviceWrite); err != nil {
		return "", err
	}
	c, _ := auth.ClaimsFromContext(ctx)
	if positions && positionWithheld(ctx) {
		return "", auth.ErrForbidden
	}
	if control.FromClaims(c, false) != control.ClassManual || c.Username == "" {
		return "", auth.ErrForbidden
	}
	if !r.GetApi(ctx).ConfirmBuildingWrite(ctx) {
		return "", errors.New("building writes require a confirmed single-release pod inventory")
	}
	return c.Username, nil
}

// Keep database and JSON diagnostics out of the response, preserving
// integrity classification, the model's typed stale-write refusal and the
// room of the caller's own plan that was refused.
type buildingFailure struct{ cause error }

func (buildingFailure) Error() string   { return "building change failed" }
func (e buildingFailure) Unwrap() error { return e.cause }
func buildingError(err error) error {
	if errors.Is(err, model.ErrFeatureOff) || actiongate.IsCode(err, actiongate.CodeMfaRequired) || actiongate.IsCode(err, actiongate.CodeStepUpRequired) {
		return err
	}
	if errors.Is(err, auth.ErrForbidden) {
		return auth.ErrForbidden
	}
	if room, ok := errors.AsType[*model.RoomRefusal](err); ok {
		return room
	}
	if invalid, ok := errors.AsType[*model.InvalidArgumentError](err); ok {
		return invalid
	}
	if err == nil || errors.Is(err, model.ErrBuildingConflict) || errors.Is(err, model.ErrPlacedElsewhere) || errors.Is(err, model.ErrBuildingPictureUnavailable) {
		return err
	}
	return buildingFailure{err}
}

func (r *SchemaResolver) CreateBuilding(ctx context.Context, a struct {
	Request struct{ Token, Name, Document string }
}) (*building, error) {
	if _, err := r.buildingWriter(ctx, false); err != nil {
		return nil, err
	}
	q := a.Request
	b, err := r.GetApi(ctx).CreateBuilding(ctx, q.Token, q.Name, q.Document)
	return &building{b}, buildingError(err)
}

func (r *SchemaResolver) DeleteBuilding(ctx context.Context, a struct{ Token, ExpectedUpdatedAt string }) (bool, error) {
	if _, err := r.manualBuildingWriter(ctx, false); err != nil {
		return false, err
	}
	deleted, err := r.GetApi(ctx).DeleteBuilding(ctx, a.Token, a.ExpectedUpdatedAt)
	return deleted, buildingError(err)
}

func (r *SchemaResolver) SaveBuildingDraft(ctx context.Context, a struct{ Token, ExpectedUpdatedAt, Document string }) (*building, error) {
	if _, err := r.buildingWriter(ctx, false); err != nil {
		return nil, err
	}
	b, err := r.GetApi(ctx).SaveBuildingDraft(ctx, a.Token, a.ExpectedUpdatedAt, a.Document)
	return &building{b}, buildingError(err)
}

func (r *SchemaResolver) RefreshBuildingFrame(ctx context.Context, a struct{ Token, ExpectedUpdatedAt string }) (*building, error) {
	if _, err := r.buildingWriter(ctx, false); err != nil {
		return nil, err
	}
	b, err := r.GetApi(ctx).RefreshBuildingFrame(ctx, a.Token, a.ExpectedUpdatedAt)
	return &building{b}, buildingError(err)
}

func (r *SchemaResolver) RollbackBuilding(ctx context.Context, a struct {
	Token, ExpectedUpdatedAt string
	Version                  int32
}) (*building, error) {
	if _, err := r.buildingWriter(ctx, false); err != nil {
		return nil, err
	}
	b, err := r.GetApi(ctx).RollbackBuilding(ctx, a.Token, a.Version, a.ExpectedUpdatedAt)
	return &building{b}, buildingError(err)
}
