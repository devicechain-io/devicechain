// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// seedPresenceMix seeds one device in each presence class: online (inferred, by activity),
// quiet (inferred, swept inactive), disconnected (asserted, reported gone) and an asserted one
// that is connected.
func seedPresenceMix(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	if _, err := api.MergeDeviceState(ctx, "online", at, nil, DeviceIdentity{}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.MergeDeviceState(ctx, "quiet", at, nil, DeviceIdentity{}); err != nil {
		t.Fatal(err)
	}
	if res := api.RDB.DB(ctx).Model(&DeviceState{}).Where("device_token = ?", "quiet").Update("active", false); res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("deactivating quiet: %v (%d rows)", res.Error, res.RowsAffected)
	}
	for _, c := range []struct {
		token string
		claim presence.Claim
		sid   uint64
	}{{"gone", presence.ClaimDisconnected, 1}, {"asserted-up", presence.ClaimConnected, 2}} {
		if _, err := api.MergeDeviceState(ctx, c.token, at,
			&PresenceTransition{Claim: c.claim, SessionId: c.sid, OccurredAt: at}, DeviceIdentity{Source: "mqtt1", ExternalId: c.token}); err != nil {
			t.Fatal(err)
		}
	}
	return api, ctx
}

func ptrTo[T any](v T) *T { return &v }

func tokensOf(rows []DeviceState) string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.DeviceToken)
	}
	return strings.Join(sortedStrings(out), ",")
}

func sortedStrings(in []string) []string {
	for i := range in {
		for j := i + 1; j < len(in); j++ {
			if in[j] < in[i] {
				in[i], in[j] = in[j], in[i]
			}
		}
	}
	return in
}

// The presence-source filter narrows inside the active filter, so "disconnected" (inactive and
// asserted) is told apart from "offline" (inactive) in the SERVER's page and total, which is
// what keeps a paged list correct.
func TestDeviceStatesFilterByPresenceSource(t *testing.T) {
	api, ctx := seedPresenceMix(t)
	cases := []struct {
		name   string
		active *bool
		source *string
		want   string
	}{
		{"offline", ptrTo(false), nil, "gone,quiet"},
		{"disconnected", ptrTo(false), ptrTo(PresenceSourceAsserted), "gone"},
		{"quiet", ptrTo(false), ptrTo(PresenceSourceInferred), "quiet"},
		{"online", ptrTo(true), nil, "asserted-up,online"},
		{"asserted any", nil, ptrTo(PresenceSourceAsserted), "asserted-up,gone"},
		{"any", nil, nil, "asserted-up,gone,online,quiet"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := api.DeviceStates(ctx, DeviceStateSearchCriteria{
				Pagination: rdb.Pagination{PageNumber: 1, PageSize: 1}, Active: c.active, PresenceSource: c.source,
			})
			if err != nil {
				t.Fatal(err)
			}
			all, err := api.DeviceStates(ctx, DeviceStateSearchCriteria{
				Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}, Active: c.active, PresenceSource: c.source,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := tokensOf(all.Results); got != c.want {
				t.Fatalf("rows = %s, want %s", got, c.want)
			}
			if int(res.Pagination.TotalRecords) != len(all.Results) {
				t.Fatalf("total on a one-row page = %v, want %d", res.Pagination.TotalRecords, len(all.Results))
			}
		})
	}
}

func TestDeviceStatesRefuseAnUnknownPresenceSource(t *testing.T) {
	api, ctx := seedPresenceMix(t)
	_, err := api.DeviceStates(ctx, DeviceStateSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}, PresenceSource: ptrTo("asserted"),
	})
	if err == nil || !strings.Contains(err.Error(), "presenceSource") {
		t.Fatalf("an unknown presence source must be refused, got %v", err)
	}
}
