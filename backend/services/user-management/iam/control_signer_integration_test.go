// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam_test

import (
	"testing"

	"github.com/devicechain-io/dc-user-management/iam"
)

func TestClaimsV20CoordinatorUsesTheDurableSigner(t *testing.T) {
	s, mgr, in := iam.ClaimsPostgresForTest(t)
	checkDurableSigner(t, s, mgr, in)
}
