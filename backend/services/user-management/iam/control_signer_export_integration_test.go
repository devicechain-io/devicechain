// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func ClaimsPostgresForTest(t *testing.T) (*Store, *rdb.RdbManager, ControlRequest) {
	t.Helper()
	s, _, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), partition.DefaultP)
	require.NoError(t, err)
	return s, s.db, requested(key.tenant)
}
