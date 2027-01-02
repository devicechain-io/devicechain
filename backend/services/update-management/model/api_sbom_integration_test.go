// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-update-management/config"
	"github.com/stretchr/testify/require"
)

func TestPartsConcurrentReplacementsPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx := partsCaller(e.tenant)
	api := e.bareReplica()
	api.SBOMPreview = config.SBOMPreview{Enabled: true, Tenants: map[string]bool{e.tenant: true}}
	body := []byte(examplePartsJSON)
	first, err := api.BeginParts(ctx, "fw-2")
	require.NoError(t, err)
	id, err := first.AttachParts(ctx, "", body)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		replica := e.bareReplica()
		replica.SBOMPreview = api.SBOMPreview
		workers.Go(func() {
			<-start
			l, err := replica.BeginParts(ctx, "fw-2")
			if err == nil {
				_, err = l.AttachParts(ctx, id, body)
			}
			results <- err
		})
	}
	close(start)
	workers.Wait()
	left, right := <-results, <-results
	if left != nil {
		left, right = right, left
	}
	require.NoError(t, left)
	require.True(t, right == ErrImportBusy || right == ErrPartsConflict, "%v", right)
	var revisions []SBOMRevision
	require.NoError(t, api.RDB.DB(ctx).Find(&revisions).Error)
	require.Len(t, revisions, 2)

	sys := core.WithSystemContext(context.Background())
	plan, err := tenantpurge.Classify(sys, e.mgr.Database)
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = tenantpurge.Sweep(sys, e.mgr.Database, plan, e.tenant, now, nil)
	require.NoError(t, err)
	residue, err := tenantpurge.Residue(sys, e.mgr.Database, plan, e.tenant, now)
	require.NoError(t, err)
	require.Zero(t, residue.Rows)
}
