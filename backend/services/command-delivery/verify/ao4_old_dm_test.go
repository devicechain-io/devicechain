// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"net/http/httptest"
	"testing"
	"time"

	gql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/relay"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/core"
)

// This SDL represents the pre-AO-4 reads used by the real enqueue validators.
// GraphQL itself produces the unknown-field response for the optional read.
const ao4OldDMSchema = `
	schema { query: Query }
	type Query {
		devicesByToken(tokens: [String!]!): [Device!]!
		deviceScopeAnchors(deviceTokens: [String!]!): [Anchors!]!
		validateCommandEnqueue(deviceToken: String!, commandKey: String!, payload: String): Validation!
		validateCommandEnqueueBatch(deviceTokens: [String!]!, commandKey: String!, payload: String): [Refusal!]!
	}
	type Device { token: String!, id: ID! }
	type Anchors { deviceToken: String!, anchors: [String!]! }
	type Validation { allowed: Boolean!, code: String, reason: String }
	type Refusal { deviceToken: String!, code: String!, reason: String! }
`

type ao4OldDM struct{}

type ao4OldDevice struct {
	Token string
	ID    gql.ID
}

func (ao4OldDM) DevicesByToken(args struct{ Tokens []string }) []ao4OldDevice {
	rows := make([]ao4OldDevice, 0, len(args.Tokens))
	for _, token := range args.Tokens {
		rows = append(rows, ao4OldDevice{Token: token, ID: "42"})
	}
	return rows
}

type ao4OldAnchors struct {
	DeviceToken string
	Anchors     []string
}

func (ao4OldDM) DeviceScopeAnchors(args struct{ DeviceTokens []string }) []ao4OldAnchors {
	rows := make([]ao4OldAnchors, 0, len(args.DeviceTokens))
	for _, token := range args.DeviceTokens {
		rows = append(rows, ao4OldAnchors{DeviceToken: token, Anchors: []string{"customer:plant"}})
	}
	return rows
}

type ao4OldValidation struct {
	Allowed      bool
	Code, Reason *string
}

func (ao4OldDM) ValidateCommandEnqueue(args struct {
	DeviceToken string
	CommandKey  string
	Payload     *string
}) ao4OldValidation {
	if args.CommandKey == "reboot" {
		return ao4OldValidation{Allowed: true}
	}
	code, reason := "COMMAND_NOT_DEFINED", "test profile has no such command"
	return ao4OldValidation{Code: &code, Reason: &reason}
}

type ao4OldRefusal struct{ DeviceToken, Code, Reason string }

func (ao4OldDM) ValidateCommandEnqueueBatch(struct {
	DeviceTokens []string
	CommandKey   string
	Payload      *string
}) []ao4OldRefusal {
	return []ao4OldRefusal{}
}

func TestAO4OldDeviceManagementPreservesEnqueueAndDelivery(t *testing.T) {
	schema := gql.MustParseSchema(ao4OldDMSchema, &ao4OldDM{}, gql.UseFieldResolvers())
	dm := httptest.NewServer(&relay.Handler{Schema: schema})
	t.Cleanup(dm.Close)
	ctx := tenantA()
	run := func(enabled bool) []any {
		api := newEvidenceApi(t, dm.URL)
		client := newSvcClient(t)
		api.EnqueueValidator = NewEnqueueValidator(client, dm.URL)
		api.BatchValidator = NewBatchValidator(client, dm.URL)
		if !enabled {
			api.ControlEvidence = nil
		}
		reg := prometheus.NewRegistry()
		ms := &core.Microservice{FunctionalArea: "command-delivery"}
		ms.UseMetricsRegistry(reg)
		api.ControlEvidenceMetrics = model.NewControlEvidenceMetrics(ms)
		payload := `{"delay":5}`
		_, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "invalid", DeviceToken: "d-1", Name: "unknown"})
		var rejected *model.EnqueueRejected
		require.ErrorAs(t, err, &rejected)
		_, err = api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "one", DeviceToken: "d-1", Name: "reboot", Payload: &payload})
		require.NoError(t, err)
		devices := []string{"d-1", "d-2"}
		batch, err := api.CreateCommandBatch(ctx, &model.CommandBatchCreateRequest{Token: "many", Name: "reboot", Payload: &payload, DeviceTokens: &devices})
		require.NoError(t, err)
		require.Equal(t, 2, batch.Accepted)
		require.Nil(t, batch.Refusals)

		rows := storedCommands(t, api, ctx)
		require.Len(t, rows, 3)
		for i := range rows {
			row := &rows[i]
			require.Equal(t, model.CommandQueued.String(), row.Status)
			require.Equal(t, payload, string(*row.Payload))
			require.Equal(t, int64(42), row.DeviceIncarnation.Int64)
			require.False(t, row.ControlWouldRefuse.Valid)
			require.False(t, row.ControlGeneration.Valid)
			nonce, won, err := api.MarkSent(ctx, row.ID)
			require.NoError(t, err)
			require.True(t, won)
			require.NotEmpty(t, nonce)
			row.CreatedAt, row.UpdatedAt, row.QueuedTime = time.Time{}, time.Time{}, time.Time{}
		}
		unavailable := make(map[string]float64)
		families, err := reg.Gather()
		require.NoError(t, err)
		for _, family := range families {
			for _, metric := range family.GetMetric() {
				labels := make(map[string]string)
				for _, label := range metric.GetLabel() {
					labels[label.GetName()] = label.GetValue()
				}
				if labels["outcome"] == "unavailable" {
					unavailable[labels["path"]] = metric.GetCounter().GetValue()
				}
			}
		}
		require.Contains(t, unavailable, "single")
		require.Contains(t, unavailable, "batch")
		if enabled {
			require.Equal(t, float64(1), unavailable["single"])
			require.Equal(t, float64(2), unavailable["batch"])
		} else {
			require.Zero(t, unavailable["single"])
			require.Zero(t, unavailable["batch"])
		}
		return []any{rejected, batch.Accepted, rows}
	}
	require.Equal(t, run(false), run(true))
}
