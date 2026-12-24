// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// SignedInAs returns a manager on this service's own database whose every connection signs in
// as another login, for one job that must not run under the login the service serves requests
// with. The receiver is unchanged and holds no reference to the result, so nothing that holds
// the receiver can reach the login: give the result to the job alone.
//
// It carries the receiver's schema, search path and callback chain. It migrates nothing.
//
// It does not dial. A refused login fails the job on each attempt, and never the service's start:
// user-management is the sign-in path of the whole instance. The pool is one connection, closed
// after use, so an idle replica holds none of the login's small limit.
//
// It refuses an empty username or password, and never falls back to the receiver's login. Call
// ExecuteTerminate on the result to close it.
func (rdb *RdbManager) SignedInAs(username, password string) (*RdbManager, error) {
	if username == "" || password == "" {
		return nil, errors.New("the second database login has no username or no password")
	}
	pgconf, err := convertToPostgresConfig(rdb.InstanceConfig)
	if err != nil {
		return nil, err
	}
	pgconf.Username, pgconf.Password = username, password
	dsn, err := rdb.computePostgresPoolDsn(pgconf, "second")
	if err != nil {
		return nil, err
	}
	dialector, err := newPostgresDialector(postgres.Config{DSN: dsn})
	if err != nil {
		return nil, err
	}
	pg, ok := dialector.(*postgres.Dialector)
	if !ok {
		return nil, fmt.Errorf("opening a second database login on a %T", dialector)
	}
	pool, ok := pg.Conn.(*sql.DB)
	if !ok {
		return nil, fmt.Errorf("opening a second database login on a %T", pg.Conn)
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(-1)

	// A context gives the session a Statement of its own; without one, setting the pool below
	// would swap it under every user of the receiver.
	db := rdb.Database.Session(&gorm.Session{NewDB: true, Context: context.Background()})
	db.Config.ConnPool = pool
	db.Statement.ConnPool = pool
	return &RdbManager{Microservice: rdb.Microservice, Database: db}, nil
}
