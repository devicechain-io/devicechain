// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestDiagnosticLastPlacePostgres(t *testing.T) {
	for _, boundary := range []string{"device", "tenant", "day", "files", "bytes"} {
		t.Run(boundary, func(t *testing.T) {
			f := newPgFixture(t)
			db := f.mgr.DB(f.ctx)
			dev := func(token string) uint {
				d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt-a"})
				require.NoError(t, err)
				return d.ID
			}
			x, y := dev("left"), dev("right")
			q := DiagnosticQuota{}
			switch boundary {
			case "device", "day":
				y = x
			case "files":
				q.ChargedFiles = 99
			case "bytes":
				q.ChargedBytes = diagnosticCapacity - 38
			}
			require.NoError(t, db.Create(&q).Error)
			offer := func(id uint, key string, accept bool) error {
				r, a := diagnosticInput(id, key)
				a.TenantId = f.tenant
				peer := f.mgr.DB(f.ctx)
				if err := reserveDiagnostic(peer, r, a); err != nil {
					return err
				}
				if accept {
					return finishDiagnostic(peer, a, confirmDiagnostic)
				}
				return nil
			}
			if boundary == "tenant" {
				require.NoError(t, offer(dev("third"), "held", false))
			}
			if boundary == "day" {
				require.NoError(t, offer(x, "one", true))
				require.NoError(t, offer(x, "two", true))
			}
			sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
			done := make(chan error, 1)
			// For the rolling day, park the third acceptance. Once it
			// commits, the loser sees no active lease masking the daily cap.
			cb, event, table := db.Callback().Create(), "gorm:create", "diagnostic_attempts"
			if boundary == "day" {
				cb, event, table = db.Callback().Update(), "gorm:update", "diagnostic_requests"
			}
			started := false
			require.NoError(t, cb.After(event).Register("test:diagnostic", func(tx *gorm.DB) {
				if tx.Statement.Table == table && !started {
					started = true
					pid := backendPID(t, tx)
					go func() { done <- offer(y, "second", false) }()
					waitForRowWaiter(t, sys, done, "replica", pid, "%diagnostic_quotas%")
				}
			}))
			t.Cleanup(func() { _ = cb.Remove("test:diagnostic") })
			require.NoError(t, offer(x, "first", boundary == "day"))
			require.True(t, started)
			require.ErrorIs(t, <-done, ErrDiagnosticLimit)
		})
	}
}

func TestDiagnosticPurgeDuringReservationPostgres(t *testing.T) {
	f := newPgFixture(t)
	db := f.mgr.DB(f.ctx)
	d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "sample", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	sys := core.WithSystemContext(f.ctx)
	plan, err := tenantpurge.Classify(sys, f.mgr.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	cb := db.Callback().Create()
	done := make(chan error, 1)
	require.NoError(t, cb.After("gorm:create").Register("test:diagnostic-purge", func(tx *gorm.DB) {
		if tx.Statement.Table == "diagnostic_attempts" {
			pid := backendPID(t, tx)
			go func() {
				_, err := tenantpurge.Sweep(sys, f.mgr.Database, plan, f.tenant, time.Now(), nil)
				done <- err
			}()
			waitForRowWaiter(t, f.mgr.Database.WithContext(sys), done, "purge", pid, "%diagnostic_quotas%")
		}
	}))
	t.Cleanup(func() { _ = cb.Remove("test:diagnostic-purge") })
	r, a := diagnosticInput(d.ID, "purge")
	a.TenantId = f.tenant
	require.NoError(t, db.Create(&DiagnosticQuota{}).Error)
	require.NoError(t, reserveDiagnostic(db, r, a))
	require.NoError(t, <-done)
	require.Zero(t, f.count(&DiagnosticQuota{}))
	require.Zero(t, f.count(&DiagnosticAttempt{}))
	require.Zero(t, f.count(&DiagnosticRequest{}))
}

func TestDiagnosticClockAfterLockPostgres(t *testing.T) {
	f := newPgFixture(t)
	d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "clock", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	db := f.mgr.DB(f.ctx)
	r, a := diagnosticInput(d.ID, "clock")
	a.TenantId = f.tenant
	// A fast process would refuse even the offer.
	skew := db.Session(&gorm.Session{NowFunc: func() time.Time { return r.ExpiresAt }})
	require.NoError(t, reserveDiagnostic(skew, r, a))
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var q DiagnosticQuota
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&q).Error)
	done := make(chan error, 1)
	go func() { done <- finishDiagnostic(db, a, confirmDiagnostic) }()
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	waitForRowWaiter(t, sys, done, "confirm", backendPID(t, tx), "%diagnostic_quotas%")
	// Set the deadline inside the wait, after the contender began.
	require.NoError(t, tx.Model(&a).Update("lease_until", rdb.WallNowExpr(tx, tx.NowFunc)).Error)
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-done, ErrDiagnosticStale)
}

func TestDiagnosticPutExcludesDeletionPostgres(t *testing.T) {
	f := newPgFixture(t)
	write := func(*gorm.DB) error {
		err := f.api.WithDiagnosticObject(f.ctx, f.tenant, func(*gorm.DB) error {
			t.Fatal("deletion overtook a pending Put")
			return nil
		})
		require.ErrorIs(t, err, core.ErrPassSkipped)
		return nil
	}
	require.NoError(t, f.api.WithDiagnosticObject(f.ctx, f.tenant, write))
	require.NoError(t, f.api.WithDiagnosticObject(f.ctx, f.tenant, func(*gorm.DB) error { return nil }))
}

func TestCrashOfferRacePostgres(t *testing.T) {
	f := newPgFixture(t)
	api, db := f.api, f.mgr.DB(f.ctx)
	api.DiagnosticsPreview.CrashFiles = true
	d, err := api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "sample", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	seedCredential(t, api, f.ctx, d.Token, "fixture-credential", "fixture-access-example", true, nil)
	require.NoError(t, db.Create(&DiagnosticConsent{Enabled: true}).Error)
	require.NoError(t, db.Create(&DiagnosticConsent{DeviceID: d.ID, Enabled: true}).Error)
	send := func(key string) error {
		_, err := sendCrashOffer(api, f.ctx, f.tenant, d.Token, CrashOffer{key, "crash", 42, strings.Repeat("a", 64)})
		return err
	}
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	done := make(chan error, 1)
	cb := db.Callback().Create()
	require.NoError(t, cb.After("gorm:create").Register("test:offer", func(tx *gorm.DB) {
		if tx.Statement.Table == "diagnostic_attempts" {
			pid := backendPID(t, tx)
			go func() { done <- send("second") }()
			waitForRowWaiter(t, sys, done, "replica", pid, "%diagnostic_quotas%")
		}
	}))
	t.Cleanup(func() { _ = cb.Remove("test:offer") })
	require.NoError(t, send("first"))
	require.ErrorIs(t, <-done, ErrDiagnosticLimit)
	require.EqualValues(t, 1, f.count(&DiagnosticAttempt{}))
}
