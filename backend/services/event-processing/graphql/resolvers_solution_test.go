// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-processing/internal/nldraft"
	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
)

const coldRoomRecipe = `{"version":1,"token":"cold-room","name":"Cold room",
 "metrics":[{"key":"temperature","name":"Temperature","dataType":"DOUBLE","unit":"°C"}],
 "alarms":[{"key":"too-warm","name":"Too warm","metric":"temperature","op":"gt","threshold":5,"forSeconds":60,"severity":"major"}],
 "dashboard":"overview"}`

type solutionPlanWire struct {
	CompileSolution struct {
		DeviceBundleJson *string
		Checks           []struct {
			AlarmKey, Expect string
			Value            float64
			Seconds          int
			Passed           bool
		}
		Diagnostics []struct{ Path, Code string }
	}
}

func execCompileSolution(t *testing.T, ctx context.Context, recipe string) (solutionPlanWire, string) {
	t.Helper()
	resp := evalSchema(t, &SchemaResolver{}).Exec(ctx, `query($r: String!) { compileSolution(recipeJson: $r) {
	  deviceBundleJson checks { alarmKey expect value seconds passed } diagnostics { path code } } }`, "", map[string]any{"r": recipe})
	if len(resp.Errors) > 0 {
		return solutionPlanWire{}, resp.Errors[0].Message
	}
	var out solutionPlanWire
	require.NoError(t, json.Unmarshal(resp.Data, &out))
	return out, ""
}

func TestCompileSolutionReturnsATestedBundle(t *testing.T) {
	out, msg := execCompileSolution(t, previewCtx(auth.DeviceRead), coldRoomRecipe)
	require.Empty(t, msg)
	require.Empty(t, out.CompileSolution.Diagnostics)
	require.NotNil(t, out.CompileSolution.DeviceBundleJson)
	_, err := solutionwire.Decode(*out.CompileSolution.DeviceBundleJson)
	require.NoError(t, err)
	expected := []string{}
	for _, c := range out.CompileSolution.Checks {
		require.True(t, c.Passed, c.Expect)
		expected = append(expected, c.Expect)
	}
	require.ElementsMatch(t, []string{"WAITS", "STAYS_QUIET", "RAISES", "CLEARS"}, expected)
}

func TestCompileSolutionRefusals(t *testing.T) {
	out, msg := execCompileSolution(t, previewCtx(auth.DeviceRead), strings.Replace(coldRoomRecipe, `"threshold":5,`, "", 1))
	require.Empty(t, msg)
	require.Nil(t, out.CompileSolution.DeviceBundleJson)
	require.Empty(t, out.CompileSolution.Checks)
	require.Equal(t, "alarms[0].threshold", out.CompileSolution.Diagnostics[0].Path)
	require.Equal(t, "REQUIRED", out.CompileSolution.Diagnostics[0].Code)

	_, msg = execCompileSolution(t, previewCtx(), coldRoomRecipe)
	require.NotEmpty(t, msg, "device:read is required")

	require.True(t, globalPreviewGate.acquire("acme"))
	for globalPreviewGate.acquire("acme") {
		defer globalPreviewGate.release("acme")
	}
	defer globalPreviewGate.release("acme")
	out, msg = execCompileSolution(t, previewCtx(auth.DeviceRead), coldRoomRecipe)
	require.Empty(t, msg)
	require.Equal(t, "BUSY", out.CompileSolution.Diagnostics[0].Code)
}

func TestDraftSolutionFromText(t *testing.T) {
	draft := func(r *SchemaResolver, ctx context.Context) (string, string) {
		resp := evalSchema(t, r).Exec(ctx, `mutation { draftSolutionFromText(text: "Cold room, warn above 5 °C") {
		  status recipeJson question diagnostics { code } attempts model } }`, "", nil)
		if len(resp.Errors) > 0 {
			return "", resp.Errors[0].Message
		}
		return string(resp.Data), ""
	}
	wired := &SchemaResolver{SolutionDrafter: solution.NewDrafter(stubInferer{out: nldraft.InferOutput{Candidate: coldRoomRecipe, Model: "m", Provider: "p"}})}
	data, msg := draft(wired, previewCtx(auth.DeviceWrite))
	require.Empty(t, msg)
	require.Contains(t, data, `"status":"DRAFTED"`)
	require.Contains(t, data, `"attempts":1,"model":"m"`)

	data, msg = draft(&SchemaResolver{}, previewCtx(auth.DeviceWrite))
	require.Empty(t, msg, "an installation without AI is an answer, not an error")
	require.JSONEq(t, `{"draftSolutionFromText":{"status":"UNAVAILABLE","recipeJson":null,"question":null,"diagnostics":[],"attempts":0,"model":null}}`, data)

	_, msg = draft(wired, previewCtx(auth.DeviceRead))
	require.NotEmpty(t, msg, "device:write is required")
}
