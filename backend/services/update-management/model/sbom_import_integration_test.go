// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-update-management/config"
	"github.com/stretchr/testify/require"
)

func TestFeedConcurrentReplicasPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx := auth.WithClaims(e.ctx(), &auth.Claims{Tenant: e.tenant, Username: "sample", TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}})
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []string{"left", "right"} {
		api := e.bareReplica()
		api.SBOMPreview = config.SBOMPreview{Enabled: true, Tenants: map[string]bool{e.tenant: true}}
		go func() {
			<-start
			_, err := api.BeginFeed(ctx, id)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrImportBusy)
}

func TestFeedFullSnapshotPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx := auth.WithClaims(e.ctx(), &auth.Claims{Tenant: e.tenant, Username: "sample", TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}})
	api := e.bareReplica()
	api.SBOMPreview = config.SBOMPreview{Enabled: true, Tenants: map[string]bool{e.tenant: true}}
	checkFullFeed(t, api, ctx)
}
