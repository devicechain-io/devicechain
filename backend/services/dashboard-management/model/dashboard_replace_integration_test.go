// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A delete must wait for a publisher that already holds the dashboard's row lock, then sweep
// the version that publisher inserted; and a published read after the token is reused must
// serve the replacement's own snapshot.
func TestPostgresDeleteWaitsForPublisherAndReplacementReadsOwnSnapshot(t *testing.T) {
	api := pgApi(t)
	ctx := core.WithTenant(context.Background(), "replace-lock")
	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: defA})
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "t", nil)
	require.NoError(t, err)
	var old Dashboard
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "d").First(&old).Error)

	// Session 1: a publisher mid-transaction, holding the parent lock.
	locked := make(chan struct{})
	release := make(chan struct{})
	pubDone := make(chan error, 1)
	go func() {
		pubDone <- api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			l, err := lockDashboard(tx, "d")
			if err != nil {
				return err
			}
			close(locked)
			<-release
			return tx.Create(&DashboardVersion{DashboardID: l.ID, Version: 2, Definition: l.Definition, PublishedBy: "t"}).Error
		})
	}()
	<-locked

	// Session 2: the delete must block on the lock.
	delDone := make(chan error, 1)
	go func() {
		_, err := api.DeleteDashboard(ctx, "d")
		delDone <- err
	}()
	select {
	case err := <-delDone:
		t.Fatalf("delete finished while a publisher held the dashboard lock: %v", err)
	case <-time.After(750 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-pubDone)
	require.NoError(t, <-delDone)

	var orphans int64
	require.NoError(t, api.RDB.DB(ctx).Model(&DashboardVersion{}).Where("dashboard_id = ?", old.ID).Count(&orphans).Error)
	require.Zero(t, orphans, "the delete left a version the publisher inserted before it")

	// Replacement reusing the token and version number.
	_, err = api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: defB})
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "t", nil)
	require.NoError(t, err)
	_, v, err := api.PublishedDashboard(ctx, "d")
	require.NoError(t, err)
	require.JSONEq(t, defB, string(v.Definition))
}
