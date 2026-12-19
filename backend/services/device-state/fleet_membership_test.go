// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestFleetMembershipForwardsCallerBearer(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer caller-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body struct {
			Query     string
			Variables struct {
				Cap    int
				Target model.FleetLatestTarget
			}
		}
		err := json.NewDecoder(req.Body).Decode(&body)
		if err != nil || body.Query != fleetMembershipQuery || body.Variables.Cap != model.MaxFleetLatestMembers ||
			body.Variables.Target.CustomerToken == nil || *body.Variables.Target.CustomerToken != "acme" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"data":{"fleetMeasurementMembers":[{"token":"meter","id":"9007199254740993"}]}}`)
	}))
	defer peer.Close()
	customer := "acme"
	target := model.FleetLatestTarget{CustomerToken: &customer}
	client := newFleetMembershipReader(peer.URL)
	got, err := client.Members(auth.WithBearer(t.Context(), "caller-token"), target)
	require.NoError(t, err)
	require.Equal(t, map[string]uint64{"meter": 9007199254740993}, got)

	_, err = client.Members(t.Context(), target)
	require.Error(t, err)
}

func TestFleetMembershipRefusesPartialOrUnverifiableAnswer(t *testing.T) {
	for name, response := range map[string]string{
		"missing list":     `{"data":{}}`,
		"null list":        `{"data":{"fleetMeasurementMembers":null}}`,
		"partial":          `{"data":{"fleetMeasurementMembers":[]},"errors":[{"message":"incomplete"}]}`,
		"duplicate":        `{"data":{"fleetMeasurementMembers":[{"token":"meter","id":"1"},{"token":"meter","id":"2"}]}}`,
		"missing identity": `{"data":{"fleetMeasurementMembers":[{"token":"meter"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, response)
			}))
			defer peer.Close()
			got, err := newFleetMembershipReader(peer.URL).Members(auth.WithBearer(t.Context(), "viewer"), model.FleetLatestTarget{})
			require.Nil(t, got)
			var refusal *model.FleetLatestError
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, "FLEET_MEMBERSHIP_UNVERIFIED", refusal.Code)
		})
	}
}
