// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/stretchr/testify/require"
)

// positionsApi wires the reader to a peer the way main does.
func positionsApi(t *testing.T, handler http.HandlerFunc) *model.Api {
	t.Helper()
	peer := httptest.NewServer(handler)
	t.Cleanup(peer.Close)
	u, err := url.Parse(peer.URL)
	require.NoError(t, err)
	port, err := strconv.ParseUint(u.Port(), 10, 32)
	require.NoError(t, err)
	api := &model.Api{}
	wireReportedPositions(api, config.DeviceStateConfiguration{Hostname: u.Hostname(), Port: uint32(port)}.Endpoint())
	return api
}

func TestReportedPositionsForwardTheCallerBearer(t *testing.T) {
	calls := 0
	api := positionsApi(t, func(w http.ResponseWriter, req *http.Request) {
		calls++
		var body struct {
			Query     string
			Variables struct{ Tokens []string }
		}
		if req.Header.Get("Authorization") != "Bearer caller-token" || json.NewDecoder(req.Body).Decode(&body) != nil ||
			body.Query != reportedPositionsQuery || len(body.Variables.Tokens) != 1 || body.Variables.Tokens[0] != "cart" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"data":{"latestLocations":[{"deviceToken":"cart","latitude":47,"longitude":8,"elevation":null,"accuracy":0.5,"verticalAccuracy":0.25,"occurredTime":"2026-12-29T10:00:00Z"}]}}`)
	})
	person := auth.WithClaims(t.Context(), &auth.Claims{TokenType: auth.TokenTypeAccess})
	got, err := api.ReportedPositions.ReportedPositions(auth.WithBearer(person, "caller-token"), []string{"cart"})
	require.NoError(t, err)
	require.Equal(t, map[string]model.ReportedPosition{"cart": {Latitude: new(47.0), Longitude: new(8.0), Accuracy: new(0.5), VerticalAccuracy: new(0.25),
		OccurredAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}}, got)

	service := auth.WithClaims(t.Context(), &auth.Claims{TokenType: auth.TokenTypeService})
	_, err = api.ReportedPositions.ReportedPositions(auth.WithBearer(service, "caller-token"), []string{"cart"})
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = api.ReportedPositions.ReportedPositions(person, []string{"cart"})
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Equal(t, 1, calls)
}

func TestReportedPositionsRefuseAnUnreadableAnswer(t *testing.T) {
	const row = `{"deviceToken":"cart","occurredTime":"2026-12-29T10:00:00Z"}`
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"status":    {502, `{"data":{"latestLocations":[]}}`, model.ErrReportedPositionsUnavailable},
		"null list": {200, `{"data":{"latestLocations":null}}`, model.ErrReportedPositionsUnavailable},
		"partial":   {200, `{"data":{"latestLocations":[]},"errors":[{"message":"x"}]}`, model.ErrReportedPositionsUnavailable},
		"duplicate": {200, `{"data":{"latestLocations":[` + row + `,` + row + `]}}`, model.ErrReportedPositionsUnavailable},
		"no time":   {200, `{"data":{"latestLocations":[{"deviceToken":"cart","occurredTime":""}]}}`, model.ErrReportedPositionsUnavailable},
		"forbidden": {200, `{"data":null,"errors":[{"extensions":{"code":"FORBIDDEN"}}]}`, auth.ErrForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			api := positionsApi(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			ctx := auth.WithBearer(auth.WithClaims(t.Context(), &auth.Claims{TokenType: auth.TokenTypeAccess}), "t")
			got, err := api.ReportedPositions.ReportedPositions(ctx, []string{"cart"})
			require.Nil(t, got)
			require.Equal(t, tc.want, err)
		})
	}
	api := &model.Api{}
	wireReportedPositions(api, config.DeviceStateConfiguration{}.Endpoint())
	require.Nil(t, api.ReportedPositions)
}
