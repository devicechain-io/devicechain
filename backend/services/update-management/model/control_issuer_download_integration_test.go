// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"bytes"
	"context"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// DownloadIssuerFixture exposes the existing model rig to the real HTTP
// handler in the external test package.
type DownloadIssuerFixture struct {
	API       *Api
	URL       *url.URL
	Tenant    string
	Close     func()
	Join      func(context.Context) error
	OpenCount func() (int64, error)
}

func NewDownloadIssuerFixture(t *testing.T) DownloadIssuerFixture {
	t.Helper()
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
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
	f := downloadRecoveryFixture(t, s, e.tenant, IssuerDownloadWindow+2*cj.OwnerClockSkew)
	f.API, f.URL = api, u
	return f
}

func RecoverKilledDownload(t *testing.T, tenant string) DownloadIssuerFixture {
	t.Helper()
	e := newPGRollouts(t, 1)
	return downloadRecoveryFixture(t, e.issuerReplica().issuers(), tenant, 600*time.Millisecond)
}

func downloadRecoveryFixture(t *testing.T, s issuerStore, tenant string, window time.Duration) DownloadIssuerFixture {
	ctx, p := tenantCtx(tenant), issuerProof(tenant)
	var g int64
	var reports []issuerIdle
	return DownloadIssuerFixture{Tenant: tenant, Close: func() {
		var err error
		g, err = s.close(ctx, p, []issuerBoot{firstIssuer})
		require.NoError(t, err)
		reports = []issuerIdle{s.report(t, ctx, p, g, firstIssuer)}
	}, Join: func(ctx context.Context) error {
		_, err := s.joinAndRecordIdle(core.WithTenant(ctx, tenant), p, g, reports, window)
		return err
	}, OpenCount: func() (int64, error) {
		var count int64
		err := s.db.DB(ctx).Model(&issuerWork{}).Count(&count).Error
		return count, err
	}}
}

func TestClaimsV20OTADeadDownloadPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx, p := e.ctx(), issuerProof(e.tenant)
	db := s.db.DB(ctx)
	var clock atomic.Int32
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("ota-issuer-clock-step", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SELECT clock_timestamp()" {
			switch clock.Load() {
			case 1:
				tx.Statement.SQL.WriteString(" + interval '1 hour'")
			case -1:
				tx.Statement.SQL.WriteString(" - interval '1 hour'")
			}
		}
	}))
	a, err := api.PrepareDownload(ctx)
	require.NoError(t, err)
	body, cancel := context.WithTimeout(ctx, IssuerDownloadWindow)
	defer cancel()
	_, err = a.Begin(body)
	require.NoError(t, err)
	cancel()
	scope, err := s.capture(ctx)
	require.NoError(t, err)
	work, err := s.begin(ctx, firstIssuer, scope)
	require.NoError(t, err)
	replacement := issuerBoot{firstIssuer.PodUID, "replacement"}
	require.NoError(t, s.register(t.Context(), replacement, firstIssuer.BootID))
	g, err := s.close(ctx, p, []issuerBoot{replacement})
	require.NoError(t, err)
	reports := []issuerIdle{s.report(t, ctx, p, g, replacement)}
	const window = 800 * time.Millisecond
	tickets := func() []issuerWork {
		var rows []issuerWork
		require.NoError(t, db.Find(&rows).Error)
		return rows
	}
	shortCall := func() error {
		probe, stop := context.WithTimeout(ctx, 120*time.Millisecond)
		defer stop()
		_, err := s.joinAndRecordIdle(probe, p, g, reports, window)
		return err
	}
	clock.Store(1)
	require.Error(t, shortCall())
	require.Len(t, tickets(), 2, "a forward database clock step must not clear work")
	// Let the original witness nearly mature, then replace the observing
	// process. The replacement still owes the full window.
	matured := time.Now()
	for time.Since(matured) < 500*time.Millisecond {
		require.Error(t, shortCall())
	}
	s.downloadWaits = &sync.Map{}
	restarted := time.Now()
	for time.Since(restarted) < 450*time.Millisecond {
		require.Error(t, shortCall())
		require.Len(t, tickets(), 2, "a new process cannot inherit elapsed time")
	}
	clock.Store(-1)
	for time.Since(restarted) < window+120*time.Millisecond {
		require.Error(t, shortCall())
	}
	require.Len(t, tickets(), 2, "a backward database clock step still blocks cleanup after the monotonic wait")
	clock.Store(0)
	// Expired reports must not undo the download deletion. The surviving
	// publish ticket still blocks idle for the retired boot.
	expired := reports[0].ObservedAt
	reports[0].ValidUntil = &expired
	require.ErrorIs(t, shortCall(), errUpdateDeferred)
	rows := tickets()
	require.Len(t, rows, 1)
	require.Equal(t, work.WorkID, rows[0].WorkID)
	require.Equal(t, firstIssuer.BootID, rows[0].BootID)
	wrong := work
	wrong.BootID = replacement.BootID
	require.ErrorIs(t, s.finish(ctx, wrong), errUpdateDeferred)
	require.Len(t, tickets(), 1, "the successor's identity alone is not completion evidence")
	require.NoError(t, s.finish(ctx, work), "the exact definitively completed ticket can still settle")
	reports[0] = s.report(t, ctx, p, g, replacement)
	require.NoError(t, shortCall())
	var f issuerFence
	require.NoError(t, db.Where("tenant_id = ?", p.TenantId).Take(&f).Error)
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
