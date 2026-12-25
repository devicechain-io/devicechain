// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type readinessDialect struct{ gorm.Dialector }

func (readinessDialect) Name() string { return "postgres" }

// Use separate snapshots to model a purge completing between the journal
// transaction and ReadControlFloor. Only the journal's PostgreSQL-specific
// timeout, clock and catalog statements need stand-ins on SQLite.
func readinessAPI(t *testing.T, ctx context.Context, purged bool) *model.Api {
	t.Helper()
	primary := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, primary.AutoMigrate(&rdb.PurgedTenant{}, &model.ControlClaimHead{}, &model.DeviceRouteExclusion{}))
	if purged {
		completed := time.Now().UTC().Add(-time.Minute)
		require.NoError(t, primary.Create(&rdb.PurgedTenant{
			Token: "acme", Epoch: completed.Add(-time.Minute), CompletedAt: &completed,
		}).Error)
	}
	api := model.NewApi(&rdb.RdbManager{Database: primary})
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &controljournal.Policy{}, &controljournal.Row{},
		&model.Device{}, &model.DeviceType{}, &model.Integration{}, &model.CommandDefinition{}, &model.DeviceConfigurationRevision{},
		&model.DeviceRouteExclusion{}))
	pull := &model.DeviceType{}
	pull.TenantId, pull.Token = "acme", "meter"
	pull.CommandChannel.String, pull.CommandChannel.Valid = model.CommandChannelHTTPPull, true
	require.NoError(t, db.Create(pull).Error)
	require.NoError(t, db.Exec("CREATE TABLE readiness_clock (stamp DATETIME)").Error)
	require.NoError(t, db.Exec("INSERT INTO readiness_clock VALUES (?)", time.Now().UTC()).Error)
	adapt := func(tx *gorm.DB) {
		stmt := tx.Statement
		switch q := stmt.SQL.String(); {
		case strings.HasPrefix(q, "SET LOCAL "):
			stmt.SQL.Reset()
			stmt.SQL.WriteString("SELECT 1")
		case q == "SELECT statement_timestamp()":
			stmt.SQL.Reset()
			stmt.SQL.WriteString("SELECT stamp FROM readiness_clock")
		case strings.Contains(q, "pg_catalog.pg_trigger"):
			stmt.SQL.Reset()
			stmt.Vars = nil
			stmt.SQL.WriteString("SELECT false AS trigger_present")
		case strings.Contains(q, "control_writer_admission"):
			stmt.SQL.Reset()
			stmt.Vars = nil
			stmt.SQL.WriteString("SELECT 1 WHERE false") // The floor is not raised.
		}
	}
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:timeouts", adapt))
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:catalog", adapt))
	api.ControlJournal = controljournal.New(nil, &rdb.RdbManager{Database: db}, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { require.NoError(t, api.ControlJournal.Close(context.Background())) })
	// Cache the SQLite handle before selecting the PostgreSQL readiness path.
	require.NotNil(t, api.ControlJournal.EvidenceDB(ctx))
	db.Dialector = readinessDialect{db.Dialector}
	return api
}

func TestControlReadinessAcrossPurge(t *testing.T) {
	t.Setenv("DC_POD_UID", "writer-pod")
	claims := &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService,
		Readiness: &auth.ReadinessBinding{Tenant: "acme", Area: controljournal.DeviceManagement, WriterUID: "writer-pod"}}
	claims.Subject = auth.ReadinessCaller
	ctx := auth.WithClaims(core.WithTenant(t.Context(), claims.Tenant), claims)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ controlAdmissionReadinessEvidence(probeOnly: false) { floor routes { route subject excluded } } }`
	const want = "ABSENT/0/0/0/0/0"
	for _, tc := range []struct {
		name   string
		purged bool
	}{
		{"matching incarnation", false},
		{"changed incarnation", true},
	} {
		t.Run(tc.name+"/model", func(t *testing.T) {
			api := readinessAPI(t, ctx, tc.purged)
			evidence, err := api.ControlReadiness(ctx, "acme")
			if tc.purged {
				require.ErrorIs(t, err, controljournal.ErrStoreUnavailable)
				require.Empty(t, evidence.Floor)
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, evidence.Floor)
		})
		t.Run(tc.name+"/graphql", func(t *testing.T) {
			api := readinessAPI(t, ctx, tc.purged)
			resp := schema.Exec(context.WithValue(ctx, gqlcore.ContextApiKey, api), query, "", nil)
			if tc.purged {
				require.Len(t, resp.Errors, 1)
				require.ErrorIs(t, resp.Errors[0].ResolverError, controljournal.ErrStoreUnavailable)
				return
			}
			require.Empty(t, resp.Errors)
			require.JSONEq(t, `{"controlAdmissionReadinessEvidence":{"floor":"`+want+`",
				"routes":[{"route":"HTTP_PULL","subject":"device types with commandChannel HTTP_PULL: 1","excluded":false}]}}`, string(resp.Data))
		})
	}
}
