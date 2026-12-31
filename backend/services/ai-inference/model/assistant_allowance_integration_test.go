// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-ai-inference/internal/testpg"
)

func TestAssistantAllowancePG(t *testing.T) { checkAllowance(t, testpg.Open(t)) }

func TestAssistantRecordsPG(t *testing.T) { checkRecords(t, testpg.Open(t)) }

func TestAssistantOptInPG(t *testing.T) { checkOptIn(t, testpg.Open(t)) }
