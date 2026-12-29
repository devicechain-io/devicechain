// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	w "github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
)

func TestPackageServiceOnly(t *testing.T) {
	s := evalSchema(t, &SchemaResolver{})
	for _, field := range []string{"exportPackageSnapshot", "planPackageSnapshot"} {
		for _, kind := range []string{auth.TokenTypeAccess, auth.TokenTypeIdentity, ""} {
			c := compareServiceClaims()
			c.TokenType = kind
			resp := s.Exec(compareContext(c), "{ "+field+"(requestJson: \"{}\") }", "", nil)
			require.NotEmpty(t, resp.Errors)
			require.Contains(t, resp.Errors[0].Message, auth.ErrForbidden.Error())
		}
	}
}

func TestPackagePlanAdmission(t *testing.T) {
	s := evalSchema(t, &SchemaResolver{})
	ctx := compareContext(compareServiceClaims())
	tenant, _ := core.TenantFromContext(ctx)
	call := func(field string, in any) string {
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		resp := s.Exec(ctx, "query($r:String!) { result: "+field+"(requestJson:$r) }", "", map[string]any{"r": string(raw)})
		require.Empty(t, resp.Errors)
		var out map[string]string
		require.NoError(t, json.Unmarshal(resp.Data, &out))
		return out["result"]
	}
	c, diags := solution.Compile(coldRoomRecipe)
	require.Empty(t, diags)
	export, refusal := w.DecodePackage[w.ExportAnswer](call("exportPackageSnapshot", w.ExportRequest{
		Label: "Cold", Revision: 1, Rules: []w.SourceRule{{Definition: c.Bundle.Rules[0].Definition, Enabled: true}},
		Metrics: []w.SourceMetric{{Key: "temperature", DataType: "DOUBLE", Unit: "°C"}},
	}))
	require.Empty(t, refusal)
	require.NotEmpty(t, export.FileJSON)
	in := w.PlanRequest{PackageJSON: export.FileJSON, Bindings: w.PackageBindings{Profile: "room",
		Metrics: map[string]string{"temperature": "temp"}, Tokens: map[string]string{"too-warm": "alarm"}},
		Target: &w.PackageTarget{Tenant: tenant, Profile: "room", ProfileID: 1, Version: 1, Clean: true, Protected: true,
			RaiseAlarm: true, TakenTokens: map[string]bool{}, Metrics: []*w.TargetMetric{{Tenant: tenant, ProfileID: 1,
				Measured: true, Metric: w.Reading{Key: "temp", DataType: "DOUBLE", Unit: "°C"}}}}}
	plan := func() w.PlanAnswer {
		out, refusal := w.DecodePackage[w.PlanAnswer](call("planPackageSnapshot", in))
		require.Empty(t, refusal)
		return out
	}
	out := plan()
	require.Len(t, out.Alarms, 1)
	require.NotNil(t, out.Alarms[0].Create)
	require.Equal(t, "temperature", out.Alarms[0].Alarm.Metric)
	require.Len(t, out.Alarms[0].Checks, 4)
	t.Run("full profile", func(t *testing.T) {
		small := *in.Target
		defer func() { *in.Target = small }()
		for i := range 1000 {
			name := fmt.Sprintf("cold-room-reading-%d", i)
			in.Target.Rules = append(in.Target.Rules, &w.TargetRule{Tenant: tenant, ProfileID: 1, Token: name, Name: name,
				Enabled: true, ProfileWide: true, Definition: c.Bundle.Rules[0].Definition})
			if i > 0 {
				in.Target.Metrics = append(in.Target.Metrics, &w.TargetMetric{Tenant: tenant, ProfileID: 1, Measured: true,
					Metric: w.Reading{Key: name, Name: name, DataType: "DOUBLE", Unit: "°C"}})
			}
		}
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		require.Greater(t, len(raw), w.MaxBytes)
		t.Logf("a full profile is %d bytes", len(raw))
		full := plan()
		require.Empty(t, full.Refusal)
		require.Len(t, full.Alarms, 1)
	})
	t.Run("slots", func(t *testing.T) {
		for acquireEvaluationSlot() {
			defer releaseEvaluationSlot()
		}
		require.Equal(t, w.PlanAnswer{Refusal: "BUSY"}, plan())
	})
	for globalPreviewGate.acquire(tenant) {
		defer globalPreviewGate.release(tenant)
	}
	require.Equal(t, w.PlanAnswer{Refusal: "BUSY"}, plan())
}
