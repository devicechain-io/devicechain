// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"testing"

	"github.com/devicechain-io/dc-ai-inference/internal/testpg"
)

func TestInferenceReceiptRollingUpgradePG(t *testing.T) {
	checkReceiptRollout(t, testpg.Open(t))
}
