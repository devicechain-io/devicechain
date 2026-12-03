// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/stretchr/testify/require"
)

func TestPublishRefusalCarriesDesiredOverlapSize(t *testing.T) {
	for _, tc := range []struct {
		name, fields, size string
		count              int64
		capped             bool
	}{
		{"exact", `,"overlapCount":3,"overlapCountCapped":false`, "3", 3, false},
		{"capped", `,"overlapCount":1000,"overlapCountCapped":true`, "at least 1000", 1000, true},
		{"missing", ``, "unknown", 0, false},
		{"null", `,"overlapCount":null,"overlapCountCapped":null`, "unknown", 0, false},
		{"zero is unusable for an overlap", `,"overlapCount":0,"overlapCountCapped":false`, "unknown", 0, false},
		{"missing cap flag", `,"overlapCount":3`, "unknown", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 7),
				seamtest.Data("groupTargetsIntersect", fmt.Sprintf(`{"rejected":false,"intersects":true%s}`, tc.fields))))
			_, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
			var refusal *model.Error
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, model.CodeOverlappingIntent, refusal.Code)
			ext := refusal.Extensions()
			require.Equal(t, "other", ext["otherIntentToken"])
			require.Equal(t, tc.size, ext["overlapSize"])
			require.Contains(t, refusal.Message, tc.size)
			if tc.count == 0 {
				require.NotContains(t, ext, "overlapCount")
			} else {
				require.Equal(t, tc.count, ext["overlapCount"])
				require.Equal(t, tc.capped, ext["overlapCountCapped"])
			}
			require.Contains(t, dm.Requests()[1].Query, "overlapCount")
		})
	}
}

func TestOldSeamStillRefusesOverlapWithUnknownSize(t *testing.T) {
	for _, field := range []string{"overlapCount", "overlapCountCapped"} {
		t.Run(field, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
				if r.Field() == "configurationKeyStateDigest" {
					return seamtest.Accepted(3, 7)
				}
				if strings.Contains(r.Query, "overlapCount") {
					return seamtest.Errors("", fmt.Sprintf(`Cannot query field %q on type "GroupTargetsIntersection".`, field))
				}
				return seamtest.Intersects(true)
			})
			_, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
			var refusal *model.Error
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, model.CodeOverlappingIntent, refusal.Code)
			require.Equal(t, "other", refusal.Extensions()["otherIntentToken"])
			require.Equal(t, "unknown", refusal.Extensions()["overlapSize"])
			require.NotContains(t, refusal.Extensions(), "overlapCount")
			reqs := dm.Requests()
			require.Len(t, reqs, 3, "digest, extended intersection, legacy intersection")
			require.Equal(t, reqs[1].Variables, reqs[2].Variables)
			for _, r := range reqs {
				require.Equal(t, tenant, r.Tenant)
			}
		})
	}
}

func TestOldSeamDisjointTargetStillPublishes(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		if r.Field() == "configurationKeyStateDigest" {
			return seamtest.Accepted(3, 7)
		}
		if strings.Contains(r.Query, "overlapCount") {
			return seamtest.Errors("", `Cannot query field "overlapCount" on type "GroupTargetsIntersection".`)
		}
		return seamtest.Intersects(false)
	})
	p, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
	require.NoError(t, err, "an optional field missing during an upgrade cannot prevent publication")
	require.Equal(t, int64(7), p.MemberCount)
	require.Len(t, dm.Requests(), 3)
}
