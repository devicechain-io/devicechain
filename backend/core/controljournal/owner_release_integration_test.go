// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package controljournal

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// One guard inspection serves many tenants for a moment. A failed one serves nobody,
// and neither the spacing of a full read nor another tenant's refusal delays a renewal.
func TestCheckReleaseSharesOnlyACleanInspection(t *testing.T) {
	db, _ := journalPostgres(t)
	j := &Journal{db: &rdb.RdbManager{Database: db}}
	inspected := 0
	var damage error
	inspect := func(*gorm.DB) error { inspected++; return damage }
	clear := func(tx *gorm.DB, now time.Time, out *ReadinessEvidence) error {
		var readOnly, statement string
		require.NoError(t, tx.Raw("SHOW transaction_read_only").Row().Scan(&readOnly))
		require.NoError(t, tx.Raw("SHOW statement_timeout").Row().Scan(&statement))
		require.Equal(t, "on 450ms", readOnly+" "+statement)
		require.WithinDuration(t, time.Now(), now, time.Minute)
		for _, route := range ownerRoutes[CommandDelivery] {
			out.Routes = append(out.Routes, RouteEvidence{Route: route, Excluded: true})
		}
		return nil
	}
	check := func(tenant string, routes func(*gorm.DB, time.Time, *ReadinessEvidence) error) error {
		return j.CheckRelease(core.WithTenant(t.Context(), tenant), CommandDelivery, nil, inspect, routes)
	}
	damage = errors.New("damaged")
	for range 2 {
		require.ErrorContains(t, check("acme", clear), "guard INCORRECT")
	}
	require.Equal(t, 2, inspected, "a damaged guard was remembered as clean")
	damage = nil
	for range 5 {
		require.NoError(t, check("acme", clear))
		require.NoError(t, check("other", clear))
		err := check("open", func(*gorm.DB, time.Time, *ReadinessEvidence) error { return nil })
		require.ErrorIs(t, err, ErrOwnerProof)
		require.ErrorContains(t, err, "not excluded: CONFIRM_COMMAND_DISPATCH LORAWAN LWM2M MARK_COMMAND_SENT SPARKPLUG")
		failed := check("acme", func(tx *gorm.DB, _ time.Time, _ *ReadinessEvidence) error { return tx.Exec("SELECT 1/0").Error })
		require.ErrorIs(t, failed, ErrStoreUnavailable)
		require.NotErrorIs(t, failed, ErrOwnerProof)
	}
	require.Equal(t, 3, inspected)
	damage = errors.New("damaged")
	require.Eventually(t, func() bool { return check("acme", clear) != nil }, 5*time.Second, 50*time.Millisecond, "a clean inspection outlived its second")

	require.ErrorIs(t, j.CheckRelease(t.Context(), CommandDelivery, nil, inspect, clear), core.ErrNoTenant)
	require.ErrorIs(t, j.CheckRelease(core.WithSystemContext(t.Context()), CommandDelivery, nil, inspect, clear), core.ErrNoTenant)
}
