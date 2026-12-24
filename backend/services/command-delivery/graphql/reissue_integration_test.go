// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

type reissueValidator func(context.Context) (unitswap.ResolvedUnit, error)

func (v reissueValidator) ValidateUnitEnqueue(ctx context.Context, _, _ string, _ []byte) (unitswap.ResolvedUnit, error) {
	return v(ctx)
}

func TestReissueCommandPostgres(t *testing.T) {
	api, ctx := scopeFixture(t)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tenant := uuid.NewString()
	ctx = core.WithTenant(ctx, tenant)
	claims := auth.Claims{Tenant: tenant, TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.CommandWrite)}}
	ctx = auth.WithClaims(ctx, &claims)
	unit := unitswap.ResolvedUnit{Tenant: tenant, DeviceID: 4, Anchors: []string{acmeAnchor}}
	resolve := reissueValidator(func(context.Context) (unitswap.ResolvedUnit, error) { return unit, nil })
	api.Replacement = resolve
	seed := func(token string) *model.Command {
		payload := `{"mode":"eco"}`
		cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: token, DeviceToken: "acme-1", Name: "set-mode", Payload: &payload})
		require.NoError(t, err)
		return cmd
	}
	queued, sent := seed("queued"), seed("sent")
	current := seed("current")
	_, err := api.CancelCommand(ctx, current.Token)
	require.NoError(t, err)
	_, moved, err := api.MarkSentByToken(ctx, sent.Token)
	require.NoError(t, err)
	require.True(t, moved)
	swap := func(next uint) {
		b := unitswap.Binding{Tenant: tenant, DeviceID: unit.DeviceID, Expected: unit.Generation, Next: next,
			Incarnation: rdb.TenantIncarnation{Known: true}, Operation: uuid.NewString()}
		owner := api.ReplacementCommandOwner()
		_, err := owner.Close(ctx, b)
		require.NoError(t, err)
		_, err = owner.Release(ctx, b, next)
		require.NoError(t, err)
		unit.Generation = next
	}
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	call := func(ctx context.Context, id uint, token string, ack bool) *gql.Response {
		return schema.Exec(ctx, `mutation($of: ID, $token: String, $ack: Boolean) {
		  reissueCommand(of: $of, token: $token, includeUnknown: $ack) {
		    command { id token reissuedFromId } rejection { code reason }
		  }
		}`, "", map[string]any{"of": strconv.FormatUint(uint64(id), 10), "token": token, "ack": ack})
	}
	decode := func(response *gql.Response) (id, predecessor, code string) {
		require.Empty(t, response.Errors)
		var data struct {
			ReissueCommand struct {
				Command   *struct{ ID, ReissuedFromId string }
				Rejection *struct{ Code string }
			}
		}
		require.NoError(t, json.Unmarshal(response.Data, &data))
		if result := data.ReissueCommand; result.Rejection != nil {
			return "", "", result.Rejection.Code
		} else {
			require.NotNil(t, result.Command)
			return result.Command.ID, result.Command.ReissuedFromId, ""
		}
	}
	refused := func(response *gql.Response, code model.RejectionCode) {
		_, _, got := decode(response)
		require.Equal(t, string(code), got)
	}
	refused(call(ctx, current.ID, "still-current", false), model.RejectRetryNotEligible)
	swap(7)
	before, err := api.CommandsById(ctx, []uint{queued.ID, sent.ID})
	require.NoError(t, err)
	require.Len(t, before, 2)
	available, err := api.CanReissue(ctx, before[0])
	require.NoError(t, err)
	require.True(t, available)
	api.Replacement = nil
	disabled := call(ctx, queued.ID, "disabled", false)
	refused(disabled, model.RejectRetryNotEligible)
	require.Contains(t, string(disabled.Data), "physical unit replacement is unavailable")
	api.Replacement = resolve
	readonly := claims
	readonly.Authorities = []string{string(auth.CommandRead)}
	require.NotEmpty(t, call(auth.WithClaims(ctx, &readonly), queued.ID, "forbidden", false).Errors)
	foreign := claims
	foreign.Tenant = "foreign"
	refused(call(auth.WithClaims(core.WithTenant(ctx, foreign.Tenant), &foreign), queued.ID, "foreign", false), model.RejectRetryOriginalNotFound)
	otherCustomer := claims
	otherCustomer.ScopeAnchors = []string{globexAnchor}
	refused(call(auth.WithClaims(ctx, &otherCustomer), queued.ID, "other-customer", false), model.RejectRetryOriginalNotFound)
	refused(call(ctx, sent.ID, "ack", false), model.RejectRetryUnknownNotAcknowledged)
	id, predecessor, code := decode(call(ctx, sent.ID, "ack", true))
	require.Empty(t, code)
	require.Equal(t, strconv.FormatUint(uint64(sent.ID), 10), predecessor)
	validated := false
	api.Replacement = reissueValidator(func(ctx context.Context) (unitswap.ResolvedUnit, error) {
		validated = true
		return resolve(ctx)
	})
	replayed, _, _ := decode(call(ctx, sent.ID, "ack", true))
	require.Equal(t, id, replayed)
	require.False(t, validated, "a replay must return without readmitting the command")
	api.Replacement = resolve
	refused(call(ctx, queued.ID, "ack", true), model.RejectTokenInUse)
	refused(call(ctx, sent.ID, sent.Token, true), model.RejectTokenInUse)

	ready, release, results := make(chan struct{}, 2), make(chan struct{}), make(chan *gql.Response, 2)
	api.Replacement = reissueValidator(func(ctx context.Context) (unitswap.ResolvedUnit, error) {
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return unit, ctx.Err()
	})
	scoped := claims
	scoped.ScopeAnchors = []string{acmeAnchor}
	member := auth.WithClaims(ctx, &scoped)
	for range 2 {
		go func() { results <- call(member, queued.ID, "overlap", false) }()
	}
	for range 2 {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("both requests did not reach unit resolution")
		}
	}
	close(release)
	first, parent, code := decode(<-results)
	require.Empty(t, code)
	require.Equal(t, strconv.FormatUint(uint64(queued.ID), 10), parent)
	second, _, code := decode(<-results)
	require.Empty(t, code)
	require.Equal(t, first, second)
	rows, err := api.CommandsByToken(ctx, []string{"overlap"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, queued.Name, rows[0].Name)
	require.JSONEq(t, string(*queued.Payload), string(*rows[0].Payload))
	binding, err := api.CommandUnitByID(ctx, rows[0].ID)
	require.NoError(t, err)
	require.EqualValues(t, 7, binding.UnitGeneration.Int64)
	inFlight := call(ctx, rows[0].ID, "in-flight", true)
	refused(inFlight, model.RejectRetryNotEligible)
	require.Contains(t, string(inFlight.Data), "the original command is still in flight")

	api.Replacement = reissueValidator(func(context.Context) (unitswap.ResolvedUnit, error) {
		stale := unit
		swap(8)
		return stale, nil
	})
	refused(call(ctx, queued.ID, "stale", false), model.RejectDeviceReplaced)
	rows, err = api.CommandsByToken(ctx, []string{"stale", "forbidden", "disabled", "in-flight", "still-current"})
	require.NoError(t, err)
	require.Empty(t, rows)
	after, err := api.CommandsById(ctx, []uint{queued.ID, sent.ID})
	require.NoError(t, err)
	require.Equal(t, before, after)
}
