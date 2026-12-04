// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// Each field a marker binds refuses on its own; the control is the matching row.
func TestMarkerMismatchNamesEachField(t *testing.T) {
	ok := markerRow{InstanceID: "acme", Database: "acme", ProtocolVersion: ProtocolVersion,
		RoutingVersion: RoutingVersion, BucketCount: BucketCount}
	require.Empty(t, ok.mismatch("acme"))
	for want, mutate := range map[string]func(*markerRow){
		`binds instance "other"`:  func(r *markerRow) { r.InstanceID = "other" },
		`lives in database "x"`:   func(r *markerRow) { r.Database = "x" },
		"protocol version 9":      func(r *markerRow) { r.ProtocolVersion = 9 },
		"with 32 buckets":         func(r *markerRow) { r.BucketCount = 32 },
		"binds routing v2 with 1": func(r *markerRow) { r.RoutingVersion = 2 },
	} {
		r := ok
		mutate(&r)
		require.Contains(t, r.mismatch("acme"), want)
	}
}

// A marker's topology and positions must be JSON objects, and the job names its logins.
func TestMarkerAndBootstrapRefuseBadInputs(t *testing.T) {
	for _, raw := range []string{`[]`, `null`, `"x"`, `{`} {
		require.Error(t, WriteMarker(context.Background(), nil, Marker{Instance: "acme",
			Topology: json.RawMessage(raw), SourcePositions: json.RawMessage(`{}`)}), raw)
	}
	never := func(context.Context) error { t.Fatal("migrated"); return nil }
	m := Marker{Instance: "acme"}
	require.ErrorContains(t, Bootstrap(context.Background(), never, nil, m, "acme", "acme"), "legacy instance login")
	require.ErrorContains(t, Bootstrap(context.Background(), never, nil, m, RuntimeRoleName("acme"), "acme"), "runtime login")
	require.Error(t, Bootstrap(context.Background(), never, nil, m, "", "acme"))
}
