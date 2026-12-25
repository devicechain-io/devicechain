// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package controljournal

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// NewForLockTest lets the real writer stay blocked past the effect watchdog in an integration test.
func NewForLockTest(db *rdb.RdbManager, stage Stage, writeTimeout time.Duration) *Journal {
	return newJournal(nil, db, stage, nil, writeTimeout)
}
