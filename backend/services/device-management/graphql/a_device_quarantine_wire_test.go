// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

type wireQuarantineBroker struct{}

func (wireQuarantineBroker) StrictMQTT() bool { return false }
func (wireQuarantineBroker) CaptureBarrier(context.Context) (model.TokenDrainBarrier, error) {
	return model.TokenDrainBarrier{}, errors.New("no strict MQTT store")
}
func (wireQuarantineBroker) BarrierDrained(context.Context, string, string, model.TokenDrainBarrier) (bool, error) {
	return false, errors.New("no strict MQTT store")
}
func (wireQuarantineBroker) DownstreamWindow(context.Context, string) (time.Duration, error) {
	return time.Hour, nil
}

type registrarGraphQL func(context.Context, string, map[string]any, any) error

func (c registrarGraphQL) Query(ctx context.Context, _ string, _ string, query string, variables map[string]any, out any) error {
	return c(ctx, query, variables, out)
}

func TestQuarantineOverGraphQLAndSourceAutoRegistration(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceRead, auth.DeviceWrite)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(context.Background())).AutoMigrate(&model.DeviceTokenTombstone{}))
	api.TokenQuarantine = wireQuarantineBroker{}
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})

	const create = `mutation($request: DeviceCreateRequest) { createDevice(request: $request) { token } }`
	const bulk = `mutation { createDevices(request: {deviceTypeToken: "sensor", tokenTemplate: "meter-{n}", count: 1}) { token } }`
	at := time.Now().UTC()
	require.NoError(t, api.RDB.DB(ctx).Create(&model.DeviceTokenTombstone{Token: "meter-1", DeletedAt: at}).Error)
	for _, query := range []string{create, bulk} {
		var vars map[string]any
		if query == create {
			vars = map[string]any{"request": map[string]any{"deviceTypeToken": "sensor", "token": "meter-1"}}
		}
		result := schema.Exec(ctx, query, "", vars)
		require.Len(t, result.Errors, 1)
		require.Equal(t, model.TokenQuarantinedCode, result.Errors[0].Extensions["code"])
		require.Contains(t, result.Errors[0].Extensions, "availableAt")
	}

	client := registrarGraphQL(func(ctx context.Context, query string, variables map[string]any, out any) error {
		body, err := json.Marshal(variables)
		require.NoError(t, err)
		var wireVariables map[string]any
		require.NoError(t, json.Unmarshal(body, &wireVariables))
		result := schema.Exec(ctx, query, "", wireVariables)
		if len(result.Errors) > 0 {
			require.Equal(t, model.TokenQuarantinedCode, result.Errors[0].Extensions["code"])
			return errors.New(result.Errors[0].Message)
		}
		return json.Unmarshal(result.Data, out)
	})
	for prefix, source := range map[string]string{"sp-": "sparkplug:host", "lw-": "lwm2m"} {
		t.Run(source, func(t *testing.T) {
			externalId := prefix + "device-42"
			token := core.DeriveDeviceToken(externalId, prefix)
			require.NoError(t, api.RDB.DB(ctx).Create(&model.DeviceTokenTombstone{Token: token, DeletedAt: at}).Error)
			policy := adapter.IngestPolicy{DeviceTypeToken: "sensor", AutoRegister: true, Source: source}
			registrar := adapter.NewRegistrar(client, "", prefix, nil)
			_, outcome, err := registrar.Resolve(ctx, "acme", externalId, policy)
			require.ErrorContains(t, err, "quarantined until")
			require.False(t, outcome.Ingestible())
			require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceTokenTombstone{}).
				Where("token = ?", token).UpdateColumn("deleted_at", at.Add(-2*time.Hour)).Error)
			registrar = adapter.NewRegistrar(client, "", prefix, nil)
			created, outcome, err := registrar.Resolve(ctx, "acme", externalId, policy)
			require.NoError(t, err)
			require.Equal(t, token, created)
			require.Equal(t, adapter.ResolveCreated, outcome)
		})
	}
}
