// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/stretchr/testify/require"
)

const scheduleFields = `startAt waitingUntil maxInFlight`

func TestARolloutScheduleRoundTripsThroughTheSchema(t *testing.T) {
	p, _ := rolloutPlane(t)
	writer, reader := p.ctx("acme", auth.ArtifactWrite), p.ctx("acme", auth.ArtifactRead)
	create := `mutation($r: UpdateRolloutCreateRequest!) { createUpdateRollout(request: $r) { ` + scheduleFields + ` } }`
	request := map[string]any{"token": "r1", "artifactToken": "fw-1", "groupToken": "fleet", "maxInFlight": 1,
		"startAt": "2026-11-01T10:00:00+01:00"}
	resp := p.exec(writer, create, map[string]any{"r": request})
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"createUpdateRollout":{"startAt":"2026-11-01T09:00:00Z","waitingUntil":null,"maxInFlight":1}}`, string(resp.Data))

	require.Empty(t, p.exec(writer, `mutation { createUpdateRollout(request: {token: "plain", artifactToken: "fw-1", groupToken: "fleet", maxInFlight: 1}) { token } }`, nil).Errors)
	resp = p.exec(reader, `{ updateRollout(token: "plain") { `+scheduleFields+` } }`, nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"updateRollout":{"startAt":null,"waitingUntil":null,"maxInFlight":1}}`, string(resp.Data))

	request["token"], request["startAt"] = "r2", "tomorrow"
	require.Equal(t, model.CodeInvalidRollout, code(p.exec(writer, create, map[string]any{"r": request})))
}
