// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"database/sql"
	"errors"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// OpenAuxiliaryPostgres opens a lazy, separately capped pool against the same
// PostgreSQL database and role. Auxiliary workers own its lifecycle.
func OpenAuxiliaryPostgres(base *gorm.DB, connections int) (*gorm.DB, *sql.DB, error) {
	dialect, ok := base.Dialector.(*postgres.Dialector)
	if !ok || dialect.DSN == "" || connections < 1 {
		return nil, nil, errors.New("auxiliary pool requires a PostgreSQL DSN and a positive connection limit")
	}
	aux, err := newPostgresDialector(postgres.Config{DSN: dialect.DSN})
	if err != nil {
		return nil, nil, err
	}
	pool := aux.(*postgres.Dialector).Conn.(*sql.DB)
	pool.SetMaxOpenConns(connections)
	pool.SetMaxIdleConns(connections)
	pool.SetConnMaxLifetime(time.Hour)
	db, err := gorm.Open(aux, &gorm.Config{DisableAutomaticPing: true,
		Logger: base.Logger, NamingStrategy: base.NamingStrategy})
	if err == nil {
		err = RegisterTenantScoping(db)
	}
	if err != nil {
		_ = pool.Close()
		return nil, nil, err
	}
	return db, pool, nil
}
