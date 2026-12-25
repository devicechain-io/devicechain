// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

// What an owner serves must reach the collector exactly, generations past a GraphQL Int included.
func TestRouteComponentSurvivesTheWire(t *testing.T) {
	want := RouteComponentEvidence{Route: "MQTT5", Part: "LEASE_CLOSED", Generation: math.MaxInt64,
		Digest: bytes.Repeat([]byte{0xfe}, 32), AdmissionGeneration: math.MaxInt32 + 1}
	r := (&ReadinessEvidenceResolver{ReadinessEvidence{RouteComponents: []RouteComponentEvidence{want}}}).RouteComponents()
	require.Len(t, r, 1)
	served, err := json.Marshal(map[string]any{"routeComponents": []map[string]string{{"route": r[0].Route(), "part": r[0].Part(),
		"generation": r[0].Generation(), "digest": r[0].Digest(), "admissionGeneration": r[0].AdmissionGeneration()}}})
	require.NoError(t, err)
	var got ReadinessEvidence
	require.NoError(t, json.Unmarshal(served, &got))
	require.Equal(t, []RouteComponentEvidence{want}, got.RouteComponents)
}
