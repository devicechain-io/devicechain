// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestTenantInferenceUsageHandler(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.InferenceUsageReceipt{}))
	api := &model.Api{RDB: &rdb.RdbManager{Database: db}}
	// Shared key across tenants, a second receipt before midnight and an empty last day.
	when := time.Date(2026, 11, 1, 23, 59, 59, 0, time.UTC)
	for _, row := range []model.InferenceUsageReceipt{
		{TenantId: "acme", ReceiptID: "shared", AdmittedAt: &when},
		{TenantId: "other", ReceiptID: "shared", AdmittedAt: &when},
		{TenantId: "acme", ReceiptID: "second", AdmittedAt: &when},
	} {
		require.NoError(t, api.RDB.DB(core.WithTenant(t.Context(), row.TenantId)).Create(&row).Error)
	}

	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "usage-test", time.Minute, time.Hour)
	gate := core.NewReadinessGate()
	require.True(t, gate.MarkReady(auth.NewValidator(&key.PublicKey)))
	schema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	handler := gqlcore.NewAdminHttpHandler(schema, map[gqlcore.ContextKey]interface{}{
		gqlcore.ContextApiKey: api,
	}, gate)

	const query = `query($tenant: String!, $from: String!, $to: String!) {
		tenantInferenceUsage(tenant: $tenant, from: $from, to: $to) { tenant day count quality }
	}`
	post := func(token auth.IssuedToken, tenant, from, to string, status int) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"query":     query,
			"variables": map[string]string{"tenant": tenant, "from": from, "to": to},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/admin/graphql", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token.Token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec.Body.String()
	}

	const from, to = "2026-11-01", "2026-11-02"
	access, err := issuer.IssueTenantAccess("acme", "admin@example.com", nil, []string{"*"}, false, "access")
	require.NoError(t, err)
	post(access, "acme", from, to, http.StatusUnauthorized)
	other, err := issuer.IssueIdentity("other@example.com", "epoch", "sid", nil, []string{"tenant:read", "ai:admin"}, "other")
	require.NoError(t, err)
	denied := post(other, "acme", from, to, http.StatusOK)
	require.Contains(t, denied, "forbidden")
	require.NotContains(t, denied, "LOWER_BOUND")

	operator, err := issuer.IssueIdentity("ops@example.com", "epoch", "sid", nil, []string{"usage:read"}, "ops")
	require.NoError(t, err)
	require.JSONEq(t, `{"data":{"tenantInferenceUsage":[
		{"tenant":"acme","day":"2026-11-01","count":2,"quality":"LOWER_BOUND"},
		{"tenant":"acme","day":"2026-11-02","count":0,"quality":"LOWER_BOUND"}
	]}}`, post(operator, "acme", from, to, http.StatusOK))
	require.JSONEq(t, `{"data":{"tenantInferenceUsage":[
		{"tenant":"other","day":"2026-11-01","count":1,"quality":"LOWER_BOUND"}
	]}}`, post(operator, "other", from, from, http.StatusOK))

	for _, args := range [][3]string{
		{"", from, to}, {"acme", "yesterday", to}, {"acme", from, "2026-11-31"},
		{"acme", to, from}, {"acme", from, "2027-11-02"},
	} {
		reply := post(operator, args[0], args[1], args[2], http.StatusOK)
		require.Contains(t, reply, `"errors"`, args)
		require.NotContains(t, reply, "LOWER_BOUND", args)
	}

	// An unavailable receipt store must never look like zero usage.
	require.NoError(t, db.Migrator().DropTable(&model.InferenceUsageReceipt{}))
	require.Contains(t, post(operator, "acme", from, to, http.StatusOK), `"errors"`)
}
