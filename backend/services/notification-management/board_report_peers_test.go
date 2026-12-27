// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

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
}

func TestPublishedBoardReaderUsesTheMembersOwnToken(t *testing.T) {
	status, answer := http.StatusOK, ""
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":{"publishedDashboard":{"id":"42"}}}`)
	}))
	defer elsewhere.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Query     string
			Variables struct{ Token string }
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Query != publishedBoardQuery ||
			body.Variables.Token != "plant" || req.Header.Get("Authorization") != "Bearer a-member-token" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Location", elsewhere.URL)
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	defer peer.Close()
	reader := newPublishedBoardReader(peer.URL)
	for _, c := range []struct {
		name, answer string
		status       int
		want         *model.PublishedBoard
		err          error
	}{
		{name: "published", answer: `{"data":{"publishedDashboard":{"id":"42"}}}`, want: &model.PublishedBoard{ID: 42}},
		{name: "none they may open", answer: `{"data":{"publishedDashboard":null}}`},
		{name: "not published", answer: `{"data":{"publishedDashboard":null},"errors":[{"message":"m","extensions":{"code":"NOT_PUBLISHED"}}]}`},
		{name: "no right", answer: `{"data":null,"errors":[{"message":"m","extensions":{"code":"FORBIDDEN"}}]}`, err: auth.ErrForbidden},
		{name: "an older service without the field", answer: `{"errors":[{"message":"Cannot query field \"id\""}]}`, err: errDashboardsUnavailable},
		{name: "no id", answer: `{"data":{"publishedDashboard":{}}}`, err: errDashboardsUnavailable},
		{name: "not json", answer: `<html>`, err: errDashboardsUnavailable},
		{name: "outage", status: http.StatusBadGateway, err: errDashboardsUnavailable},
		{name: "redirect", status: http.StatusTemporaryRedirect, err: errDashboardsUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, answer = max(c.status, http.StatusOK), c.answer
			got, err := reader.Published(t.Context(), "a-member-token", "plant")
			require.ErrorIs(t, err, c.err)
			require.Equal(t, c.want, got)
		})
	}
}
