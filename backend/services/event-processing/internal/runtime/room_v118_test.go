// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	dm "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/stretchr/testify/require"
)

// Keep the v1.18.0 envelope, containment table and CompileGeometry
// from internal/geofence/{geofence,compiled}.go independent of today's kinds.
// Adapt only the polygon compiler's result to the current fence set API.
func compileV118(document []byte) (geofence.Compiled, error) {
	type geometryEnvelope struct {
		Kind     string          `json:"kind"`
		Geometry json.RawMessage `json:"geometry"`
	}
	const KindPolygon2D = "POLYGON_2D"
	compilePolygon2D := func(_ json.RawMessage) (geofence.Compiled, error) {
		return geofence.CompileGeometry(document)
	}
	containment := map[string]func(raw json.RawMessage) (geofence.Compiled, error){
		KindPolygon2D: compilePolygon2D,
	}
	if len(document) == 0 {
		return geofence.Compiled{}, errors.New("the geometry document is empty")
	}
	env := geometryEnvelope{}
	if err := json.Unmarshal(document, &env); err != nil {
		return geofence.Compiled{}, fmt.Errorf("unreadable geometry envelope: %w", err)
	}
	compile, ok := containment[env.Kind]
	if !ok {
		return geofence.Compiled{}, fmt.Errorf("geometry kind %q cannot be evaluated by this engine", env.Kind)
	}
	return compile(env.Geometry)
}

func v118RoomSet(t *testing.T, set *dm.GeoFenceSetSnapshot) *geofence.FenceSet {
	t.Helper()
	require.Len(t, set.Fences, 1)
	f := set.Fences[0]
	_, err := compileV118(f.Geometry)
	require.ErrorContains(t, err, `geometry kind "PRISM_3D" cannot be evaluated`)
	return geofence.NewFenceSetFromFences(set.Version, []*geofence.Fence{geofence.NewErrorFence(f.Token, err)})
}
