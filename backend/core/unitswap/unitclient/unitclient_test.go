// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func binding() unitswap.Binding {
	return unitswap.Binding{Tenant: "acme", Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7, Operation: uuid.NewString()}
}

type pods struct {
	calls   []string
	sent    []unitswap.Request
	status  map[string]int
	receipt func(unitswap.Request) unitswap.Receipt
}

func (p *pods) client() *Client {
	return &Client{
		Resolve: func(context.Context) ([]string, error) { return []string{"a", "b"}, nil },
		Call: func(_ context.Context, ip, step string, payload func(string) ([]byte, error)) ([]byte, int, error) {
			raw, err := payload("pod-" + ip)
			if err != nil {
				return nil, 0, err
			}
			var in unitswap.Request
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, 0, err
			}
			p.calls, p.sent = append(p.calls, step+" "+ip), append(p.sent, in)
			if s := p.status[ip]; s != 0 {
				return nil, s, nil
			}
			out, err := json.Marshal(p.receipt(in))
			return out, 200, err
		},
	}
}

func TestExchangeTakesOnlyTheReceiptOfItsOwnStep(t *testing.T) {
	ctx, b := core.WithTenant(t.Context(), "acme"), binding()
	honest := func(in unitswap.Request) unitswap.Receipt {
		return unitswap.NewReceipt(in.Binding, unitswap.Commands, in.Generation)
	}
	p := &pods{receipt: honest}
	got, err := p.client().Exchange(ctx, unitswap.Commands, b, 0)
	require.NoError(t, err)
	require.Equal(t, b.Operation, got.Operation)
	require.Len(t, p.calls, 1)
	require.Equal(t, "close "+p.sent[0].Target[len("pod-"):], p.calls[0])
	require.WithinDuration(t, time.Now(), p.sent[0].Deadline, unitswap.MaxRequestAge)

	_, err = p.client().Exchange(ctx, unitswap.Commands, b, b.Next)
	require.NoError(t, err)
	require.Contains(t, p.calls[1], "release ")

	for name, spoil := range map[string]func(*unitswap.Receipt){
		"another operation": func(r *unitswap.Receipt) { r.Operation = uuid.NewString() },
		"the other step":    func(r *unitswap.Receipt) { r.Generation = r.Next },
	} {
		wrong := &pods{receipt: func(in unitswap.Request) unitswap.Receipt { r := honest(in); spoil(&r); return r }}
		_, err = wrong.client().Exchange(ctx, unitswap.Commands, b, 0)
		require.ErrorIs(t, err, unitswap.ErrBlocked, name)
	}
}

func TestExchangeAsksEachPodOnceAndOnlyCommandDelivery(t *testing.T) {
	ctx, b := core.WithTenant(t.Context(), "acme"), binding()
	p := &pods{status: map[string]int{"a": 429, "b": 409}}
	_, err := p.client().Exchange(ctx, unitswap.Commands, b, 0)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ElementsMatch(t, []string{"close a", "close b"}, p.calls, "no retry inside one exchange")

	_, err = p.client().Exchange(ctx, unitswap.Updates, b, 0)
	require.ErrorIs(t, err, unitswap.ErrUnavailable, "no fleet-ota seam, no update-management exchange")
	_, err = p.client().Exchange(core.WithTenant(t.Context(), "other"), unitswap.Commands, b, 0)
	require.Error(t, err, "another tenant's binding")
	require.Len(t, p.calls, 2)

	_, err = New(nil, svcclient.Seam{}).Exchange(ctx, unitswap.Commands, b, 0)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
}

func TestExchangeWithUpdateManagementTakesOnlyItsOwnReceipt(t *testing.T) {
	ctx, b := core.WithTenant(t.Context(), "acme"), binding()
	operation := uuid.NewString()
	c := &Client{Mutate: func(_ context.Context, _, _ string, vars map[string]any, out any) error {
		raw, err := json.Marshal(map[string]any{"receipt": map[string]any{"tenant": "acme",
			"tenantEpoch": vars["tenantEpoch"], "deviceId": vars["deviceId"], "expected": vars["expected"],
			"next": vars["next"], "operation": operation, "owner": unitswap.Updates, "generation": "0",
			"routes": unitswap.PhysicalRoutes()}})
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	}}
	_, err := c.Exchange(ctx, unitswap.Updates, b, 0)
	require.ErrorIs(t, err, unitswap.ErrBlocked, "a receipt for another operation")
	operation = b.Operation
	_, err = c.Exchange(ctx, unitswap.Updates, b, 0)
	require.NoError(t, err)
}

// An update-management that predates the exchange answers what graphql-go really says.
func TestExchangeReadsOnlyAnOlderPeersUnknownFieldAsUnavailable(t *testing.T) {
	ctx, b := core.WithTenant(t.Context(), "acme"), binding()
	var older, answered []string
	for _, mutations := range []string{"otaFleetHandoff: Int", "otaFleetUnitClos: Int"} {
		schema := gql.MustParseSchema("type Query { a: Int } type Mutation { "+mutations+" }", nil)
		c := &Client{Mutate: func(_ context.Context, _, query string, vars map[string]any, _ any) error {
			refused := &svcclient.GraphQLError{}
			for _, e := range schema.ValidateWithVariables(query, vars) {
				refused.Messages = append(refused.Messages, e.Message)
			}
			answered = refused.Messages
			return refused
		}}
		for _, generation := range []uint{0, b.Next} {
			_, err := c.Exchange(ctx, unitswap.Updates, b, generation)
			require.ErrorIs(t, err, unitswap.ErrUnavailable, answered)
		}
		older = append(older, answered...)
	}
	require.Contains(t, strings.Join(older, " "), "Did you mean")
	for _, messages := range [][]string{
		{"Cannot query field \"owner\" on type \"Mutation\"."},
		{"Cannot query field \"otaFleetUnitClose\" on type \"Mutation\".", "another"},
		{"internal: Cannot query field \"otaFleetUnitClose\" on type \"Mutation\"."},
		{unitswap.ErrBlocked.Error()},
	} {
		c := &Client{Mutate: func(context.Context, string, string, map[string]any, any) error {
			return &svcclient.GraphQLError{Messages: messages}
		}}
		_, err := c.Exchange(ctx, unitswap.Updates, b, 0)
		require.Error(t, err)
		require.NotErrorIs(t, err, unitswap.ErrUnavailable, messages)
	}
}

func TestStillLiveAsksForEachPodOnceAndTrustsNoFailedAnswer(t *testing.T) {
	var failure error
	c := &Client{Gone: func(_ context.Context, uids []string) ([]string, error) {
		require.Equal(t, []string{"p", "q"}, uids)
		return []string{"p"}, failure
	}}
	open := func() []unitswap.OpenUpdate {
		return []unitswap.OpenUpdate{{Ticket: "1", PodUID: "p", Live: true}, {Ticket: "2", PodUID: "p", Live: true}, {Ticket: "3", PodUID: "q", Live: true}}
	}
	want := open()
	want[0].Live, want[1].Live = false, false
	require.Equal(t, want, c.StillLive(t.Context(), open()))
	failure = errors.New("not canonical")
	require.Equal(t, open(), c.StillLive(t.Context(), open()))
}
