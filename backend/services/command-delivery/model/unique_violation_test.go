// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCampaignAndProposalUniqueViolation(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	require.NoError(t, db.Exec("CREATE TABLE tokens (token TEXT UNIQUE)").Error)
	insert := func() error { return db.Exec("INSERT INTO tokens VALUES ('same')").Error }
	require.NoError(t, insert())
	duplicate := insert()
	require.Error(t, duplicate)
	for _, err := range []error{duplicate, &pgconn.PgError{Code: "23505"}, gorm.ErrDuplicatedKey} {
		require.True(t, isUniqueViolation(fmt.Errorf("insert: %w", err)))
	}
	for _, err := range []error{nil, &pgconn.PgError{Code: "23503"}, errors.New("UNIQUE constraint failed: tokens.token")} {
		require.False(t, isUniqueViolation(err))
	}
}
