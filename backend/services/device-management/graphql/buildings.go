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
	"github.com/devicechain-io/dc-microservice/geo"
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

type buildingPlan struct {
	b         *building
	floor     *buildingFloor
	floors    []*buildingFloor
	pins      []*placement
	equipment []*buildingEquipment
	pipes     []*buildingPipe
	fences    []*roomFence
	withheld  bool
}

type buildingRoom struct {
	floor     string
	key, name string
	polygon   []*localPoint
	devices   []*DeviceResolver
}

type buildingPicture struct{ b model.PlanBackdrop }

func (r *buildingPicture) Token() string           { return r.b.PictureToken }
func (r *buildingPicture) WidthPx() int32          { return int32(r.b.WidthPx) }
func (r *buildingPicture) HeightPx() int32         { return int32(r.b.HeightPx) }
func (r *buildingPicture) OriginX() float64        { return r.b.Origin[0] }
func (r *buildingPicture) OriginY() float64        { return r.b.Origin[1] }
func (r *buildingPicture) MetresPerPixel() float64 { return float64(r.b.MetresPerPixel) }
func (r *buildingPicture) TurnDegrees() float64    { return r.b.TurnDegrees }

type placement struct {
	token string
	floor *string
	room  *string
	point *localPoint
}

type localPoint struct{ x, y, z float64 }

func (r *buildingPlan) Building() *building        { return r.b }
func (r *buildingPlan) Floor() *buildingFloor      { return r.floor }
func (r *buildingPlan) Placements() []*placement   { return r.pins }
func (r *buildingPlan) PositionWithheld() bool     { return r.withheld }
func (r *buildingRoom) Key() string                { return r.key }
func (r *buildingRoom) Name() string               { return r.name }
func (r *buildingRoom) Polygon() []*localPoint     { return r.polygon }
func (r *buildingRoom) Devices() []*DeviceResolver { return r.devices }
func (r *placement) DeviceToken() string           { return r.token }
func (r *placement) RoomKey() *string              { return r.room }
func (r *placement) Point() *localPoint            { return r.point }
func (r *localPoint) X() float64                   { return r.x }
func (r *localPoint) Y() float64                   { return r.y }
func (r *localPoint) Z() float64                   { return r.z }

func (r *SchemaResolver) PublishedBuilding(ctx context.Context, a struct{ Token string }) (*buildingPlan, error) {
	if err := authorizeBuilding(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	live, err := r.GetApi(ctx).PublishedBuilding(ctx, a.Token)
	if err != nil {
		return nil, err
	}
	floors, ground, err := live.Floors()
	if err != nil {
		return nil, errors.New("invalid published floor")
	}
	out := &buildingPlan{b: &building{live.Building}, withheld: positionWithheld(ctx)}
	out.addEquipment(live)
	rooms := make(map[string]*buildingRoom)
	for _, f := range floors {
		level := &buildingFloor{key: f.Key, name: f.Name, short: f.Short, order: f.Order, z: f.Z, height: f.Height}
		out.floors = append(out.floors, level)
		if f.Key == ground.Key {
			out.floor = level
		}
		if !out.withheld {
			level.picture = &buildingPicture{f.Backdrop}
		}
		for _, room := range f.Rooms {
			entry := &buildingRoom{floor: f.Key, key: room.Key, name: room.Name}
			for _, p := range room.Polygon {
				entry.polygon = append(entry.polygon, &localPoint{x: p[0], y: p[1]})
			}
			rooms[room.Key] = entry
			level.rooms = append(level.rooms, entry)
		}
	}
	if live.RoomFences != nil {
		out.fences = make([]*roomFence, 0, len(live.RoomFences))
	}
	for _, owner := range live.RoomFences {
		room := rooms[owner.SpaceKey]
		if room == nil {
			return nil, model.ErrBuildingConflict
		}
		out.fences = append(out.fences, &roomFence{room.key, room.name, owner.Token})
	}
	devices := make(map[uint]*DeviceResolver)
	for _, d := range live.Devices {
		devices[d.ID] = &DeviceResolver{M: *d}
	}
	for _, p := range live.Placements {
		pin := &placement{token: p.DeviceToken, room: p.SpaceKey}
		out.pins = append(out.pins, pin)
		if p.SpaceKey == nil {
			continue
		}
		room := rooms[*p.SpaceKey]
		if room == nil || room.floor != p.FloorKey || devices[p.DeviceId] == nil {
			return nil, errors.New("inconsistent published placement")
		}
		pin.floor = &p.FloorKey
		room.devices = append(room.devices, devices[p.DeviceId])
		if !out.withheld {
			pin.point = &localPoint{float64(*p.XMm) / 1000, float64(*p.YMm) / 1000, float64(*p.ZMm) / 1000}
		}
	}
	return out, nil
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

func (r *buildingDraft) RoomRules(ctx context.Context) bool { return r.api.RoomRules(ctx) }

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

func buildingEpoch(id gql.ID) (int64, error) {
	n, err := strconv.ParseInt(string(id), 10, 64)
	if err != nil || n < 0 {
		return 0, &model.InvalidArgumentError{Msg: "invalid placement epoch"}
	}
	return n, nil
}

// PublishBuilding needs the position right too: the epoch and the lost pins it leaves show
// whether a device stood in the part of a room the new plan cut off.
func (r *SchemaResolver) PublishBuilding(ctx context.Context, a struct {
	Token, ExpectedUpdatedAt string
	ExpectedEpoch            gql.ID
	RoomConfirmations        *[]model.ZoneConfirmation
}) (*buildingVersion, error) {
	actor, err := r.buildingWriter(ctx, true)
	if err != nil {
		return nil, err
	}
	epoch, err := buildingEpoch(a.ExpectedEpoch)
	if err != nil {
		return nil, err
	}
	var approvals []model.ZoneConfirmation
	if a.RoomConfirmations != nil {
		if err := requireFenceAuthoring(ctx); err != nil {
			return nil, err
		}
		approvals = *a.RoomConfirmations
	}
	v, err := r.GetApi(ctx).PublishBuilding(ctx, a.Token, a.ExpectedUpdatedAt, epoch, actor, approvals...)
	return &buildingVersion{v}, buildingError(err)
}

type PlacementInput struct {
	Building, DeviceToken string
	Version               int32
	ExpectedEpoch         gql.ID
}

type placeInput struct {
	PlacementInput
	RoomKey string
	Point   geo.Local
}

func (r *SchemaResolver) PlaceDevice(ctx context.Context, a struct{ Request placeInput }) (gql.ID, error) {
	return r.editPin(ctx, a.Request.PlacementInput, a.Request.RoomKey, &a.Request.Point)
}

func (r *SchemaResolver) UnplaceDevice(ctx context.Context, a struct{ Request PlacementInput }) (gql.ID, error) {
	return r.editPin(ctx, a.Request, "", nil)
}

func (r *SchemaResolver) editPin(ctx context.Context, q PlacementInput, room string, point *geo.Local) (gql.ID, error) {
	actor, err := r.buildingWriter(ctx, true)
	if err != nil {
		return "", err
	}
	epoch, err := buildingEpoch(q.ExpectedEpoch)
	if err != nil {
		return "", err
	}
	edit := model.PlacementEdit{Target: model.PlacementRevision{Version: q.Version, Epoch: epoch}, DeviceToken: q.DeviceToken, UpdatedBy: actor}
	next, err := r.GetApi(ctx).BuildingPlacement(ctx, q.Building, edit, room, point)
	return gql.ID(strconv.FormatInt(next, 10)), buildingError(err)
}
