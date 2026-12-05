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
	"github.com/devicechain-io/dc-microservice/rdb"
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
	require.NoError(t, api.RDB.DB(ctx).Create(&model.DeviceTokenTombstone{
		Token: "meter-1", DeletedAt: at, Generation: 9007199254740993,
	}).Error)
	// A create decides from the row and the replica's copy of the retention window, which a
	// delete, the prune pass or this read fills; the rows here are written directly.
	_, _, err := api.DeviceTokenQuarantine(ctx, "meter-1")
	require.NoError(t, err)
	for _, query := range []string{create, bulk} {
		var vars map[string]any
		if query == create {
			vars = map[string]any{"request": map[string]any{"deviceTypeToken": "sensor", "token": "meter-1"}}
		}
		result := schema.Exec(ctx, query, "", vars)
		require.Len(t, result.Errors, 1)
		require.Equal(t, model.TokenQuarantinedCode, result.Errors[0].Extensions["code"])
		require.Equal(t, at.Add(time.Hour).Format(time.RFC3339Nano), result.Errors[0].Extensions["availableAt"])
		require.Equal(t, "9007199254740993", result.Errors[0].Extensions["deletionGeneration"])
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
			// The row is written directly, so fill the replica's retention window the way a
			// delete or the prune pass would; a cold window refuses without a retry time.
			_, _, err := api.DeviceTokenQuarantine(ctx, token)
			require.NoError(t, err)
			policy := adapter.IngestPolicy{DeviceTypeToken: "sensor", AutoRegister: true, Source: source}
			registrar := adapter.NewRegistrar(client, "", prefix, nil)
			_, outcome, err := registrar.Resolve(ctx, "acme", externalId, policy)
			require.ErrorContains(t, err, "quarantined until")
			require.False(t, outcome.Ingestible())
			require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceTokenTombstone{}).
				Where("token = ?", token).UpdateColumn("deleted_at", at.Add(-2*time.Hour)).Error)
			// Reuse opens only when the prune pass, reading live retention, removes the tombstone;
			// registration never reopens a token from its cached window.
			require.NoError(t, api.PruneDeviceTokenTombstones(core.WithSystemContext(context.Background())))
			registrar = adapter.NewRegistrar(client, "", prefix, nil)
			created, outcome, err := registrar.Resolve(ctx, "acme", externalId, policy)
			require.NoError(t, err)
			require.Equal(t, token, created)
			require.Equal(t, adapter.ResolveCreated, outcome)
		})
	}
}

func TestQuarantineRecoveryRejectsAnApprovalForAnOlderDeletion(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceRead, auth.DeviceWrite)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&model.DeviceTokenTombstone{}, &rdb.AuditEvent{}))
	api.TokenQuarantine = wireQuarantineBroker{}
	require.NoError(t, db.Create(&model.DeviceTokenTombstone{
		Token: "meter", DeletedAt: time.Now(), Generation: 42,
	}).Error)
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	const recover = `mutation($generation: ID!) {
		recoverDeletedCertificateToken(deviceToken: "meter", deletionGeneration: $generation,
			certificateFingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	}`
	status := schema.Exec(ctx, `{ deviceTokenQuarantine(token: "meter") { deletionGeneration } }`, "", nil)
	require.Empty(t, status.Errors)
	require.JSONEq(t, `{"deviceTokenQuarantine":{"deletionGeneration":"42"}}`, string(status.Data))

	outdated := schema.Exec(ctx, recover, "", map[string]any{"generation": "41"})
	require.Len(t, outdated.Errors, 1)
	require.Contains(t, outdated.Errors[0].Message, "deletion generation has changed")
	var row model.DeviceTokenTombstone
	require.NoError(t, db.Where("token = ?", "meter").Take(&row).Error)
	require.Empty(t, row.RecoveryFingerprint)

	current := schema.Exec(ctx, recover, "", map[string]any{"generation": "42"})
	require.Empty(t, current.Errors)
	require.JSONEq(t, `{"recoverDeletedCertificateToken":true}`, string(current.Data))
}

func TestDeviceTokenQuarantineReuseTime(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceWrite)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&model.DeviceTokenTombstone{}))
	api.TokenQuarantine = wireQuarantineBroker{}
	now := time.Now().UTC()
	deleted, drained := now.Add(-20*time.Minute), now.Add(-10*time.Minute)
	rows := []model.DeviceTokenTombstone{
		{Token: "retained", DeletedAt: deleted, DrainedAt: &drained, Generation: 42},
		{Token: "draining", DeletedAt: deleted, AwaitingSessionEnd: true, Generation: 43},
		{Token: "elapsed", DeletedAt: now.Add(-2 * time.Hour), Generation: 44},
	}
	require.NoError(t, db.Create(&rows).Error)
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `query($token: String!) {
		deviceTokenQuarantine(token: $token) { deletionGeneration quarantined availableAt }
	}`
	for token, status := range map[string]string{
		"retained": `{"deletionGeneration":"42","quarantined":true,"availableAt":"` + drained.Add(time.Hour).Format(time.RFC3339Nano) + `"}`,
		"draining": `{"deletionGeneration":"43","quarantined":true,"availableAt":null}`,
		// A tombstone refuses until the prune pass, reading live retention, removes it; an
		// elapsed window therefore reports no retry time but is still quarantined.
		"elapsed": `{"deletionGeneration":"44","quarantined":true,"availableAt":null}`,
		"missing": `null`,
	} {
		t.Run(token, func(t *testing.T) {
			result := schema.Exec(ctx, query, "", map[string]any{"token": token})
			require.Empty(t, result.Errors)
			require.JSONEq(t, `{"deviceTokenQuarantine":`+status+`}`, string(result.Data))
		})
	}
}
