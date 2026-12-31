// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func enableBuildingV3(t *testing.T) {
	t.Helper()
	enableBuildingV2(t)
	t.Setenv("DC_BUILDINGS_V3_WRITES", "true")
}

func TestBindingSwitch(t *testing.T) {
	enableBuildingV2(t)
	t.Setenv("DC_BUILDINGS_V3_WRITES", "invalid")
	_, err := BuildingV3WritesEnabled(os.Getenv)
	require.ErrorContains(t, err, "DC_BUILDINGS_V3_WRITES")
	t.Setenv("DC_BUILDINGS_V3_WRITES", "true")
	t.Setenv("DC_BUILDINGS_V2_WRITES", "false")
	require.False(t, BuildingV3Writes())
}

func bindingDevice(t *testing.T, api *Api, ctx context.Context, token string) string {
	t.Helper()
	d := &Device{}
	d.Token = token
	require.NoError(t, api.RDB.DB(ctx).Create(d).Error)
	return fmt.Sprint(d.ID)
}

func bindingDoc(raw, motor, meter string) string {
	return strings.NewReplacer(`"id":"42","token":"motor"`, `"id":"`+motor+`","token":"motor"`,
		`"id":"43","token":"meter"`, `"id":"`+meter+`","token":"meter"`).Replace(pipeDoc(raw, flowPipe))
}

func requireBadBinding(t *testing.T, err error, key string) {
	t.Helper()
	require.ErrorAs(t, err, new(*InvalidArgumentError))
	require.Contains(t, err.Error(), key)
}

func TestBindingCreateAndSave(t *testing.T) {
	enableBuildingV3(t)
	api, ctx, doc := buildingFixture(t)
	motor := bindingDevice(t, api, ctx, "motor")
	meter := bindingDevice(t, api, ctx, "meter")
	_, err := api.CreateBuilding(ctx, "hq", "HQ", bindingDoc(doc, meter, meter))
	requireBadBinding(t, err, "p1")
	b := seedReadyBuilding(t, api, ctx, bindingDoc(doc, motor, meter))
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), bindingDoc(doc, motor, motor))
	requireBadBinding(t, err, "line")
}

func TestBindingOtherTenant(t *testing.T) {
	enableBuildingV3(t)
	api, ctx, doc := buildingFixture(t)
	motor := bindingDevice(t, api, core.WithTenant(ctx, "other"), "motor")
	_, err := api.CreateBuilding(ctx, "hq", "HQ", bindingDoc(doc, motor, bindingDevice(t, api, ctx, "meter")))
	requireBadBinding(t, err, "p1")
	require.NotContains(t, err.Error(), "other")
}

const unboundBinding = `"binding":{"metricKey":"","thresholds":[],"staleAfterSeconds":180,"onAt":1}`

func unboundDoc(kind, binding string) string {
	body := strings.Replace(pumpBody, `"kind":"pump"`, `"kind":"`+kind+`"`, 1)
	return equipmentDoc(planWith(squareRoom), body[:strings.Index(body, `"binding"`)]+binding+"}")
}

// Equipment is placed first and bound to a device later.
func TestBindingUnboundRoundTrip(t *testing.T) {
	for _, kind := range []string{"pump", "tank"} {
		_, out, err := readBuildingDocument([]byte(unboundDoc(kind, unboundBinding)), false)
		require.NoError(t, err, kind)
		var got struct {
			Equipment []struct{ Binding json.RawMessage }
		}
		require.NoError(t, json.Unmarshal(out, &got))
		require.JSONEq(t, strings.TrimPrefix(unboundBinding, `"binding":`), string(got.Equipment[0].Binding), kind)
	}
}

func TestBindingWithDeviceStaysComplete(t *testing.T) {
	const device = `"binding":{"device":{"id":"42","token":"motor"},`
	for kind, binding := range map[string]string{
		"pump": device + `"metricKey":"","thresholds":[],"staleAfterSeconds":180}`,
		"tank": device + `"metricKey":"level","thresholds":[],"staleAfterSeconds":180}`,
	} {
		_, _, err := readBuildingDocument([]byte(unboundDoc(kind, binding)), false)
		require.ErrorContains(t, err, "p1", kind)
	}
	_, _, err := readBuildingDocument([]byte(unboundDoc("tank",
		`"binding":{"metricKey":"","min":1,"thresholds":[],"staleAfterSeconds":180}`)), false)
	require.ErrorContains(t, err, "p1")
}
