// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"context"
	"testing"

	cd "github.com/devicechain-io/dc-command-delivery/graphql"
	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func pullAfterSelection(t *testing.T, api *model.Api, ctx context.Context, closeRoute func() error) {
	t.Helper()
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.CommandClaim)}})
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
	ctx = context.WithValue(ctx, gqlcore.ContextRdbKey, api.RDB)
	schema := gql.MustParseSchema(cd.SchemaContent, &cd.SchemaResolver{})
	const mutation = `mutation { pullCommands(deviceToken:"pump") { token attempt } }`
	read := func() model.Command {
		var c model.Command
		require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "pump").Take(&c).Error)
		return c
	}
	before := read()
	selected := false
	var closeErr error
	model.AfterPullSelection(api, func() { selected = true; closeErr = closeRoute() })
	res := schema.Exec(ctx, mutation, "", nil)
	require.True(t, selected)
	require.NoError(t, closeErr)
	require.NotEmpty(t, res.Errors, "grant escaped after close: %s", res.Data)
	require.ErrorContains(t, res.Errors[0], model.ErrCommandRouteExcluded.Error())
	after := read()
	require.Equal(t, before.Status, after.Status)
	require.Equal(t, before.DispatchNonce, after.DispatchNonce)
	require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
}

func TestHTTPPullGraphQLAfterSelection(t *testing.T) {
	for _, name := range []string{"claim", "reclaim"} {
		t.Run(name, func(t *testing.T) {
			api, ctx, closeRoute := model.PullRaceFixture(t, name == "reclaim")
			pullAfterSelection(t, api, ctx, closeRoute)
		})
	}
}
