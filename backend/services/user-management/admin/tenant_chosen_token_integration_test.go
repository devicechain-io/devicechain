// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package admin

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// restrictedCreation creates as an enforcing build does, over the real schema
// and its token guard.
func restrictedCreation(t *testing.T, handoff iam.TenantCreationInitializer) *planeEnv {
	t.Helper()
	e := newPostgresPlaneEnv(t)
	table, err := e.s.iam.EnsurePlacement(t.Context(), partition.DefaultP)
	require.NoError(t, err)
	// cleanHandoff reports the one shard group at this generation.
	cleanPlacement = rdb.EvidencePlacement{Known: true, Generation: table.Generation}
	e.s.restrictCreation = true
	e.s.SetTenantCreationInitializer(handoff)
	return e
}

var cleanPlacement rdb.EvidencePlacement

func cleanHandoff(context.Context, string, uint) (rdb.EvidencePlacement, error) {
	return cleanPlacement, nil
}

func chosenTenant(token, name string) TenantInput {
	return TenantInput{Token: &token, Name: name, TierToken: "it-silver", Config: map[string]any{"region": "east", "size": 3.0}}
}

// creationState reads whether the handoff of a token's row is still owed.
func creationState(t *testing.T, e *planeEnv, token string) (rows int64, pending bool) {
	t.Helper()
	db := e.db.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Raw("SELECT count(*) FROM iam_tenants WHERE token = ?", token).Scan(&rows).Error)
	require.NoError(t, db.Raw("SELECT coalesce(bool_or(control_creation_pending), false) FROM iam_tenants WHERE token = ?", token).Scan(&pending).Error)
	return rows, pending
}

func TestPostgresChosenTokenCreates(t *testing.T) {
	calls := 0
	e := restrictedCreation(t, func(ctx context.Context, token string, id uint) (rdb.EvidencePlacement, error) {
		calls++
		return cleanHandoff(ctx, token, id)
	})
	created, err := e.s.CreateTenant(t.Context(), chosenTenant("chosen", "Chosen"))
	require.NoError(t, err)
	require.True(t, created.Enabled)
	require.Equal(t, 1, calls)

	// A lost answer is safe to repeat; different settings are another tenant.
	again, err := e.s.CreateTenant(t.Context(), chosenTenant("chosen", "Chosen"))
	require.NoError(t, err)
	require.Equal(t, created.ID, again.ID)
	require.Equal(t, 1, calls)
	for name, in := range map[string]TenantInput{
		"name": chosenTenant("chosen", "Other"),
		"config": func() TenantInput {
			in := chosenTenant("chosen", "Chosen")
			in.Config = nil
			return in
		}(),
		"consent": func() TenantInput {
			in := chosenTenant("chosen", "Chosen")
			in.AiExternalEnabled = new(true)
			return in
		}(),
	} {
		_, err = e.s.CreateTenant(t.Context(), in)
		require.True(t, conflict.Is(err), "%s: %v", name, err)
	}

	// A tenant from before restricted creation exists; nothing resumes it.
	_, err = e.s.CreateTenant(t.Context(), chosenTenant("globex", "Globex"))
	require.True(t, conflict.Is(err), "%v", err)
}

func TestPostgresChosenTokenOfADeletedTenant(t *testing.T) {
	e := restrictedCreation(t, func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		t.Error("a deleted tenant's token reached the handoff")
		return rdb.EvidencePlacement{}, errors.New("unexpected")
	})
	cutAcme(t, e.s)
	_, err := e.s.CreateTenant(t.Context(), chosenTenant("acme", "Acme"))
	require.ErrorIs(t, err, ErrTenantTokenReserved, "purging")

	completePurgeOf(t, e.s, "acme", 0)
	for _, token := range []string{"acme", "ACME"} {
		_, err = e.s.CreateTenant(t.Context(), chosenTenant(token, "Acme"))
		require.ErrorIs(t, err, ErrTenantTokenReserved, token)
		rows, _ := creationState(t, e, token)
		require.Zero(t, rows)
	}
}

func TestPostgresTwoCreatesOfOneChosenToken(t *testing.T) {
	for _, second := range []string{"Same", "Different"} {
		t.Run(second, func(t *testing.T) {
			e := restrictedCreation(t, cleanHandoff)
			start := make(chan struct{})
			var wg sync.WaitGroup
			var errs [2]error
			var made [2]*iam.Tenant
			for i, name := range []string{"Same", second} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					made[i], errs[i] = e.s.CreateTenant(ctx, chosenTenant("raced", name))
				}()
			}
			close(start)
			wg.Wait()
			rows, pending := creationState(t, e, "raced")
			require.EqualValues(t, 1, rows)
			require.False(t, pending)
			if second == "Same" {
				require.NoError(t, errs[0])
				require.NoError(t, errs[1])
				require.Equal(t, made[0].ID, made[1].ID)
				return
			}
			loser := 0
			if errs[0] == nil {
				loser = 1
			}
			require.NoError(t, errs[1-loser])
			require.True(t, conflict.Is(errs[loser]), "%v", errs[loser])
		})
	}
}

func TestPostgresChosenTokenRetryAfterALostHandoff(t *testing.T) {
	crashed := errors.New("stopped between the insert and the handoff")
	fail := true
	e := restrictedCreation(t, func(ctx context.Context, token string, id uint) (rdb.EvidencePlacement, error) {
		if fail {
			return rdb.EvidencePlacement{}, crashed
		}
		return cleanHandoff(ctx, token, id)
	})
	_, err := e.s.CreateTenant(t.Context(), chosenTenant("resumed", "Resumed"))
	require.ErrorIs(t, err, crashed)
	rows, pending := creationState(t, e, "resumed")
	require.EqualValues(t, 1, rows)
	require.True(t, pending)

	_, err = e.s.CreateTenant(t.Context(), chosenTenant("resumed", "Other"))
	require.True(t, conflict.Is(err), "%v", err)
	fail = false
	created, err := e.s.CreateTenant(t.Context(), chosenTenant("resumed", "Resumed"))
	require.NoError(t, err)
	require.True(t, created.Enabled)
	_, pending = creationState(t, e, "resumed")
	require.False(t, pending)
}
