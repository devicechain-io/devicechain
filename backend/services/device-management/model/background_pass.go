// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"

	"gorm.io/gorm"
)

type passSessionKey struct{ api *Api }

// The same Api also serves requests and owns the sweep cursors. Bind only
// the serial pass, never replace its manager or copy its locks. Callbacks
// must finish before returning and keep their existing transaction boundaries.
func (api *Api) runSingletonPass(ctx context.Context, name string, pass func(context.Context) error) error {
	if api.RDB.Database.Dialector.Name() != "postgres" {
		return pass(ctx)
	}
	return api.RDB.SingletonPassSession(ctx, name, func(db *gorm.DB) error {
		return pass(context.WithValue(ctx, passSessionKey{api}, db))
	})
}

// passDB is also used by the unlocked entry points. Resolve routing first:
// a shard, refused route or read snapshot must never become a home query.
// Rebind the session to the current authority on every call, especially
// when switching from system discovery to a tenant.
func (api *Api) passDB(ctx context.Context) *gorm.DB {
	db := api.RDB.DB(ctx)
	if session, ok := ctx.Value(passSessionKey{api}).(*gorm.DB); ok &&
		db.Error == nil && db.Statement.ConnPool == api.RDB.Database.Statement.ConnPool {
		return session.WithContext(ctx)
	}
	return db
}
