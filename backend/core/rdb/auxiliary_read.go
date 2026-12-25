// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// AuxiliaryConnectLimit is the longest a read waits for an auxiliary connection when
// its caller is not sharing that wait with anyone.
const AuxiliaryConnectLimit = 5 * time.Second

// ReadOnConnection takes a connection first and starts budget only then, so that the budget
// covers the read and not connecting and authenticating. Getting the connection has a limit of
// its own, connect; neither ever extends ctx's deadline. read must use the handle it is given.
func ReadOnConnection(ctx context.Context, db *gorm.DB, connect, budget time.Duration, read func(*gorm.DB) error) error {
	connectCtx, cancel := context.WithTimeout(ctx, connect)
	defer cancel()
	return db.WithContext(connectCtx).Connection(func(conn *gorm.DB) error {
		readCtx, done := context.WithTimeout(ctx, budget)
		defer done()
		return read(conn.WithContext(readCtx))
	})
}

// ConnectInBackground opens a first connection without making the caller wait. A failure is
// only logged: the read that needs the database connects for itself.
func ConnectInBackground(db *gorm.DB) {
	pool, err := db.DB()
	if err != nil {
		log.Warn().Err(err).Msg("Connecting a read pool at startup")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), AuxiliaryConnectLimit)
		defer cancel()
		if err := pool.PingContext(ctx); err != nil {
			log.Warn().Err(err).Msg("Connecting a read pool at startup")
		}
	}()
}
