// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package model includes the dormant stage-one building plan. Nothing in
// the running service calls the plan decoder or its geometry yet.
package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
)

type buildingPlan struct {
	SchemaVersion int         `json:"schemaVersion"`
	Frame         planFrame   `json:"frame"`
	Floors        []planFloor `json:"floors"`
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

// decodeBuildingPlan checks a complete v1 snapshot. Store only the returned
// bytes. Reference resolution and picture readiness belong to the caller.
func decodeBuildingPlan(raw []byte, publish bool) (*buildingPlan, []byte, error) {
	const maxPlanBytes = 1 << 20
	var p buildingPlan
	if len(raw) > maxPlanBytes || !utf8.Valid(raw) {
		return nil, nil, errors.New("plan exceeds 1 MiB or contains invalid UTF-8")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, nil, err
	}
	if !planShape(json.NewDecoder(bytes.NewReader(raw)), reflect.TypeOf(p)) {
		return nil, nil, errors.New("unexpected, repeated, missing or null plan field")
	}
	f := p.Frame
	frame := f.geoFrame()
	if p.SchemaVersion != 1 || len(p.Floors) != 1 || !validPlanID(f.ID) || core.ValidateToken(f.Token) != nil || f.Revision < 1 {
		return nil, nil, errors.New("expected plan v1 with a frame revision and one floor")
	}
	if err := frame.Validate(); err != nil {
		return nil, nil, err
	}
	floor := &p.Floors[0]
	b := floor.Backdrop
	floor.Z = roundToScale(floor.Z, 3)
	floor.Height = roundToScale(floor.Height, 3)
	if core.ValidateToken(floor.Key) != nil || !planLabel(&floor.Name, 128) || !planLabel(&floor.Short, 16) ||
		floor.Order != 0 || floor.Z != 0 || floor.Height < geo.MinBoxSideM || floor.Height > geo.MaxBoxSideM {
		return nil, nil, errors.New("invalid ground floor")
	}
	if core.ValidateToken(b.PictureToken) != nil || b.WidthPx <= 0 || b.HeightPx <= 0 || b.WidthPx > 40_000_000/b.HeightPx ||
		b.MetresPerPixel <= 0 || b.TurnDegrees < 0 || b.TurnDegrees >= 360 ||
		b.Origin[0] < 0 || b.Origin[0] > float64(b.WidthPx) || b.Origin[1] < 0 || b.Origin[1] > float64(b.HeightPx) {
		return nil, nil, errors.New("invalid plan calibration")
	}
	if publish && len(floor.Rooms) == 0 {
		return nil, nil, errors.New("publishing requires a room")
	}
	if err := validateRooms(floor.Rooms, b); err != nil {
		return nil, nil, err
	}
	doc, err := json.Marshal(p)
	if err != nil || len(doc) > maxPlanBytes {
		return nil, nil, errors.New("cannot encode plan within 1 MiB")
	}
	return &p, doc, nil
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
		for _, field := range fields {
			if field.Kind() != reflect.Pointer {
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
