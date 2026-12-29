// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

const configurationCountSpec = `{
	"target":{"groupToken":"g","groupVersion":1},"point":{"configKey":"dim"},
	"value":{"valueType":"LONG","value":"40"},"class":"SCHEDULE","ceiling":{"maxDevices":100000},
	"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}
}`

type countQuerier func(context.Context, string, string, string, map[string]any, any) error

func (q countQuerier) Query(ctx context.Context, url, tenant, query string, vars map[string]any, out any) error {
	return q(ctx, url, tenant, query, vars, out)
}

func TestConfigurationCountClientNeverTurnsAMissingAnswerIntoZeros(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		body string
	}{
		{"v1.12 pod", &svcclient.GraphQLError{Messages: []string{`Cannot query field "configurationKeyStateCounts" on type "Query".`}}, ""},
		{"busy", &svcclient.GraphQLError{Codes: []string{model.SeamBusy}}, ""},
		{"timeout", &svcclient.GraphQLError{Codes: []string{model.SeamTimeout}}, ""},
		{"missing field", nil, `{}`},
		{"missing buckets in an empty cohort", nil, `{"configurationKeyStateCounts":{"rejected":false,"groupToken":"g","groupVersion":1,"intentVersion":3,
			"snapshot":{"observedAt":"2026-12-05T12:00:00Z","group":{"memberCount":0,"quiet":0,"desiredRecord":{},"reported":{}},"profileUnavailable":false,"profiles":[]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := countQuerier(func(_ context.Context, _, tenant, query string, vars map[string]any, out any) error {
				require.NotEmpty(t, tenant)
				require.Contains(t, query, "configurationKeyStateCounts")
				require.Equal(t, 100000, vars["observationBound"])
				require.EqualValues(t, 3, vars["intentVersion"])
				if tc.err != nil {
					return tc.err
				}
				return json.Unmarshal([]byte(tc.body), out)
			})
			shot, err := seamclient.NewWith(q, "unused").ConfigurationCounts(tenantCtx(t), configurationCountSpec, 3, 100000)
			require.Error(t, err)
			require.Nil(t, shot)
			if tc.name == "v1.12 pod" {
				require.ErrorIs(t, err, model.ErrSeamUnserved)
			}
		})
	}
}

func TestOutcomeUnsupported(t *testing.T) {
	for _, msg := range []string{`Cannot query field "observeOutcomes" on type "Query".`, "forbidden"} {
		c := seamclient.NewWith(countQuerier(func(_ context.Context, _, _, query string, _ map[string]any, _ any) error {
			require.Contains(t, query, "observeOutcomes")
			return &svcclient.GraphQLError{Messages: []string{msg}}
		}), "")
		_, err := c.ObserveOutcomes(tenantCtx(t), outcome.Batch{Targets: []outcome.Target{{Token: "trial"}}})
		require.Error(t, err)
		if msg == "forbidden" {
			require.NotErrorIs(t, err, model.ErrSeamUnserved)
		} else {
			require.ErrorIs(t, err, model.ErrSeamUnserved)
		}
	}
}
