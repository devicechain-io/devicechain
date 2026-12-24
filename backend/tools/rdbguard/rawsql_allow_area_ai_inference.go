// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowAiInference = rawAreaAllowList{
	sql: []siteEntry{
		{
			Path: "backend/services/ai-inference/internal/testpg/postgres.go", Func: "Open", Count: 2,
			Why: "integration-test helper only (build tag integration): CREATE SCHEMA and its cleanup's DROP SCHEMA " +
				"... CASCADE for a throwaway schema whose name is ai_resolution_ plus a nanosecond timestamp, formatted " +
				"in because a schema name cannot be bound and must be unique per run. DDL on that test schema " +
				"alone; touches no row",
		},
	},
}
