// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/stretchr/testify/require"
)

const executionFields = `token version reviewDigest termsDigest spec state expiresAt startedBy startedAt
	confirmedUntil stoppedAt stopCode lastBulkChange pendingDelivery deliveryStatus`

func outcomeHistory(t *testing.T, grant auth.Authority) context.Context {
	t.Helper()
	ctx, api := fleetWireCtx(t, person(grant))
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&model.OutcomeOffer{}, &model.OutcomePost{},
		&model.DeviceConfigurationRevision{}, &model.DeviceConfigurationReport{}))
	const spec = `{"groupToken":"g","groupVersion":1,"deviceToken":"thermostat","profileVersion":"room@1",
	"measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","low":200,"high":220,
	"minSetting":15,"maxSetting":25,"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,
	"settleSeconds":60,"maxPosts":4,"maxMovement":8}`
	var profile outcome.Profile
	require.NoError(t, json.Unmarshal([]byte(spec), &profile))
	rule, err := outcome.Parse([]byte(spec), profile)
	require.NoError(t, err)
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for i, token := range []string{"withdrawn", "past", "stopped", "starting", "running", "revoked"} {
		row := model.OutcomeOffer{Token: token, Version: 1, TermsDigest: "terms", ExpiresAt: future, CreatedAt: past}
		if i >= 2 && i <= 4 {
			row.PermitId, row.StartedBy, row.StartedAt = new(int64(i)), new("ana"), &past
			row.StartedSession, row.Observation = new("private-session"), new("private-observation")
		}
		switch token {
		case "past":
			row.ExpiresAt = past
		case "stopped":
			row.ClosedAt, row.RevokedAt, row.StopCode = &past, &past, new("USER")
		case "running":
			row.LeaseUntil = &future
		case "revoked":
			row.RevokedAt = &past
		}
		review := outcome.Review{Binding: outcome.Binding{Tenant: "acme", Token: token, Version: 1, Publisher: "private-claims"}}
		wire, digest, err := review.Freeze(rule)
		require.NoError(t, err)
		row.Review, row.ReviewDigest, row.Reviewers = string(wire), digest, "private-reviewers"
		require.NoError(t, db.Create(&row).Error)
		if token == "stopped" {
			require.NoError(t, db.Create(&model.OutcomePost{PermitId: *row.PermitId, LineId: 1,
				StepNumber: 1, HandedAt: &past}).Error)
		}
	}
	return ctx
}

func executionData(t *testing.T, ctx context.Context, args string) string {
	t.Helper()
	data, errs := execFleet(t, ctx, "{ outcomeExecutions"+args+" { rows { "+executionFields+" } nextCursor } }", nil)
	require.Empty(t, errs)
	return string(data)
}

func TestOutcomePublicProjection(t *testing.T) {
	ctx := outcomeHistory(t, auth.DeviceRead)
	data := executionData(t, ctx, `(token:"running")`)
	require.Contains(t, data, "thermostat")
	require.Contains(t, data, `"deliveryStatus":null`)
	require.Contains(t, executionData(t, ctx, `(token:"stopped")`), `"deliveryStatus":"HANDED"`)
	require.Contains(t, data, `"startedBy":"ana"`)
	require.Contains(t, data, `"state":"ACTIVE"`)
	require.NotContains(t, data, "private-")
	_, errs := execFleet(t, ctx, "{ outcomeStopTargets { rows { token } } }", nil)
	require.NotEmpty(t, errs)
}

func TestOutcomeOfferVisibility(t *testing.T) {
	ctx := outcomeHistory(t, auth.DeviceRead)
	require.Contains(t, executionData(t, ctx, `(token:"withdrawn")`), `"state":"OFFERED"`)
	require.Contains(t, executionData(t, ctx, `(token:"revoked")`), `"rows":[]`)
	require.Contains(t, executionData(t, ctx, `(token:"starting")`), `"state":"AWAITING_CONFIRMATION"`)
}

func TestOutcomeStopWithWriteAlone(t *testing.T) {
	ctx := outcomeHistory(t, auth.DeviceWrite)
	data, errs := execFleet(t, ctx, "{ outcomeStopTargets { rows { token version reviewDigest } nextCursor } }", nil)
	require.Empty(t, errs)
	require.Contains(t, string(data), "running")
	require.Contains(t, string(data), "starting")
	require.Equal(t, 2, strings.Count(string(data), `"token"`))
	_, errs = execFleet(t, ctx, "{ outcomeExecutions { rows { token } } }", nil)
	require.NotEmpty(t, errs)
}

func TestOutcomeScopeBeforeLookup(t *testing.T) {
	claims := seamClaims("ana", auth.TokenTypeAccess, auth.DeviceRead, auth.DeviceWrite)
	claims.ScopeAnchors = []string{"customer:acme-east"}
	ctx := auth.WithClaims(outcomeHistory(t, auth.DeviceRead), claims)
	for _, field := range []string{`outcomeExecutions(token:"running")`, `outcomeExecutions(token:"absent",after:"!")`, "outcomeStopTargets"} {
		_, errs := execFleet(t, ctx, "{ "+field+" { rows { token } } }", nil)
		require.Len(t, errs, 1)
		require.Contains(t, errs[0], "FORBIDDEN|"+auth.ErrScopeUnsupported.Error())
	}
}
