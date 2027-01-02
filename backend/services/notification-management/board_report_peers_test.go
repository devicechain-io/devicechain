// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/devicechain-io/dc-notification-management/report"
	"github.com/stretchr/testify/require"
)

func TestReportSenderUsesConsentForThisOccasion(t *testing.T) {
	const definition = `{"widgets":[{"id":"a","type":"latest-card","datasource":{"kind":"device","deviceToken":"pump","measurements":["temp"]}}]}`
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"publishedDashboard": map[string]any{"id": "7", "definition": definition},
		}})
	}))
	defer board.Close()
	events := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"current":[{"bucketStart":"2027-06-01T00:00:00Z","min":2,"sum":6,"max":4,"count":2}],"previous":[]}}`)
	}))
	defer events.Close()
	sender := reportSender{reader: report.NewReader(board.URL, events.URL)}
	r := &model.BoardReport{DashboardID: 7, DashboardToken: "plant", TimeZone: "UTC", WindowDays: 1,
		Permission: "p", CSVPermission: new("p")}
	for _, attach := range []bool{true, false} {
		occasion := model.ReportOccasion{End: time.Date(2027, 6, 2, 0, 0, 0, 0, time.UTC), AttachCSV: attach}
		got, err := sender.Compose(t.Context(), r, "owner", occasion)
		require.NoError(t, err)
		require.Equal(t, attach, len(got.CSV) == 1)
	}
}

func TestBoardReportsAreOffUnlessATenantIsNamed(t *testing.T) {
	policy, err := newBoardReportPolicy("", config.UserManagementConfiguration{})
	require.NoError(t, err)
	require.Nil(t, policy)
	_, err = newBoardReportPolicy("acme,,", config.UserManagementConfiguration{})
	require.ErrorContains(t, err, boardreport.TenantsEnv)
	policy, err = newBoardReportPolicy("acme", config.UserManagementConfiguration{})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"acme": true}, policy.Tenants)
	// Nothing mounts the caller's credential here, so it has no token and no other way to get one.
	_, err = policy.Permissions.Create(t.Context(), "acme", "a-member-token")
	require.Error(t, err)
}

type recordedQuery struct {
	url, tenant, document string
	variables             map[string]any
	answer                string
}

func (r *recordedQuery) Query(_ context.Context, url, tenant, document string, variables map[string]any, out any) error {
	r.url, r.tenant, r.document, r.variables = url, tenant, document, variables
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(r.answer), out)
}

func TestReportPermissionClientSpeaksTheBoardReportWire(t *testing.T) {
	fake := &recordedQuery{answer: `{"permission":{"id":"p1","expiresAt":"2027-06-01T00:00:00Z"}}`}
	client := &reportPermissionClient{client: fake, base: "http://um"}
	made, err := client.Create(t.Context(), "acme", "a-member-token")
	require.NoError(t, err)
	require.Equal(t, "p1", made.ID)
	require.Equal(t, "http://um"+boardreport.CreatePath, fake.url)
	require.Equal(t, "acme", fake.tenant)
	require.Equal(t, boardreport.CreateDocument, fake.document)
	require.Equal(t, boardreport.CreateInput{OwnerToken: "a-member-token"}, fake.variables["input"])

	fake.answer = `{"permission":{"refusal":"RIGHTS_LOST"}}`
	refused, err := client.Create(t.Context(), "acme", "a-member-token")
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalRights, refused.Refusal)
	for _, empty := range []string{`{}`, `{"permission":null}`, `{"permission":{}}`} {
		fake.answer = empty
		_, err = client.Create(t.Context(), "acme", "a-member-token")
		require.Error(t, err, "an answer that says nothing is not a permission: %s", empty)
	}

	require.NoError(t, client.Revoke(t.Context(), "acme", "p1"))
	require.Equal(t, "http://um"+boardreport.RevokePath, fake.url)
	require.Equal(t, boardreport.RevokeDocument, fake.document)
	require.Equal(t, boardreport.PermissionInput{ID: "p1"}, fake.variables["input"])

	fake.answer = `{"token":{"token":"t1","recipients":["eva@x.io"]}}`
	token, err := client.Token(t.Context(), "acme", "p1", []string{"eva@x.io", "ben@x.io"})
	require.NoError(t, err)
	require.Equal(t, boardreport.Token{Token: "t1", Recipients: []string{"eva@x.io"}}, token)
	require.Equal(t, "http://um"+boardreport.TokenPath, fake.url)
	require.Equal(t, "acme", fake.tenant)
	require.Equal(t, boardreport.TokenDocument, fake.document)
	require.Equal(t, boardreport.TokenInput{ID: "p1", Recipients: []string{"eva@x.io", "ben@x.io"}}, fake.variables["input"])
	fake.answer = `{"token":{"refusal":"REVOKED"}}`
	token, err = client.Token(t.Context(), "acme", "p1", nil)
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalRevoked, token.Refusal)
	for _, neither := range []string{`{}`, `{"token":{}}`} {
		fake.answer = neither
		_, err = client.Token(t.Context(), "acme", "p1", nil)
		require.Error(t, err, neither)
	}
}
