// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
)

type overlapSeam struct{ answer model.IntersectAnswer }

func (s overlapSeam) Digest(context.Context, model.Target, string) (model.DigestAnswer, error) {
	typ, digest := "LONG", fmt.Sprintf("sha256:%064d", 0)
	return model.DigestAnswer{ResolvedVersion: 1, MemberCount: 2000, Digest: &digest,
		Declarations: []model.Declaration{{DeclaredValueType: &typ, Count: 2000}}}, nil
}

func (s overlapSeam) Intersect(context.Context, model.Target, model.Target) (model.IntersectAnswer, error) {
	return s.answer, nil
}

func TestPublishServesOverlapSizeExtensions(t *testing.T) {
	for _, size := range []string{"3", "at least 1000", "unknown"} {
		t.Run(size, func(t *testing.T) {
			yes, capped, count := true, size == "at least 1000", int64(3)
			if capped {
				count = 1000
			}
			a := model.IntersectAnswer{Intersects: &yes, OverlapCount: &count, OverlapCountCapped: &capped}
			if size == "unknown" {
				a.OverlapCount, a.OverlapCountCapped = nil, nil
			}
			db := partialupdatetest.NewSQLiteDB(t)
			require.NoError(t, schema.NewIntentsSchema().Migrate(db))
			require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
			require.NoError(t, schema.NewIntentReconcileSchema().Migrate(db))
			api := model.NewApi(&rdb.RdbManager{Database: db}, overlapSeam{a})
			ctx := person("acme", auth.IntentWrite, auth.DeviceRead)
			const spec = `{"target":{"groupToken":"group","groupVersion":1},"point":{"configKey":"dim"},
"value":{"valueType":"LONG","value":"40"},"class":"SCHEDULE","ceiling":{"maxDevices":2000},
"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`
			otherSpec := strings.Replace(spec, `"value":"40"`, `"value":"41"`, 1)
			other, err := api.Create(ctx, model.CreateRequest{Token: "other", Name: "other", Spec: otherSpec}, "jane")
			require.NoError(t, err)
			_, err = api.Publish(ctx, other.Token, other.DraftDigest.String, "jane")
			require.NoError(t, err)
			draft, err := api.Create(ctx, model.CreateRequest{Token: "self", Name: "self", Spec: spec}, "jane")
			require.NoError(t, err)
			r := &SchemaResolver{IntentStore: api, Lifecycle: activeLifecycle(), BoundaryHeld: held}
			resp := gqlcore.MustParseSchema(SchemaContent, r).Exec(ctx,
				fmt.Sprintf(`mutation { publishIntent(token: "self", draftDigest: %q) { token } }`, draft.DraftDigest.String), "", nil)
			require.Len(t, resp.Errors, 1)
			ext := resp.Errors[0].Extensions
			require.Equal(t, model.CodeOverlappingIntent, ext["code"])
			require.Equal(t, "other", ext["otherIntentToken"])
			require.Equal(t, size, ext["overlapSize"])
			require.Contains(t, resp.Errors[0].Message, size)
			if size == "unknown" {
				require.NotContains(t, ext, "overlapCount")
			} else {
				require.Equal(t, count, ext["overlapCount"])
				require.Equal(t, capped, ext["overlapCountCapped"])
			}
			stored, err := api.IntentByToken(ctx, "self")
			require.NoError(t, err)
			require.Equal(t, "DRAFT", stored.Lifecycle, "refused publish writes no version")
			require.False(t, stored.PublishedVersion.Valid)
		})
	}
}
