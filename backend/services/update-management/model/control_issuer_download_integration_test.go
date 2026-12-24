// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"bytes"
	"context"
	"net/url"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
)

// DownloadIssuerFixture exposes the existing model rig to the real HTTP
// handler in the external test package.
type DownloadIssuerFixture struct {
	API       *Api
	URL       *url.URL
	Close     func()
	Join      func(context.Context) error
	OpenCount func() (int64, error)
}

func NewDownloadIssuerFixture(t *testing.T) DownloadIssuerFixture {
	t.Helper()
	e, api, s := assignmentIssuerPG(t)
	ctx, p := e.ctx(), issuerProof(e.tenant)
	v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	kp, err := secrets.NewInstanceKeyProvider(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	api.Secrets = secrets.NewStore(e.mgr.Database, kp)
	api.DownloadBaseURL = "https://updates.example.test"
	grant, err := api.GrantDownload(ctx, "dev-0", v.Assignment.Token)
	require.NoError(t, err)
	u, err := url.Parse(grant.URL)
	require.NoError(t, err)
	var g int64
	var reports []issuerIdle
	return DownloadIssuerFixture{api, u, func() {
		g, err = s.close(ctx, p, []issuerBoot{firstIssuer})
		require.NoError(t, err)
		reports = []issuerIdle{s.report(t, ctx, p, g, firstIssuer)}
	}, func(ctx context.Context) error {
		_, err := s.idle(core.WithTenant(ctx, e.tenant), p, g, reports)
		return err
	}, func() (int64, error) {
		var count int64
		err := s.db.DB(ctx).Model(&issuerWork{}).Count(&count).Error
		return count, err
	}}
}

func TestClaimsV20OTADeadDownloadPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx, p := e.ctx(), issuerProof(e.tenant)
	a, err := api.PrepareDownload(ctx)
	require.NoError(t, err)
	body, cancel := context.WithTimeout(ctx, IssuerDownloadWindow)
	defer cancel()
	_, err = a.Begin(body)
	require.NoError(t, err)
	// Lose the replica with its finish callback. A distinct store observes
	// the still-durable ticket with a shortened monotonic window.
	cancel()
	g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	reports := []issuerIdle{s.report(t, ctx, p, g, firstIssuer)}
	const window = 25 * time.Millisecond
	started := time.Now()
	_, err = s.joinAndRecordIdle(ctx, p, g, reports, window)
	require.NoError(t, err, "abandoned download must stop blocking quiescence")
	require.GreaterOrEqual(t, time.Since(started), window)
	require.Less(t, time.Since(started), window+2*time.Second)
	var f issuerFence
	require.NoError(t, s.db.DB(ctx).Where("tenant_id = ?", p.TenantId).Take(&f).Error)
	require.Equal(t, cj.OwnerQuiesced, f.State)
}

// Only a download's ticket may be reaped as dead: an uncertain non-download ticket beside it must
// survive and keep the tenant from reporting idle.
func TestClaimsV20OTADeadDownloadKeepsOtherWorkPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx, p := e.ctx(), issuerProof(e.tenant)
	other, err := s.begin(ctx, firstIssuer, issuerScope{TenantId: e.tenant})
	require.NoError(t, err)
	a, err := api.PrepareDownload(ctx)
	require.NoError(t, err)
	body, cancel := context.WithTimeout(ctx, IssuerDownloadWindow)
	defer cancel()
	_, err = a.Begin(body)
	require.NoError(t, err)
	cancel()
	g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	reports := []issuerIdle{s.report(t, ctx, p, g, firstIssuer)}
	_, err = s.joinAndRecordIdle(ctx, p, g, reports, 25*time.Millisecond)
	require.ErrorIs(t, err, errUpdateDeferred, "uncertain non-download work still blocks quiescence")
	var rows []issuerWork
	require.NoError(t, s.db.DB(ctx).Where("tenant_id = ?", p.TenantId).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, other.WorkID, rows[0].WorkID)
}

// A fenced download must run under a bounded context: one with no deadline, or one longer than the
// response window, is refused before a ticket exists, so no download can hold a tenant open for longer
// than the window.
func TestClaimsV20OTADownloadWindowIsBoundedPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	a, err := api.PrepareDownload(ctx)
	require.NoError(t, err)
	_, err = a.Begin(ctx)
	require.ErrorIs(t, err, errUpdateDeferred, "no deadline")
	long, cancel := context.WithTimeout(ctx, IssuerDownloadWindow+time.Minute)
	defer cancel()
	_, err = a.Begin(long)
	require.ErrorIs(t, err, errUpdateDeferred, "longer than the window")
	var open int64
	require.NoError(t, s.db.DB(ctx).Model(&issuerWork{}).Count(&open).Error)
	require.Zero(t, open, "a refused download takes no ticket")
	ok, stop := context.WithTimeout(ctx, IssuerDownloadWindow)
	defer stop()
	finish, err := a.Begin(ok)
	require.NoError(t, err)
	finish()
	require.NoError(t, s.db.DB(ctx).Model(&issuerWork{}).Count(&open).Error)
	require.Zero(t, open, "a finished download settles its ticket")
}
