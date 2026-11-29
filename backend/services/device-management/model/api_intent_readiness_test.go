// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The readiness answer is true only when all four facts hold, false as soon as one is known not
// to, and no answer when a fact that still matters could not be read. A fact a "no" has already
// decided is never asked for.
func TestIntentReadinessDecision(t *testing.T) {
	readErr := errors.New("read failed")
	for _, tc := range []struct {
		name        string
		executable  bool
		states      []string
		statesErr   error
		defaults    int64
		defaultsErr error
		orphans     bool
		orphanErr   error
		want        *bool
		wantErr     bool
		askStates   bool
		askDefaults bool
		askOrphans  bool
	}{
		{name: "everything holds", executable: true, states: []string{"A"}, want: ptrBool(true), askStates: true, askDefaults: true, askOrphans: true},
		{name: "kind not executable", executable: false, states: []string{"A"}, want: ptrBool(false)},
		{name: "guard not installed", executable: true, states: nil, want: ptrBool(false), askStates: true},
		{name: "guard disabled", executable: true, states: []string{"D"}, want: ptrBool(false), askStates: true},
		{name: "guard enabled only on origin", executable: true, states: []string{"O"}, want: ptrBool(false), askStates: true},
		{name: "a marker default is set", executable: true, states: []string{"A"}, defaults: 1, want: ptrBool(false), askStates: true, askDefaults: true},
		{name: "orphans remain", executable: true, states: []string{"A"}, orphans: true, want: ptrBool(false), askStates: true, askDefaults: true, askOrphans: true},
		{name: "catalog unreadable", executable: true, statesErr: readErr, wantErr: true, askStates: true},
		{name: "marker defaults unreadable", executable: true, states: []string{"A"}, defaultsErr: readErr, wantErr: true, askStates: true, askDefaults: true},
		{name: "orphan probe failed", executable: true, states: []string{"A"}, orphanErr: readErr, wantErr: true, askStates: true, askDefaults: true, askOrphans: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var askedStates, askedDefaults, askedOrphans bool
			got, err := intentBulkChangeReadinessFrom(tc.executable,
				func() ([]string, error) { askedStates = true; return tc.states, tc.statesErr },
				func() (int64, error) { askedDefaults = true; return tc.defaults, tc.defaultsErr },
				func() (bool, error) { askedOrphans = true; return tc.orphans, tc.orphanErr })
			if tc.wantErr {
				require.Error(t, err)
				require.Nil(t, got, "a fact that could not be read is no answer")
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			}
			require.Equal(t, tc.askStates, askedStates, "catalog read")
			require.Equal(t, tc.askDefaults, askedDefaults, "marker defaults read")
			require.Equal(t, tc.askOrphans, askedOrphans, "orphan probe")
		})
	}
}

func ptrBool(b bool) *bool { return &b }

// enforcedForTest stands in for the catalog reads on SQLite, which has no catalog, and restores
// them: the trigger states given, and no marker default.
func enforcedForTest(t *testing.T, states []string, err error) {
	t.Helper()
	prevStates, prevDefaults := intentReadinessEnforcementStates, intentReadinessProtocolDefaults
	intentReadinessEnforcementStates = func(*gorm.DB) ([]string, error) { return states, err }
	intentReadinessProtocolDefaults = func(*gorm.DB) (int64, error) { return 0, nil }
	t.Cleanup(func() {
		intentReadinessEnforcementStates, intentReadinessProtocolDefaults = prevStates, prevDefaults
	})
}

// The orphan probe is the caller's tenant's: an orphan in one tenant makes that tenant not ready
// and leaves every other tenant ready.
func TestIntentReadinessIsTheCallersTenant(t *testing.T) {
	require.True(t, ledger.Executable(FleetKindConfigSet), "this build executes config.set")
	api, acme := configTestApi(t)
	enforcedForTest(t, []string{"A"}, nil)
	other := core.WithTenant(context.Background(), "globex")

	for name, ctx := range map[string]context.Context{"acme": acme, "globex": other} {
		got, err := api.IntentBulkChangeReadiness(ctx)
		require.NoError(t, err, name)
		require.Equal(t, ptrBool(true), got, "%s with no orphans", name)
	}

	// An orphaned generation head in globex alone: its device does not exist.
	head := AttributeGeneration{DeviceId: 999999, Scope: "SHARED", AttrKey: "head-only", Generation: 1}
	require.NoError(t, api.RDB.DB(other).Create(&head).Error)
	got, err := api.IntentBulkChangeReadiness(other)
	require.NoError(t, err)
	require.Equal(t, ptrBool(false), got, "globex holds an orphan")
	got, err = api.IntentBulkChangeReadiness(acme)
	require.NoError(t, err)
	require.Equal(t, ptrBool(true), got, "acme is not answered by globex's orphan")

	// An orphaned attribute row in acme too.
	row := EntityAttribute{EntityType: "device", EntityId: 888888, Scope: "SHARED", AttrKey: "orphan", ValueType: "STRING"}
	require.NoError(t, api.RDB.DB(acme).Create(&row).Error)
	got, err = api.IntentBulkChangeReadiness(acme)
	require.NoError(t, err)
	require.Equal(t, ptrBool(false), got, "acme holds an orphan")
}

// A guard that is not enforced answers false whatever the tenant holds; a catalog that cannot be
// read answers nothing rather than either.
func TestIntentReadinessReadsTheGuard(t *testing.T) {
	api, ctx := configTestApi(t)
	enforcedForTest(t, []string{"D"}, nil)
	got, err := api.IntentBulkChangeReadiness(ctx)
	require.NoError(t, err)
	require.Equal(t, ptrBool(false), got, "a disabled guard")

	enforcedForTest(t, nil, errors.New("permission denied for pg_trigger"))
	got, err = api.IntentBulkChangeReadiness(ctx)
	require.NoError(t, err)
	require.Nil(t, got, "an unreadable catalog is no answer")
}

// The real catalog read, on a database with no catalog, is no answer: never true.
func TestIntentReadinessWithoutACatalogIsNoAnswer(t *testing.T) {
	api, ctx := configTestApi(t)
	got, err := api.IntentBulkChangeReadiness(ctx)
	require.NoError(t, err)
	require.Nil(t, got)
}

// An Api without the seam refuses rather than answers, and a tenantless call is refused by the
// tenant callback, not answered for every tenant.
func TestIntentReadinessRefusals(t *testing.T) {
	api, ctx := configTestApi(t)
	enforcedForTest(t, []string{"A"}, nil)
	unwired := &Api{RDB: api.RDB}
	got, err := unwired.IntentBulkChangeReadiness(ctx)
	require.Error(t, err)
	require.Nil(t, got)

	got, err = api.IntentBulkChangeReadiness(context.Background())
	require.NoError(t, err, "the tenant callback's refusal is a read failure: no answer")
	require.Nil(t, got, "a call with no tenant is never answered")
}
