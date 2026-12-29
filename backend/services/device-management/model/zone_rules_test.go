// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func publishZoneRule(api *Api, ctx context.Context, expr, kind string) (*DeviceProfileVersion, error) {
	payload := map[string]string{
		"sendCommand": `{"command":"stop"}`, "raiseAlarm": `{}`,
		"publish": `{"connectorRef":"events"}`, "httpCall": `{"url":"https://example.org"}`,
	}
	def := fmt.Sprintf(`{"name":"test","type":"threshold","severity":"major","when":{"cel":%q},"actions":[{"type":%q,%q:%s}]}`, expr, kind, kind, payload[kind])
	if _, err := api.UpdateDetectionRule(ctx, "r", &DetectionRuleUpdateRequest{Definition: dcgraphql.OptionalStringOf(def)}); err != nil {
		return nil, err
	}
	return api.PublishDeviceProfile(ctx, "p", nil, nil, "publisher")
}

func TestZoneCommandPublish(t *testing.T) {
	api := newPublishEmitTestApi(t)
	ctx := ruleActionClaims(auth.CommandWrite, auth.ConnectorWrite)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	require.NoError(t, api.RDB.Database.AutoMigrate(&GeoFence{}))
	doc, _, err := canonicalizeZone(testPrism, zoneBay())
	require.NoError(t, err)
	f := &GeoFence{Geometry: datatypes.JSON(doc)}
	f.Token = "yard"
	require.NoError(t, api.RDB.DB(ctx).Create(f).Error)

	// Even with writes off, activation must protect an existing prism.
	for _, expr := range []string{`geo.inFence("yard")`, `!geo.inFence('y\u0061rd')`, `geo.inFence(device)`} {
		for _, kind := range []string{"sendCommand", "publish", "httpCall"} {
			_, err = publishZoneRule(api, ctx, expr, kind)
			require.ErrorContains(t, err, "alarm-only", "%s %s", expr, kind)
		}
	}
	_, err = publishZoneRule(api, ctx, `geo.inFence("yard")`, "raiseAlarm")
	require.NoError(t, err)
	_, err = publishZoneRule(api, ctx, `geo.inFence("other")`, "sendCommand")
	require.NoError(t, err)
}
