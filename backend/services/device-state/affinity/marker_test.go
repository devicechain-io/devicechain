// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMarkerVerificationAsksAboutColumnWrites(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:marker_privileges", func(tx *gorm.DB) {
		var response string
		switch query := tx.Statement.SQL.String(); {
		case strings.HasPrefix(query, "SELECT instance_id,"):
			response = `SELECT 'acme' AS instance_id, 'acme' AS "database", 1 AS protocol_version, 1 AS routing_version, 16 AS bucket_count`
		case strings.Contains(query, "has_any_column_privilege"):
			response = "SELECT 'UPDATE'" // The login holds only a column grant.
		case strings.Contains(query, "has_table_privilege"):
			response = "SELECT 'UPDATE' WHERE FALSE"
		default:
			t.Fatalf("unexpected marker query %q", query)
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString(response)
		tx.Statement.Vars = nil
	}))
	require.ErrorContains(t, VerifyMarker(t.Context(), db, "acme"), "can [UPDATE] the bootstrap marker")
}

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
