// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type attributeDigestPostgresDialect struct{ gorm.Dialector }

func (attributeDigestPostgresDialect) Name() string { return "postgres" }

func TestDynamicGroupValueDigestDialect(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	const source = `attr["climate"] == "arid"`
	frag, args, table, err := api.lowerSelectorSource(ctx, "device", source)
	require.NoError(t, err)
	require.Equal(t, "devices", table)
	require.NotContains(t, frag, "md5(", "sqlite compares original values alone")
	require.Equal(t, []any{"acme", "device", "SHARED", "climate", "arid"}, args)

	// Lowering constructs SQL only. No Postgres statements are executed on SQLite.
	api.RDB.Database.Dialector = attributeDigestPostgresDialect{api.RDB.Database.Dialector}
	frag, args, table, err = api.lowerSelectorSource(ctx, "device", source)
	require.NoError(t, err)
	require.Equal(t, "devices", table)
	require.Contains(t, frag, "md5(ea.value)::uuid = md5(CAST(? AS text))::uuid AND ea.value = ?")
	require.Equal(t, []any{"acme", "device", "SHARED", "climate", "arid", "arid"}, args)
	require.Equal(t, strings.Count(frag, "?"), len(args))
}
