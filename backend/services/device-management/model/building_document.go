// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package model includes versioned building plans.
package model

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	gql "github.com/devicechain-io/dc-microservice/graphql"
)

type buildingPlan struct {
	SchemaVersion int             `json:"schemaVersion"`
	Frame         planFrame       `json:"frame"`
	Floors        []planFloor     `json:"floors"`
	Equipment     []planEquipment `json:"equipment,omitzero"`
	Pipes         []planPipe      `json:"pipes,omitzero"`
}

type planReference struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type planFrame struct {
	ID              string      `json:"id"`
	Token           string      `json:"token"`
	Revision        int32       `json:"revision"`
	Latitude        geo.Decimal `json:"latitude"`
	Longitude       geo.Decimal `json:"longitude"`
	ElevationMeters geo.Decimal `json:"elevationMeters"`
	YawDegrees      geo.Decimal `json:"yawDegrees"`
}

func (f planFrame) geoFrame() geo.Frame {
	return geo.Frame{OriginLat: float64(f.Latitude), OriginLon: float64(f.Longitude),
		OriginElevation: float64(f.ElevationMeters), YawDegrees: float64(f.YawDegrees)}
}

type planFloor struct {
	Key      string         `json:"key"`
	Name     string         `json:"name"`
	Short    string         `json:"short"`
	Order    int            `json:"order"`
	Z        float64        `json:"z"`
	Height   float64        `json:"height"`
	Backdrop PlanBackdrop   `json:"backdrop"`
	Rooms    []buildingRoom `json:"rooms"`
}

type PlanBackdrop struct {
	PictureToken   string      `json:"pictureToken"`
	WidthPx        int         `json:"widthPx"`
	HeightPx       int         `json:"heightPx"`
	Origin         planPoint   `json:"origin"`
	MetresPerPixel geo.Decimal `json:"metresPerPixel"`
	TurnDegrees    float64     `json:"turnDegrees"`
}

type planPoint [2]float64

type buildingRoom struct {
	Key     string         `json:"key"`
	Name    string         `json:"name"`
	Kind    string         `json:"kind"`
	Polygon []planPoint    `json:"polygon"`
	Area    *planReference `json:"area,omitempty"`
}

const maxPlanBytes = 1 << 20

// Only authoring accepts a caller-supplied document. Publication and
// rollback validate snapshots already stored by the server.
func decodeBuildingPlan(ctx context.Context, raw []byte, publish bool) (*buildingPlan, []byte, error) {
	if len(raw) > maxPlanBytes {
		return nil, nil, &InvalidArgumentError{Msg: "plan exceeds 1 MiB"}
	}
	p, doc, err := readBuildingDocument(raw, publish)
	if err != nil {
		return nil, nil, err
	}
	if err := p.checkPositions(ctx); err != nil {
		return nil, nil, err
	}
	if err := p.checkWrite(); err != nil {
		return nil, nil, err
	}
	return p, doc, nil
}

func (p *buildingPlan) writesEnabled() bool {
	return p.SchemaVersion == 1 ||
		p.SchemaVersion == 2 && BuildingV2Writes() ||
		p.SchemaVersion == 3 && BuildingV3Writes()
}

// Apply the same write policy to caller input and stored snapshots.
func (p *buildingPlan) checkWrite() error {
	if p.SchemaVersion == 1 {
		return nil
	}
	if !p.writesEnabled() {
		return &InvalidArgumentError{Msg: fmt.Sprintf("writing building plan v%d is disabled", p.SchemaVersion)}
	}
	for _, f := range p.Floors {
		if _, err := gql.StoredInt32("floor order", f.Order); err != nil {
			return &InvalidArgumentError{Msg: err.Error()}
		}
	}
	return nil
}

func (p *buildingPlan) checkPositions(ctx context.Context) error {
	if (len(p.Equipment) > 0 || len(p.Pipes) > 0) && !auth.CanReadInstalledPosition(ctx) {
		return auth.ErrForbidden
	}
	return nil
}

// Stored drafts and versions remain readable independently of the write switches.
func checkStoredPlanAccess(ctx context.Context, raw []byte) error {
	if auth.CanReadInstalledPosition(ctx) {
		return nil
	}
	var p buildingPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	return p.checkPositions(ctx)
}

// CompactPlan returns a stored plan in the encoding that the size limit counts, so that a
// client can save back unchanged what it read: jsonb spacing alone can exceed the limit.
func CompactPlan(raw []byte) (string, error) {
	_, doc, err := readBuildingDocument(raw, false)
	return string(doc), err
}

// readBuildingDocument validates both drafts and published snapshots.
// PostgreSQL can expand jsonb spacing and numbers, so only the compact
// encoding below counts against the budget when reading stored documents.
func readBuildingDocument(raw []byte, publish bool) (*buildingPlan, []byte, error) {
	var p buildingPlan
	if !utf8.Valid(raw) {
		return nil, nil, errors.New("plan contains invalid UTF-8")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, nil, err
	}
	if !planShape(json.NewDecoder(bytes.NewReader(raw)), reflect.TypeOf(p)) {
		return nil, nil, errors.New("unexpected, repeated, missing or null plan field")
	}
	f := p.Frame
	frame := f.geoFrame()
	if (p.SchemaVersion == 3) != (p.Equipment != nil) {
		return nil, nil, errors.New("equipment array required exclusively in plan v3")
	}
	if p.SchemaVersion != 3 && p.Pipes != nil {
		return nil, nil, errors.New("pipes require plan v3")
	}
	switch p.SchemaVersion {
	case 1:
		if len(p.Floors) != 1 || p.Floors[0].Order != 0 {
			return nil, nil, &InvalidArgumentError{Msg: "plan v1 requires exactly one floor at order 0 and elevation 0"}
		}
	case 2, 3:
		minFloors := 1
		if p.SchemaVersion == 2 {
			minFloors = 2
		}
		if len(p.Floors) < minFloors || len(p.Floors) > 60 {
			return nil, nil, fmt.Errorf("plan v%d requires %d to 60 floors", p.SchemaVersion, minFloors)
		}
	default:
		return nil, nil, errors.New("unsupported building plan version")
	}
	if !validPlanID(f.ID) || core.ValidateToken(f.Token) != nil || f.Revision < 1 {
		return nil, nil, errors.New("expected a frame revision")
	}
	if err := frame.Validate(); err != nil {
		return nil, nil, err
	}
	if err := p.validateFloors(publish); err != nil {
		return nil, nil, err
	}
	if err := p.validateEquipment(); err != nil {
		return nil, nil, &InvalidArgumentError{Msg: err.Error()}
	}
	doc, err := json.Marshal(p)
	if err != nil {
		return nil, nil, err
	}
	if len(doc) > maxPlanBytes {
		return nil, nil, &InvalidArgumentError{Msg: "plan exceeds 1 MiB"}
	}
	return &p, doc, nil
}

func (p *buildingPlan) validateFloors(publish bool) error {
	floorKeys := make(map[string]bool)
	roomKeys := make(map[string]bool)
	ground := false
	for i := range p.Floors {
		f := &p.Floors[i]
		if core.ValidateToken(f.Key) != nil {
			return fmt.Errorf("invalid floor key at index %d", i)
		}
		if floorKeys[f.Key] {
			return fmt.Errorf("duplicate floor %s", f.Key)
		}
		floorKeys[f.Key] = true
		ground = ground || f.Order == 0
		if err := f.validate(roomKeys); err != nil {
			if p.SchemaVersion == 1 {
				return err
			}
			if room, ok := errors.AsType[*RoomRefusal](err); ok {
				room.Floor = f.Key
				return room
			}
			return fmt.Errorf("floor %s: %w", f.Key, err)
		}
	}
	if !ground {
		return errors.New("missing ground floor at order zero")
	}
	if publish && len(roomKeys) == 0 {
		return errors.New("publishing requires a room")
	}
	// Preserve document order. Compare the rounded dimensions in millimetres
	// so adjoining floors can meet exactly even for decimal heights.
	ordered := slices.Clone(p.Floors)
	slices.SortFunc(ordered, func(a, b planFloor) int { return cmp.Compare(a.Order, b.Order) })
	for i := 1; i < len(ordered); i++ {
		lower, upper := ordered[i-1], ordered[i]
		if lower.Order == upper.Order || roundToScale(upper.Z-lower.Z, 3) < lower.Height {
			return fmt.Errorf("floors %s and %s overlap or disagree with their order", lower.Key, upper.Key)
		}
	}
	return nil
}

func (floor *planFloor) validate(roomKeys map[string]bool) error {
	b := floor.Backdrop
	floor.Z = roundToScale(floor.Z, 3)
	floor.Height = roundToScale(floor.Height, 3)
	if floor.Order == 0 && floor.Z != 0 {
		return &InvalidArgumentError{Msg: "the ground floor at order 0 must have elevation 0"}
	}
	if !planLabel(&floor.Name, 128) || !planLabel(&floor.Short, 16) ||
		floor.Height < geo.MinBoxSideM || floor.Height > geo.MaxBoxSideM ||
		floor.Z < -geo.MaxBoxDistanceM || roundToScale(floor.Z+floor.Height, 3) > geo.MaxBoxDistanceM {
		return errors.New("invalid floor label, elevation or height")
	}
	if core.ValidateToken(b.PictureToken) != nil || b.WidthPx <= 0 || b.HeightPx <= 0 || b.WidthPx > 40_000_000/b.HeightPx ||
		b.MetresPerPixel <= 0 || b.TurnDegrees < 0 || b.TurnDegrees >= 360 ||
		b.Origin[0] < 0 || b.Origin[0] > float64(b.WidthPx) || b.Origin[1] < 0 || b.Origin[1] > float64(b.HeightPx) {
		return errors.New("invalid plan calibration")
	}
	return validateRooms(floor.Rooms, b, roomKeys)
}

func (plan *buildingPlan) floor(key string) *planFloor {
	for i := range plan.Floors {
		if plan.Floors[i].Key == key {
			return &plan.Floors[i]
		}
	}
	return nil
}

func validPlanID(s string) bool {
	id, err := strconv.ParseInt(s, 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == s
}

func planLabel(s *string, limit int) bool {
	*s = strings.TrimSpace(*s)
	return *s != "" && !strings.ContainsRune(*s, 0) && utf8.RuneCountInString(*s) <= limit
}

// Unmarshal already checked syntax, scalar types, ranges and EOF. Walk the
// same tags exactly: the standard decoder folds case, ignores null and
// unknown fields, overwrites duplicates and pads or truncates fixed arrays.
func planShape(d *json.Decoder, typ reflect.Type) bool {
	v, err := d.Token()
	if err != nil || v == nil {
		return false
	}
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		fields := make(map[string]reflect.Type, typ.NumField())
		for i := range typ.NumField() {
			f := typ.Field(i)
			key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			fields[key] = f.Type
		}
		for d.More() {
			key, _ := d.Token()
			field := fields[key.(string)]
			if field == nil || !planShape(d, field) {
				return false
			}
			delete(fields, key.(string))
		}
		// Version checks govern the two optional document arrays.
		for key, field := range fields {
			if field.Kind() != reflect.Pointer && key != "equipment" && key != "pipes" {
				return false
			}
		}
	case reflect.Array, reflect.Slice:
		n := 0
		for d.More() {
			if !planShape(d, typ.Elem()) {
				return false
			}
			n++
		}
		if typ.Kind() == reflect.Array && n != typ.Len() {
			return false
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}
