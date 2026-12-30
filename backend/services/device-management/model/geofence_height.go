// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// EnvAreas3DPreview opts this instance in to storing three-dimensional geofences. It is an
// environment variable and not a configuration key so that a pod of the previous release can still
// parse the shared configuration during a rollout.
const EnvAreas3DPreview = "DC_AREAS_3D_PREVIEW"

// Areas3DPreviewEnabled reads the opt-in. A value it does not know refuses to start.
func Areas3DPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, EnvAreas3DPreview)
}

// maxGeoFenceHeightMeters bounds both ends of a height range, in metres from the ellipsoid.
const maxGeoFenceHeightMeters = 100_000

// ErrAreas3DOff refuses a three-dimensional geofence on an instance that has not opted in.
var ErrAreas3DOff = errors.New("geofences with a height are a Preview that is off on this instance; " +
	"an operator turns it on with areas3dPreview.enabled once every service runs this release")

// GeoFenceAltitude is a fence's height range, in metres above the WGS84 ellipsoid. Both ends are
// inside.
type GeoFenceAltitude struct {
	MinMeters *float64 `json:"minMeters"`
	MaxMeters *float64 `json:"maxMeters"`
}

// GeoFenceKinds lists the geometry kinds this instance accepts on write.
func (api *Api) GeoFenceKinds() []string {
	kinds := []string{GeoFenceKindPolygon2D}
	if api.Areas3D {
		kinds = append(kinds, GeoFenceKindPolygon25D, GeoFenceKindBox3D)
	}
	if api.Zones3D {
		kinds = append(kinds, GeoFenceKindPrism3D, GeoFenceKindCorridor3D)
	}
	return kinds
}

// admitGeoFenceKind is the write gate for the kinds a pod of the previous release cannot evaluate.
// Reading and evaluating a stored one is never gated.
func (api *Api) admitGeoFenceKind(canonical string) error {
	var geom GeoFenceGeometry
	if err := json.Unmarshal([]byte(canonical), &geom); err != nil {
		return err
	}
	if geom.Kind != GeoFenceKindPolygon2D && !api.Areas3D {
		return ErrAreas3DOff
	}
	return nil
}

// canonicalizeAltitude validates a height range and returns it in the stored form.
func canonicalizeAltitude(raw json.RawMessage) (json.RawMessage, error) {
	if raw == nil {
		return nil, fmt.Errorf("a %s geofence needs an altitude object with minMeters and maxMeters", GeoFenceKindPolygon25D)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil || probe == nil {
		return nil, errors.New("the geofence altitude must be a JSON object")
	}
	if err := rejectUnknownKeys(probe, geoFenceAltitudeKeys, "the geofence altitude"); err != nil {
		return nil, err
	}
	var band GeoFenceAltitude
	if err := json.Unmarshal(raw, &band); err != nil {
		return nil, fmt.Errorf("unable to parse the geofence altitude: %w", err)
	}
	if band.MinMeters == nil || band.MaxMeters == nil {
		return nil, errors.New("the geofence altitude needs both minMeters and maxMeters")
	}
	for _, v := range []float64{*band.MinMeters, *band.MaxMeters} {
		if math.Abs(v) > maxGeoFenceHeightMeters {
			return nil, fmt.Errorf("the geofence height %v is outside [-%d, %d] metres", v, maxGeoFenceHeightMeters, maxGeoFenceHeightMeters)
		}
	}
	if *band.MinMeters >= *band.MaxMeters {
		return nil, fmt.Errorf("the lowest height %v must be below the highest %v", *band.MinMeters, *band.MaxMeters)
	}
	return json.RawMessage(`{"minMeters":` + decimalJSON(*band.MinMeters) + `,"maxMeters":` + decimalJSON(*band.MaxMeters) + `}`), nil
}

// decimalJSON writes a number in the non-exponent form PostgreSQL stores, so the size measured on
// the canonical document is the size of the stored one (see canonicalRingsJSON).
func decimalJSON(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
