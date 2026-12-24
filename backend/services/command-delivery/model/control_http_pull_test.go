// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

func AfterPullSelection(api *Api, f func()) { api.afterPullSelection = f }

func PullRaceFixture(t *testing.T, reclaim bool) (*Api, context.Context, func() error) {
	api, ctx, db, _ := historyFixture(t, true)
	enqueueFor(t, api, ctx, "pull", "pump")
	if reclaim {
		got, err := api.PullCommands(ctx, "pump", 1)
		require.NoError(t, err)
		require.Len(t, got, 1)
		ageSent(t, api, ctx, "pull", 2*PullAckWait)
	}
	return api, ctx, func() error {
		return routeRecords(db, RouteHTTPPull).Create(&CommandRouteExclusion{
			TenantId: "acme", Route: RouteHTTPPull, State: RouteClosing, Generation: 1, ClosingAt: time.Now(),
		}).Error
	}
}

// These are the legacy statements with the tenant fence installed.
// A backlog scan adds only the high-water mark. Exercise the same shared
// loop as the reserved path, including a win on each pass.
func TestHTTPPullDormantQueries(t *testing.T) {
	for _, scan := range []bool{false, true} {
		api, ctx, db, _ := historyFixture(t, true)
		ctx = WithPullUnit(ctx, unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 17})
		enableRouteExclusion(t, false)
		enqueueFor(t, api, ctx, "item", "pump")
		var queries []string
		api.RDB.Database.Logger = sqlRecorder{captured: &queries}
		_, err := api.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "test")
		require.ErrorIs(t, err, ErrCommandRouteClosureUnavailable)
		_, err = api.SettleCommandRoute(ctx, RouteHTTPPull)
		require.ErrorIs(t, err, ErrCommandRouteClosureUnavailable)
		_, err = api.ReopenCommandRoute(ctx, RouteHTTPPull, "ops", "test")
		require.ErrorIs(t, err, ErrCommandRouteClosureUnavailable)
		require.Empty(t, queries)
		for attempt := 1; attempt <= 2; attempt++ {
			queries = nil
			rows, err := api.pullCommands(ctx, "pump", 1, scan, func(ctx context.Context, c *Command) (*Command, error) {
				return api.claimForPull(ctx, c, "pump")
			})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, attempt, rows[0].Attempt)
			want := 8
			if scan {
				want++
			}
			require.Len(t, queries, want)
			for _, q := range queries {
				require.NotContains(t, q, "control_http_pull_exclusions")
			}
			ageSent(t, api, ctx, "item", 2*PullAckWait)
		}
		var count int64
		require.NoError(t, routeRecords(db, RouteHTTPPull).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestHTTPPullReadinessNeverExcludesTheRoute(t *testing.T) {
	api, ctx, db, key := historyFixture(t, true)
	evidence := func() controljournal.RouteEvidence {
		t.Helper()
		out := controljournal.ReadinessEvidence{Tenant: "acme"}
		require.NoError(t, commandRouteEvidence(db, &out, key))
		for _, e := range out.Routes {
			if e.Route == RouteHTTPPull {
				require.False(t, e.Excluded)
				return e
			}
		}
		t.Fatal("missing HTTP_PULL")
		return controljournal.RouteEvidence{}
	}
	require.Equal(t, RouteOpen, evidence().Subject)
	enqueueFor(t, api, ctx, "item", "pump")
	for range 2 {
		rows, err := api.PullCommands(ctx, "pump", 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		ageSent(t, api, ctx, "item", 2*PullAckWait)
	}
	now := time.Now()
	row := CommandRouteExclusion{TenantId: "acme", Route: RouteHTTPPull, Generation: 1, State: RouteClosing, ClosingAt: now}
	require.NoError(t, routeRecords(db, RouteHTTPPull).Create(&row).Error)
	require.Equal(t, "CLOSING (2 outstanding attempts)", evidence().Subject)
	_, err := api.RecordPulledResponse(ctx, "item", "pump", true, nil, nil)
	require.NoError(t, err)
	require.Equal(t, "CLOSING (0 outstanding attempts)", evidence().Subject)
	row.State, row.ClosedAt = RouteClosed, &now
	row.EvidenceDigest, err = row.closureDigest()
	require.NoError(t, err)
	require.NoError(t, routeRecords(db, RouteHTTPPull).Where("tenant_id = ?", "acme").Updates(&row).Error)
	require.Equal(t, RouteClosed, evidence().Subject)
	key.epoch++
	require.Equal(t, "UNKNOWN", evidence().Subject)
	key.epoch--
	require.NoError(t, routeRecords(db, RouteHTTPPull).Where("tenant_id = ?", "acme").Update("evidence_digest", []byte("broken")).Error)
	require.Equal(t, "UNKNOWN", evidence().Subject)
}

func TestHTTPPullClosedBeforeSelection(t *testing.T) {
	api, ctx, closeRoute := PullRaceFixture(t, false)
	require.NoError(t, closeRoute())
	api.afterPullSelection = func() { t.Error("selected a page on a closed route") }
	_, err := api.PullCommands(ctx, "pump", 1)
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
}

func TestHTTPPullTokenReuseAfterSelection(t *testing.T) {
	api, ctx, _ := PullRaceFixture(t, false)
	db := api.RDB.DB(ctx)
	now := time.Now().Add(-time.Minute)
	api.afterPullSelection = func() {
		require.NoError(t, db.Create(&rdb.PurgedTenant{Token: "acme", Epoch: now, PlantedAt: now, CompletedAt: &now}).Error)
	}
	rows, err := api.PullCommands(ctx, "pump", 1)
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
	require.Empty(t, rows)
	require.Equal(t, CommandQueued.String(), commandRow(t, api, ctx, "pull").Status)
}

// The draft holder also uses the shared paging loop. Its fake reservation
// reads the command and exercises the real claim on the same connection.
func TestHTTPPullDormantReservedQueries(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "one", nil, nil)
	var queries []string
	api.RDB.Database.Logger = sqlRecorder{captured: &queries}
	for attempt := 1; attempt <= 2; attempt++ {
		queries = nil
		w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
		started, err := api.serveReservedPull(ctx, w, "d", 1, client)
		require.NoError(t, err)
		require.True(t, started)
		require.Len(t, queries, 7)
		for _, q := range queries {
			require.NotContains(t, q, "control_http_pull_exclusions")
		}
		require.Len(t, fake.requests, attempt)
		require.Len(t, fake.beginCalls, attempt)
		require.Len(t, fake.settled, attempt)
		ageSent(t, api, ctx, "one", 2*PullAckWait)
	}
}

func TestHTTPPullDormantPartialAnswer(t *testing.T) {
	api, ctx := pullApi(t)
	enqueuePull(t, api, ctx, "first", nil, nil)
	enqueuePull(t, api, ctx, "second", nil, nil)
	rows, err := api.pullCommands(ctx, "d", 2, false, func(ctx context.Context, c *Command) (*Command, error) {
		if c.Token == "second" {
			return nil, ErrCommandRouteBusy
		}
		return api.claimForPull(ctx, c, "d")
	})
	require.ErrorIs(t, err, ErrCommandRouteBusy)
	require.Empty(t, rows)
	assertStatus(t, api, ctx, "first", CommandSent)
	assertStatus(t, api, ctx, "second", CommandQueued)
}

// Close then reopen between selection and claim: the generation moved even
// though the route is open again, so the claim is refused, nothing changes,
// and the same pull with no change in between wins (the control).
func TestHTTPPullReopenedAfterSelection(t *testing.T) {
	for _, reclaim := range []bool{false, true} {
		name := "claim"
		if reclaim {
			name = "reclaim"
		}
		t.Run(name, func(t *testing.T) {
			api, ctx, _ := PullRaceFixture(t, reclaim)
			rows, err := api.PullCommands(ctx, "pump", 1)
			require.NoError(t, err, "control: nothing changed between selection and claim")
			require.Len(t, rows, 1)

			api, ctx, closeRoute := PullRaceFixture(t, reclaim)
			db := api.RDB.DB(ctx)
			before := commandRow(t, api, ctx, "pull")
			reopened := false
			api.afterPullSelection = func() {
				require.NoError(t, closeRoute())
				require.NoError(t, routeRecords(db, RouteHTTPPull).Where("tenant_id = ?", "acme").
					Update("state", RouteOpen).Error)
				reopened = true
			}
			rows, err = api.PullCommands(ctx, "pump", 1)
			require.True(t, reopened)
			require.ErrorIs(t, err, ErrCommandRouteExcluded)
			require.Empty(t, rows)
			after := commandRow(t, api, ctx, "pull")
			require.Equal(t, before.Status, after.Status)
			require.Equal(t, before.DispatchNonce, after.DispatchNonce)
			require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
		})
	}
}

// A SENT pull command whose attempt count is not positive is corrupt. The
// evidence and the settlement report an error. Neither reads it as zero
// outstanding attempts, and neither can ever yield CLOSED.
func TestHTTPPullInvalidAttemptCount(t *testing.T) {
	for _, bad := range []int{0, -1} {
		for _, state := range []string{RouteClosing, RouteClosed} {
			t.Run(fmt.Sprintf("%s/%d", state, bad), func(t *testing.T) {
				api, ctx, db, key := historyFixture(t, true)
				enqueueFor(t, api, ctx, "item", "pump")
				rows, err := api.PullCommands(ctx, "pump", 1)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				_, err = outstandingPullAttempts(db, "acme")
				require.NoError(t, err, "control: a valid count is read")
				require.NoError(t, db.Exec("UPDATE commands SET delivery_attempts = ? WHERE token = ?", bad, "item").Error)
				_, err = outstandingPullAttempts(db, "acme")
				require.ErrorIs(t, err, ErrCommandRouteEvidenceInvalid)

				now := time.Now()
				row := CommandRouteExclusion{TenantId: "acme", Route: RouteHTTPPull, Generation: 1, State: state, ClosingAt: now}
				if state == RouteClosed {
					row.ClosedAt = &now
					row.EvidenceDigest, err = row.closureDigest()
					require.NoError(t, err)
				}
				require.NoError(t, routeRecords(db, RouteHTTPPull).Create(&row).Error)
				out := controljournal.ReadinessEvidence{Tenant: "acme"}
				err = commandRouteEvidence(db, &out, key)
				require.ErrorIs(t, err, ErrCommandRouteEvidenceInvalid)
				for _, e := range out.Routes {
					require.False(t, e.Excluded)
					if e.Route == RouteHTTPPull {
						require.NotEqual(t, RouteClosed, e.Subject)
					}
				}
			})
		}
	}
}
