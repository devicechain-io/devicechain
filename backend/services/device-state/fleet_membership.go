// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/httptransport"
)

// Like command-delivery's proposal target reader, this client forwards only
// the verified caller's bearer to the configured device-management GraphQL
// endpoint. It has no service credentials or redirect path.
type fleetMembershipReader struct {
	url  string
	http *http.Client
}

func newFleetMembershipReader(url string) *fleetMembershipReader {
	return &fleetMembershipReader{url: url, http: &http.Client{
		Transport:     httptransport.New(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

const fleetMembershipQuery = `query FleetMeasurementMembers($target: FleetMeasurementMembersTargetInput!, $cap: Int!) {
	fleetMeasurementMembers(target: $target, cap: $cap) { token id }
}`

func (r *fleetMembershipReader) Members(ctx context.Context, target model.FleetLatestTarget) (map[string]uint64, error) {
	unverified := &model.FleetLatestError{Code: "FLEET_MEMBERSHIP_UNVERIFIED", Message: "could not verify the visible fleet membership"}
	bearer, ok := auth.BearerFromContext(ctx)
	if !ok {
		return nil, unverified
	}
	body, err := json.Marshal(map[string]any{
		"query":     fleetMembershipQuery,
		"variables": map[string]any{"target": target, "cap": model.MaxFleetLatestMembers},
	})
	if err != nil {
		return nil, unverified
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(body))
	if err != nil {
		return nil, unverified
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, unverified
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, unverified
	}
	const maxResponse = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return nil, unverified
	}
	var envelope struct {
		Data struct {
			Members []*struct{ Token, ID string } `json:"fleetMeasurementMembers"`
		}
		Errors []struct{ Extensions struct{ Code string } }
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, unverified
	}
	limit := model.FleetLatestLimitError()
	if len(envelope.Errors) == 1 && envelope.Data.Members == nil {
		switch envelope.Errors[0].Extensions.Code {
		case limit.Code:
			return nil, limit
		case "FORBIDDEN":
			return nil, &model.FleetLatestError{Code: "FORBIDDEN", Message: auth.ErrForbidden.Error()}
		}
	}
	if len(envelope.Errors) != 0 || envelope.Data.Members == nil {
		return nil, unverified
	}
	if len(envelope.Data.Members) > model.MaxFleetLatestMembers {
		return nil, limit
	}
	members := make(map[string]uint64, len(envelope.Data.Members))
	for _, member := range envelope.Data.Members {
		if member == nil || member.Token == "" || members[member.Token] != 0 {
			return nil, unverified
		}
		id, err := deviceidentity.ParseID(member.ID)
		if err != nil {
			return nil, unverified
		}
		members[member.Token] = id
	}
	return members, nil
}
