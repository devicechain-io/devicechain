// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model_test

import (
	"testing"

	"github.com/devicechain-io/dc-command-delivery/model"
)

func TestClaimsV20CDHTTPPullGraphQLPostgres(t *testing.T) {
	for _, name := range []string{"claim", "reclaim"} {
		t.Run(name, func(t *testing.T) {
			api, ctx, closeRoute := model.PullRacePostgres(t, name == "reclaim")
			pullAfterSelection(t, api, ctx, closeRoute)
		})
	}
}

func TestClaimsV20CDHTTPPullReopenGraphQLPostgres(t *testing.T) {
	for _, name := range []string{"claim", "reclaim"} {
		t.Run(name, func(t *testing.T) {
			api, ctx, closeAndReopen := model.PullRaceReopenPostgres(t, name == "reclaim")
			pullAfterSelection(t, api, ctx, closeAndReopen)
		})
	}
}
