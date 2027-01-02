// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/effect"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const effectSingle = `validateCommandEnqueue(deviceToken:"lamp", commandKey:"light")`
const effectBatch = `validateCommandEnqueueBatch(deviceTokens:["lamp","missing","lamp"], commandKey:"light")`
const checkFields = ` { allowed code effectPlan effectReason }`

type effectWire struct {
	api     *model.Api
	handler http.Handler
	issuer  *auth.Issuer
	service string
	reader  string
}

func newEffectWire(t *testing.T) effectWire {
	t.Helper()
	ctx := newBatchWireCtx(t)
	api := batchApiOf(t, ctx)
	api.EffectChecks = true
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	profile := &model.DeviceProfile{ActiveVersion: sql.NullInt32{Int32: 1, Valid: true}}
	profile.Token = "fixture-profile"
	require.NoError(t, db.Create(profile).Error)
	kind := &model.DeviceType{ProfileId: &profile.ID}
	kind.Token = "fixture-type"
	require.NoError(t, db.Create(kind).Error)
	d := &model.Device{DeviceTypeId: kind.ID}
	d.Token = "lamp"
	require.NoError(t, db.Create(d).Error)
	metric := &model.MetricDefinition{MetricKey: "watts", DataType: "DOUBLE", Unit: sql.NullString{String: "W", Valid: true}}
	metric.ID = 7
	def := datatypes.JSON(`{"metric":"watts","unit":"W","sensor":"SELF","change":{"direction":"UP","minimum":20},"baselineAgeSeconds":60,"intervalSeconds":10,"deadlineSeconds":120}`)
	raw, err := json.Marshal(model.ProfileSnapshot{
		Metrics:  []*model.MetricDefinition{metric},
		Commands: []*model.CommandDefinition{{CommandKey: "light", ExpectedEffect: &def}},
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.DeviceProfileVersion{DeviceProfileId: profile.ID, Version: 1, Snapshot: raw}).Error)

	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "fixture", time.Minute, time.Hour)
	gate := core.NewReadinessGate()
	require.True(t, gate.MarkReady(auth.NewValidator(&key.PublicKey)))
	handler := gqlcore.NewHttpHandler(gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}),
		map[gqlcore.ContextKey]interface{}{gqlcore.ContextApiKey: api}, gate)
	svc, err := issuer.IssueService("command-delivery", []string{"device:read"}, "fixture-service")
	require.NoError(t, err)
	reader, err := issuer.IssueAccess("acme", "reader", nil, []string{"device:read", "event:read"}, "fixture-reader")
	require.NoError(t, err)
	return effectWire{api, handler, issuer, svc.Token, reader.Token}
}

func (f effectWire) query(t *testing.T, doc, actor string) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": "{ " + doc + " }"})
	require.NoError(t, err)
	req := httptest.NewRequest("POST", "/graphql", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+f.service)
	req.Header.Set(auth.ServiceTenantHeader, "acme")
	if actor != "" {
		req.Header.Set(gqlcore.CommandActorHeader, "Bearer "+actor)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	var out struct {
		Data   map[string]any
		Errors []any
	}
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Empty(t, out.Errors)
	return out.Data
}

func TestEnqueueEffectSingleAndBatch(t *testing.T) {
	f := newEffectWire(t)
	single := f.query(t, effectSingle+checkFields, f.reader)["validateCommandEnqueue"].(map[string]any)
	require.Equal(t, true, single["allowed"])
	require.Nil(t, single["effectReason"])
	plan, err := effect.DecodePlan([]byte(single["effectPlan"].(string)))
	require.NoError(t, err)
	require.Equal(t, uint64(7), plan.MetricID)
	batch := f.query(t, effectBatch+" { deviceToken ... on BatchEnqueueRefusal "+checkFields+" }", f.reader)
	rows := batch["validateCommandEnqueueBatch"].([]any)
	require.Len(t, rows, 2)
	single["deviceToken"] = "lamp"
	single["code"] = "" // The batch code is non-null, including on success.
	require.Equal(t, single, rows[0])
	require.Equal(t, map[string]any{"deviceToken": "missing", "allowed": false, "code": "DEVICE_NOT_FOUND",
		"effectPlan": nil, "effectReason": nil}, rows[1])
	peer, err := f.issuer.IssueService("device-state", []string{"device:read"}, "fixture-peer")
	require.NoError(t, err)
	f.service = peer.Token
	require.Len(t, f.query(t, effectBatch+checkFields, f.reader)["validateCommandEnqueueBatch"], 1)
	f.service = f.reader
	require.Nil(t, f.query(t, effectSingle+checkFields, f.reader)["validateCommandEnqueue"].(map[string]any)["effectPlan"])
	require.Len(t, f.query(t, effectBatch+checkFields, f.reader)["validateCommandEnqueueBatch"], 1)
}

func TestEnqueueEffectBareService(t *testing.T) {
	f := newEffectWire(t)
	for _, actor := range []string{"", "invalid", f.service} {
		answer := f.query(t, effectSingle+checkFields, actor)
		require.Equal(t, map[string]any{"allowed": true, "code": nil, "effectPlan": nil, "effectReason": "EFFECT_UNAVAILABLE"}, answer["validateCommandEnqueue"])
	}
}

func TestEnqueueEffectUnavailableStillAllowed(t *testing.T) {
	f := newEffectWire(t)
	limited, err := f.issuer.IssueAccess("acme", "operator", nil, []string{"device:read"}, "fixture-operator")
	require.NoError(t, err)
	other, err := f.issuer.IssueAccess("elsewhere", "reader", nil, []string{"*"}, "fixture-other")
	require.NoError(t, err)
	scope, err := auth.NewScope([]string{"group:fixture"})
	require.NoError(t, err)
	scoped, err := f.issuer.IssueScopedTenantAccess("acme", "reader", nil, []string{"*"}, scope, "fixture-scoped")
	require.NoError(t, err)
	for _, actor := range []auth.IssuedToken{limited, other, scoped} {
		want := map[string]any{"allowed": true, "code": nil, "effectPlan": nil, "effectReason": "EFFECT_UNAVAILABLE"}
		require.Equal(t, want, f.query(t, effectSingle+checkFields, actor.Token)["validateCommandEnqueue"])
		rows := f.query(t, effectBatch+checkFields, actor.Token)["validateCommandEnqueueBatch"].([]any)
		want["code"] = ""
		require.Equal(t, want, rows[0])
	}
}

func TestEnqueueEffectReadFailureKeepsAdmission(t *testing.T) {
	f := newEffectWire(t)
	require.NoError(t, f.api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:sensor_down", func(db *gorm.DB) {
		if db.Statement.Table == "purged_tenants" {
			db.AddError(errors.New("fixture sensor unavailable"))
		}
	}))
	answer := f.query(t, effectSingle+checkFields, f.reader)
	require.Equal(t, map[string]any{"allowed": true, "code": nil, "effectPlan": nil, "effectReason": "EFFECT_UNAVAILABLE"}, answer["validateCommandEnqueue"])
}

func TestEnqueueEffectOffQueryCountAndPreviousDocument(t *testing.T) {
	f := newEffectWire(t)
	trace := traceAdmissionSQL(f.api)
	for _, doc := range []string{effectSingle, effectBatch} {
		old := doc + " { allowed code reason }"
		if doc == effectBatch {
			old = doc + " { deviceToken code reason }"
		}
		trace.statements = nil
		previous := f.query(t, old, f.reader)
		count := len(trace.statements)
		require.Positive(t, count)
		f.api.EffectChecks = false
		trace.statements = nil
		require.Equal(t, previous, f.query(t, old, f.reader))
		require.Len(t, trace.statements, count)
		trace.statements = nil
		answer := f.query(t, doc+checkFields, f.reader)
		require.Len(t, trace.statements, count)
		require.NotContains(t, strings.Join(trace.statements, " "), "device_replacements")
		if doc == effectBatch {
			require.Len(t, answer["validateCommandEnqueueBatch"], 1)
		} else {
			require.Equal(t, map[string]any{"allowed": true, "code": nil, "effectPlan": nil, "effectReason": nil}, answer["validateCommandEnqueue"])
		}
		f.api.EffectChecks = true
	}
}
