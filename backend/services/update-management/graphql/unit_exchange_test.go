// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/unitswap/unitclient"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/google/uuid"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// unitPlane is the real schema and owner gate, asked through device-management's real client.
func unitPlane(t *testing.T, enabled bool) (*plane, context.Context, *unitclient.Client) {
	t.Helper()
	p := newPlane(t)
	require.NoError(t, p.api.RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))
	p.api.RDB.Microservice = &core.Microservice{FunctionalArea: unitswap.Updates}
	p.api.PhysicalUnits = true
	p.api.EnableIssuerForTest()
	// The ticket table's migration runs on PostgreSQL only.
	require.NoError(t, p.api.RDB.Database.Exec("CREATE TABLE control_issuer_work (tenant_id text, work_id text, boot_id text, erasure_epoch integer)").Error)
	p.schema = gql.MustParseSchema(SchemaContent, &SchemaResolver{Area: unitswap.Updates, UnitExchange: enabled})
	peer := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.OTAFleetHandoff)}}
	peer.Subject = auth.FleetOTACaller
	ctx := context.WithValue(core.WithTenant(t.Context(), "acme"), gqlcore.ContextApiKey, p.api)
	ctx = auth.WithClaims(ctx, peer)
	client := &unitclient.Client{Mutate: func(ctx context.Context, _, query string, vars map[string]any, out any) error {
		r := p.schema.Exec(ctx, query, "", vars)
		if len(r.Errors) > 0 {
			return errors.New(r.Errors[0].Message)
		}
		return json.Unmarshal(r.Data, out)
	}}
	return p, ctx, client
}

func unitBinding() unitswap.Binding {
	return unitswap.Binding{Tenant: "acme", Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7, Operation: uuid.NewString()}
}

func gates(t *testing.T, p *plane) int64 {
	var n int64
	require.NoError(t, p.api.RDB.Database.Raw("SELECT COUNT(*) FROM unit_admission_gates").Scan(&n).Error)
	return n
}

func TestUnitExchangeClosesAndReleasesTheGate(t *testing.T) {
	p, ctx, client := unitPlane(t, true)
	b := unitBinding()
	for _, generation := range []uint{0, 0, b.Next, b.Next} {
		receipt, err := client.Exchange(ctx, unitswap.Updates, b, generation)
		require.NoError(t, err, "a lost reply is answered again")
		require.Equal(t, unitswap.NewReceipt(b, unitswap.Updates, generation).Routes, receipt.Routes)
		require.Equal(t, generation, receipt.Generation)
	}
	_, err := client.Exchange(ctx, unitswap.Updates, b, 0)
	require.ErrorContains(t, err, unitswap.ErrBlocked.Error(), "close replayed after release")
	require.EqualValues(t, 1, gates(t, p))
}

func TestUnitExchangeRefusals(t *testing.T) {
	close := func(p *plane, ctx context.Context, b unitswap.Binding) string {
		return code(p.exec(ctx, `mutation($t:String!,$o:String!){ otaFleetUnitClose(tenant:$t,
			tenantEpoch:"0001-01-01T00:00:00Z",deviceId:"4",expected:"0",next:"7",operation:$o){ owner } }`,
			map[string]any{"t": b.Tenant, "o": b.Operation}))
	}
	t.Run("switched off", func(t *testing.T) {
		p, ctx, _ := unitPlane(t, false)
		require.Equal(t, unitswap.ErrUnavailable.Error(), close(p, ctx, unitBinding()))
		require.Zero(t, gates(t, p))
	})
	t.Run("another tenant's binding", func(t *testing.T) {
		p, ctx, _ := unitPlane(t, true)
		b := unitBinding()
		b.Tenant = "globex"
		require.Equal(t, unitswap.ErrBlocked.Error(), close(p, ctx, b))
		require.Zero(t, gates(t, p))
	})
	t.Run("not the bound peer's own credential", func(t *testing.T) {
		p, ctx, _ := unitPlane(t, true)
		for name, change := range map[string]func(*auth.Claims){
			"a person holding the grant":  func(c *auth.Claims) { c.TokenType = auth.TokenTypeAccess },
			"a person holding everything": func(c *auth.Claims) { c.TokenType, c.Authorities = auth.TokenTypeAccess, []string{"*"} },
			"another service":             func(c *auth.Claims) { c.Subject = "device-management" },
			"the peer holding everything": func(c *auth.Claims) { c.Authorities = []string{"*"} },
			"a tenant's token":            func(c *auth.Claims) { c.Tenant = "acme" },
		} {
			c := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.OTAFleetHandoff)}}
			c.Subject = auth.FleetOTACaller
			change(c)
			require.Equal(t, auth.ErrForbidden.Error(), close(p, auth.WithClaims(ctx, c), unitBinding()), name)
		}
		require.Zero(t, gates(t, p))
	})
}

// Tickets are this device's, or name none. A close replayed after they settle gets its receipt.
func TestUnitExchangeWithholdsTheReceiptWhileAPublicationIsOpen(t *testing.T) {
	p, ctx, client := unitPlane(t, true)
	b := unitBinding()
	ticket := func(tenant, work string) {
		require.NoError(t, p.api.RDB.Database.Exec("INSERT INTO control_issuer_work VALUES (?,?,'b',0)", tenant, work).Error)
	}
	settle := func() { require.NoError(t, p.api.RDB.Database.Exec("DELETE FROM control_issuer_work").Error) }
	for _, work := range []string{"unit:4:another-pod", "unit:0:unnamed"} {
		ticket("acme", work)
		for range 2 {
			_, err := client.Exchange(ctx, unitswap.Updates, b, 0)
			require.ErrorContains(t, err, "not settled", work)
		}
		require.EqualValues(t, 1, gates(t, p), "the gate stays closed")
		settle()
		_, err := client.Exchange(ctx, unitswap.Updates, b, 0)
		require.NoError(t, err)
	}
	ticket("globex", "unit:4:other-tenant")
	ticket("acme", "unit:41:other-device")
	ticket("acme", "download:x")
	ticket("acme", "mint")
	_, err := client.Exchange(ctx, unitswap.Updates, b, 0)
	require.NoError(t, err)
}

func TestUnitExchangeRefusesTheCloseWithoutTickets(t *testing.T) {
	p, _, _ := unitPlane(t, true)
	owner := &model.Api{RDB: p.api.RDB, PhysicalUnits: true}
	_, err := owner.CloseReplacedUnit(core.WithTenant(t.Context(), "acme"), unitBinding())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.Zero(t, gates(t, p))
}
