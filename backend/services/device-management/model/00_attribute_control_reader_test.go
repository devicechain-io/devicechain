// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Panic before the evidence reader can spend its budget on a connection or
// query. The post-coverage hook is unreachable when control_claims times out.
type panickingAttributePool struct{ gorm.ConnPool }

func (panickingAttributePool) BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error) {
	panic("evidence reader panic")
}

func panicOnAttributeRead(t *testing.T, db *gorm.DB) {
	t.Helper()
	pool := db.Statement.ConnPool
	db.Statement.ConnPool = panickingAttributePool{pool}
	t.Cleanup(func() { db.Statement.ConnPool = pool })
}

func TestAttributeReaderPanicBeforeSlowClaimsQuery(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	_, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	id := controlDeviceID(t, api, ctx, "d-humid")
	tenant, _ := core.TenantFromContext(ctx)
	db := api.RDB.Database

	// Stall only the claims query until its deadline, independent of setup speed.
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:slow_claims", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.ModelType == reflect.TypeFor[ControlClaim]() {
			queries++
			ctx, cancel := context.WithTimeout(tx.Statement.Context, time.Millisecond)
			defer cancel()
			tx.Statement.Context = ctx
			<-ctx.Done()
		}
	}))
	read := func() error {
		return api.controlReadOnPlacement(ctx, api.RDB.EvidencePlacementOf(ctx), func(tx *gorm.DB) error {
			return api.readAttributeControlSnapshot(tx, tenant, id, &attributeControlSnapshot{})
		})
	}
	require.Equal(t, control.ReasonTimeout, attributeReadFailure(read))
	require.Equal(t, 1, queries)

	panicOnAttributeRead(t, db)
	require.Equal(t, control.ReasonReaderPanic, attributeReadFailure(read))
	require.Equal(t, 1, queries, "the panic must precede the slow query")
}
