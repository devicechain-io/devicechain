// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"
	"time"
)

// The same checks on PostgreSQL, over the table the migration built: the page order there rests on
// the server's own row comparison.
func TestGateCrossingsOnPostgres(t *testing.T) {
	stats, _ := newPostgresRuleStatStore(t)
	checkGateCrossings(t, NewGateCrossingStore(stats.rdb), fmt.Sprintf("gc-%d", time.Now().UnixNano()))
}
