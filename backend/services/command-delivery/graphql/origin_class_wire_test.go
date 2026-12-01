// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/control"
)

// TestOriginClassIsServedAsRecordedAndNullWhenNot: a recorded class is served as its enum
// value; a row without one (written before the column, or by a previous-release pod) is
// served null, never the OPTIMIZATION control.Parse reads it as.
func TestOriginClassIsServedAsRecordedAndNullWhenNot(t *testing.T) {
	ctx, api := newWireTestCtx(t)
	db := api.RDB.DB(ctx)
	// A previous-release pod's insert does not name the column: SkipHooks stands in for it.
	legacy := db.Session(&gorm.Session{SkipHooks: true})
	rows := map[string]sql.NullString{
		"o-null":     {},
		"o-unknown":  {String: "TOMORROWS_CLASS", Valid: true},
		"o-manual":   {String: string(control.ClassManual), Valid: true},
		"o-schedule": {String: string(control.ClassSchedule), Valid: true},
	}
	batchIds := map[string]uint{}
	for token, class := range rows {
		c := &model.Command{DeviceToken: "device-1", Name: "reboot", Status: model.CommandQueued.String(), OriginClass: class}
		c.Token = token
		require.NoError(t, legacy.Create(c).Error)
		b := &model.CommandBatch{Name: "reboot", TargetKind: "DEVICES", OriginClass: class}
		b.Token = "b-" + token
		require.NoError(t, legacy.Create(b).Error)
		batchIds[token] = b.ID
	}
	want := map[string]any{"o-null": nil, "o-unknown": nil, "o-manual": "MANUAL", "o-schedule": "SCHEDULE"}

	var got struct {
		CommandsByToken []struct {
			Token       string
			OriginClass any
		}
	}
	decodeInto(t, exec(t, ctx, `query($t: [String!]!) { commandsByToken(tokens: $t) { token originClass } }`,
		map[string]any{"t": []any{"o-null", "o-unknown", "o-manual", "o-schedule"}}), &got)
	require.Len(t, got.CommandsByToken, len(want))
	for _, c := range got.CommandsByToken {
		require.Equalf(t, want[c.Token], c.OriginClass, "command %s", c.Token)
	}

	for token, class := range want {
		var batch struct {
			CommandBatchesById []struct{ OriginClass any }
		}
		decodeInto(t, exec(t, ctx, `query($ids: [String!]!) { commandBatchesById(ids: $ids) { originClass } }`,
			map[string]any{"ids": []any{fmt.Sprint(batchIds[token])}}), &batch)
		require.Len(t, batch.CommandBatchesById, 1)
		require.Equalf(t, class, batch.CommandBatchesById[0].OriginClass, "batch b-%s", token)
	}
}

func decodeInto(t *testing.T, data []byte, out any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(data, out))
}
