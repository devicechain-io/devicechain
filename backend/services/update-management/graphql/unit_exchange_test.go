// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	dmmodel "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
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
	require.NoError(t, p.api.RDB.Database.Exec("CREATE TABLE control_issuer_boots (tenant_id text, pod_uid text, boot_id text, generation integer, retired boolean)").Error)
	require.NoError(t, p.api.RDB.Database.Exec("INSERT INTO control_issuer_boots VALUES (NULL,'pod-1','stopped',1,true), (NULL,'pod-1','running',2,false)").Error)
	p.schema = gql.MustParseSchema(SchemaContent, &SchemaResolver{Area: unitswap.Updates, UnitExchange: enabled})
	peer := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.OTAFleetHandoff)}}
	peer.Subject = auth.FleetOTACaller
	ctx := context.WithValue(core.WithTenant(t.Context(), "acme"), gqlcore.ContextApiKey, p.api)
	ctx = auth.WithClaims(ctx, peer)
	client := &unitclient.Client{Mutate: func(ctx context.Context, _, query string, vars map[string]any, out any) error {
		r := p.schema.Exec(ctx, query, "", vars)
		if len(r.Errors) > 0 {
			return &svcclient.GraphQLError{Messages: []string{r.Errors[0].Message}}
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
	require.ErrorIs(t, err, unitswap.ErrBlocked, "close replayed after release")
	gate := func() (g unitswap.Gate) {
		require.NoError(t, p.api.RDB.DB(ctx).Take(&g).Error)
		return g
	}
	before := gate()
	require.NotNil(t, before.ReleasedAt)
	_, err = client.Settle(ctx, unitswap.Updates, b, "dozer", control.PolicyStamp{})
	require.ErrorIs(t, err, unitswap.ErrBlocked, "settle after release")
	require.Equal(t, before, gate(), "the released gate changed")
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

func ticket(t *testing.T, p *plane, tenant, work, boot string) {
	t.Helper()
	require.NoError(t, p.api.RDB.Database.Exec("INSERT INTO control_issuer_work VALUES (?,?,?,0)", tenant, work, boot).Error)
}

// The receipt says that the gate is closed, whatever is open. Tickets are this device's, or name none.
func TestUnitExchangeListsOpenPublicationsBesideTheReceipt(t *testing.T) {
	p, ctx, client := unitPlane(t, true)
	b, active := unitBinding(), control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	settle := func() unitswap.Settled {
		_, err := client.Exchange(ctx, unitswap.Updates, b, 0)
		require.NoError(t, err)
		got, err := client.Settle(ctx, unitswap.Updates, b, "dozer", active)
		require.NoError(t, err)
		require.EqualValues(t, 1, gates(t, p))
		return got
	}
	ticket(t, p, "globex", "unit:4:other-tenant", "running")
	ticket(t, p, "acme", "unit:41:other-device", "running")
	ticket(t, p, "acme", "download:x", "running")
	ticket(t, p, "acme", "mint", "running")
	require.Equal(t, unitswap.Settled{Binding: b, Epoch: 17, Revision: 3}, settle())
	ticket(t, p, "acme", "unit:0:unnamed", "running")
	ticket(t, p, "acme", "unit:4:x", "stopped")
	require.Equal(t, unitswap.Settled{Binding: b, Epoch: 17, Revision: 3, Open: 2, Updates: []unitswap.OpenUpdate{
		{Ticket: "unit:0:unnamed", PodUID: "pod-1", Live: true}, {Ticket: "unit:4:x", PodUID: "pod-1"}}}, settle())
	ticket(t, p, "acme", "unit:4:z", "unregistered")
	_, err := client.Settle(ctx, unitswap.Updates, b, "dozer", active)
	require.Error(t, err, "a ticket whose process is unknown was left out")
}

// Device-management's own drain against this service's real handler. Command-delivery and the pod
// list are stand-ins.
func TestReplacementDrainAsksForOpenPublications(t *testing.T) {
	p, ctx, client := unitPlane(t, true)
	b, active := unitBinding(), control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	client.Resolve = func(context.Context) ([]string, error) { return []string{"127.0.0.1"}, nil }
	client.Call = func(_ context.Context, _, _ string, payload func(string) ([]byte, error)) ([]byte, int, error) {
		raw, err := payload("cd-0")
		require.NoError(t, err)
		var in unitswap.Request
		require.NoError(t, json.Unmarshal(raw, &in))
		raw, err = json.Marshal(unitswap.Settled{Binding: in.Binding, Epoch: in.Epoch, Revision: in.Revision})
		return raw, 200, err
	}
	owners := dmmodel.NewClaimsReplacement(&dmmodel.Api{}, client)
	drain := func() []unitswap.OpenUpdate {
		open, err := owners.Drain(ctx, b, "dozer", active)
		require.NoError(t, err)
		return open
	}
	require.Empty(t, drain())
	// The same pod registered a newer process, so the stopped one has ended while the pod runs.
	ticket(t, p, "acme", "unit:4:x", "running")
	ticket(t, p, "acme", "unit:4:y", "stopped")
	want := []unitswap.OpenUpdate{{Ticket: "unit:4:x", PodUID: "pod-1", Live: true}, {Ticket: "unit:4:y", PodUID: "pod-1"}}
	asked := 0
	for _, c := range []struct {
		gone []string
		err  error
		live bool
	}{{nil, nil, true}, {nil, errors.New("no answer"), true}, {[]string{"pod-2"}, nil, true}, {[]string{"pod-1"}, nil, false}} {
		client.Gone = func(_ context.Context, uids []string) ([]string, error) {
			asked++
			require.Equal(t, []string{"pod-1"}, uids)
			return c.gone, c.err
		}
		want[0].Live = c.live
		require.Equal(t, want, drain())
	}
	require.Equal(t, 4, asked, "each drain asks once: user-management accepts few looks")
}

func TestUnitExchangeRefusesTheCloseWithoutTickets(t *testing.T) {
	p, _, _ := unitPlane(t, true)
	owner := &model.Api{RDB: p.api.RDB, PhysicalUnits: true}
	_, _, err := owner.CloseReplacedUnit(core.WithTenant(t.Context(), "acme"), unitBinding())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.Zero(t, gates(t, p))
}
