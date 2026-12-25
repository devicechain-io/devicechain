// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-user-management/schema"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/purge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newPurgeTestService is newTestService plus the membership tables, because
// DeleteTenant counts memberships before it will cut anything.
// The purge windows every admin test builds its Service with. They are the SHIPPED defaults
// (config's defaultTenantPurgeSettleSeconds and defaultTenantPurgeTokenHoldSeconds) rather
// than round test numbers, so a progress assertion here is about a Service the binary would
// actually build. A test picking its own would still pass while the real windows made the
// same deletion report something else entirely.
const (
	testSettle    = 300 * time.Second
	testTokenHold = 12 * time.Hour
)

func newPurgeTestService(t *testing.T) *Service {
	t.Helper()
	s, _ := newPurgeTestServiceDB(t)
	return s
}

// newPurgeTestServiceDB is newPurgeTestService, also handing back the database, for a
// test that has to reach under the Service.
func newPurgeTestServiceDB(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(
		&iam.TenantTier{}, &iam.Tenant{}, &iam.Role{}, &iam.Identity{}, &iam.Membership{},
		&iam.TenantPurge{}, &iam.TenantPurgeStore{},
		&iam.PartitionConfig{}, &iam.VPartitionAssignment{}, &iam.TenantVPartitionOverride{}))
	s := NewService(iam.NewStore(&rdb.RdbManager{Database: db}), testSettle, testTokenHold, nil)
	seedTiers(t, s)
	return s, db
}

func createTenant(t *testing.T, s *Service, token string) {
	t.Helper()
	_, err := s.CreateTenant(context.Background(), TenantInput{Token: new(token), TierToken: iam.TierSilverToken})
	require.NoError(t, err)
}

// Deleting a tenant KEEPS THE ROW. That is the whole of ADR-077 slice 1 in one
// assertion, and the reason is not tidiness: the tenant token is the isolation key
// every other functional area writes into its rows (rdb.TenantScoped.TenantId), and
// the old hard delete freed that token for reuse — so the next tenant created at it
// inherited the deleted one's devices, dashboards, telemetry and secrets.
func TestDeleteTenantKeepsTheRowAndStampsAnEpoch(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")

	removed, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	require.True(t, removed, "the delete door was walked through")

	after, err := s.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err, "the row must survive — it IS the token reservation")
	require.Equal(t, iam.PurgePurging, after.PurgeState)
	require.False(t, after.Enabled, "a purging tenant must not be enabled")
	require.NotNil(t, after.PurgeEpoch, "the epoch dates the cut; fences and the deletion record key on it")
}

// Idempotent in both directions, because a teardown that failed partway must be
// retryable: a missing tenant and an already-purging one both report "nothing changed"
// rather than erroring.
func TestDeleteTenantIsIdempotent(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")

	first, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	require.True(t, first)

	second, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err, "a second delete must not error")
	require.False(t, second, "nothing changed the second time")

	missing, err := s.DeleteTenant(ctx, "never-existed")
	require.NoError(t, err)
	require.False(t, missing)
}

// The reservation itself: once a token has been through the delete door, nothing may
// create a tenant at it again. This is the assertion that closes the disclosure path —
// with no successor tenant, there is nothing for the residue to be handed to.
func TestCreateTenantRefusesAReservedToken(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)

	_, err = s.CreateTenant(ctx, TenantInput{Token: new("acme"), TierToken: iam.TierSilverToken})
	require.ErrorIs(t, err, ErrTenantTokenReserved)

	// The negative control: an unrelated token is unaffected, so the refusal is about
	// this token's history and not a service that has stopped creating tenants.
	_, err = s.CreateTenant(ctx, TenantInput{Token: new("acme-2"), TierToken: iam.TierSilverToken})
	require.NoError(t, err)
}

// 🔴 The reservation refusal must never be a CONFLICT.
//
// dcctl's sim flow tolerates a createTenant refusal carrying extensions.code CONFLICT
// (backend/cli/sim/admin.go) so that re-running `sim create` is idempotent. A
// reservation refusal carrying that code would be silently treated as success by the
// caller most likely to hit it — dcctl would report ✅, having minted an identity and a
// membership against a tenant nobody can enter. (Not a disclosure: resolveTenantGrant
// refuses a deleted tenant, so the layer below still holds. A silent, misattributed
// break.) The dcctl half lives in backend/cli/sim/admin_conflict_test.go.
//
// The wording is still kept clear of the three phrases a dcctl from BEFORE the code
// existed matched on, because such a binary may still be pointed at this server.
func TestTenantTokenReservedIsNotAConflict(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)

	_, err = s.CreateTenant(ctx, TenantInput{Token: new("acme"), TierToken: iam.TierSilverToken})
	require.ErrorIs(t, err, ErrTenantTokenReserved)
	require.NotErrorIs(t, err, auth.ErrForbidden)
	require.False(t, conflict.Is(err), "the reservation refusal is a conflict: %v", err)

	msg := strings.ToLower(ErrTenantTokenReserved.Error())
	for _, tolerated := range []string{"already exists", "duplicate", "unique"} {
		require.NotContainsf(t, msg, tolerated,
			"the reservation refusal contains %q, which an older dcctl swallows as success", tolerated)
	}
	require.Contains(t, msg, "reserved")
}

// A deletion that lands between CreateTenant's reservation lookup and its insert
// leaves the reserved row for the insert to collide with. That collision is answered
// as the reservation too, never as a conflict.
func TestCreateTenantRacingADeletionIsAnsweredAsTheReservation(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	ctx := context.Background()
	createTenant(t, s, "acme")

	fired := false
	name := "test:delete_before_tenant_create"
	// Before the create's own transaction begins, so the deletion is COMMITTED — as a
	// concurrent deleter's would be — rather than rolled back with the failed insert.
	require.NoError(t, db.Callback().Create().Before("gorm:begin_transaction").Register(name, func(tx *gorm.DB) {
		if fired || !strings.HasSuffix(tx.Statement.Table, "tenants") {
			return
		}
		fired = true
		if _, err := tx.Statement.ConnPool.ExecContext(tx.Statement.Context,
			"UPDATE "+tx.Statement.Table+" SET purge_state = ? WHERE token = ?",
			string(iam.PurgePurging), "acme"); err != nil {
			t.Errorf("could not mark the tenant deleted, so the race never happened: %v", err)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Create().Remove(name) })

	_, err := s.CreateTenant(ctx, TenantInput{Token: new("acme"), TierToken: iam.TierSilverToken})
	require.True(t, fired, "the insert never ran, so the race was never exercised")
	require.ErrorIs(t, err, ErrTenantTokenReserved)
	require.False(t, conflict.Is(err), "the raced reservation reads as a conflict: %v", err)
}

// An ACTIVE tenant at the same token still collides, and that is deliberate: the
// collision is a CONFLICT, which is what dcctl tolerates to make create idempotent, so
// the reservation must not swallow the ordinary re-create path.
func TestCreateTenantStillCollidesOnAnActiveToken(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")

	_, err := s.CreateTenant(ctx, TenantInput{Token: new("acme"), TierToken: iam.TierSilverToken})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrTenantTokenReserved,
		"an active duplicate is an already-exists, not a reservation")
	require.True(t, conflict.Is(err), "an active duplicate must be a conflict: %v", err)
}

func TestSetTenantEnabledRefusesADeletedTenant(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	ctx := context.Background()
	require.NoError(t, db.AutoMigrate(&iam.AgentPolicy{}))
	createTenant(t, s, "acme")
	removed, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	require.True(t, removed)

	for _, enabled := range []bool{true, false} {
		_, err := s.SetTenantEnabled(ctx, "acme", enabled)
		require.ErrorIs(t, err, ErrTenantDeleted)
		after, err := s.iam.TenantByToken(ctx, "acme")
		require.NoError(t, err)
		require.False(t, after.Enabled)
		head, err := s.iam.AgentPolicyHead(ctx, "acme")
		require.NoError(t, err)
		require.Nil(t, head)
	}
}

// Complete the purge after the service's initial load, before it takes either lock.
// The loaded ID must never authorize a write or a generation bump for a successor.
func TestSetTenantEnabledRefusesATenantPurgedAfterLoad(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		for _, existingHead := range []bool{false, true} {
			for _, enabled := range []bool{false, true} {
				t.Run(fmt.Sprintf("reuse=%t/head=%t/enabled=%t", reuse, existingHead, enabled), func(t *testing.T) {
					s, db := newPurgeTestServiceDB(t)
					ctx := context.Background()
					require.NoError(t, db.AutoMigrate(&iam.AgentPolicy{}))
					createTenant(t, s, "acme")

					var successor *iam.Tenant
					var before *iam.AgentPolicy
					fired := false
					const callback = "test:purge_after_tenant_load"
					require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
						loaded, ok := tx.Statement.Dest.(*iam.Tenant)
						if fired || !ok || tx.Error != nil || loaded.Token != "acme" {
							return
						}
						fired = true
						// Keep the service's loaded snapshot intact while its row disappears.
						old := *loaded
						epoch := time.Now().UTC().Truncate(time.Second)
						require.NoError(t, s.iam.BeginTenantPurge(ctx, &old, epoch))
						purging, err := s.iam.TenantByToken(ctx, old.Token)
						require.NoError(t, err)
						rec, err := s.iam.PurgeRecordFor(ctx, old.Token, epoch)
						require.NoError(t, err)
						require.NoError(t, s.iam.CompleteTenantPurge(ctx, purging, rec, 0, time.Now().UTC()))
						if reuse {
							successor = &iam.Tenant{Token: old.Token, TierID: old.TierID, Enabled: !enabled}
							require.NoError(t, s.iam.CreateTenant(ctx, successor))
							require.NotEqual(t, old.ID, successor.ID)
						}
						if existingHead {
							_, err = s.iam.SaveAgentPolicyDraft(ctx, old.Token, "{}", "test")
							require.NoError(t, err)
							before, err = s.iam.AgentPolicyHead(ctx, old.Token)
							require.NoError(t, err)
						}
					}))
					t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })

					got, err := s.SetTenantEnabled(ctx, "acme", enabled)
					require.True(t, fired, "the purge race must be exercised")
					require.Nil(t, got)
					if reuse {
						require.ErrorIs(t, err, ErrTenantDeleted)
						after, err := s.iam.TenantByToken(ctx, "acme")
						require.NoError(t, err)
						require.Equal(t, successor.ID, after.ID)
						require.Equal(t, !enabled, after.Enabled)
					} else {
						require.ErrorIs(t, err, ErrTenantNotFound)
					}
					afterHead, err := s.iam.AgentPolicyHead(ctx, "acme")
					require.NoError(t, err)
					require.Equal(t, before, afterHead, "refusal must roll back head creation or changes")
				})
			}
		}
	}
}

// A deleted tenant takes no new members. Without this, DeleteTenant's zero-membership
// precondition holds only at the instant of the cut: an operator could attach a user
// afterwards, get a success toast, and hand them a tenant that answers every login
// attempt with "invalid credentials".
func TestAddMembershipRefusesADeletedTenant(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")
	_, err := s.CreateIdentity(ctx, CreateIdentityInput{Email: "someone@example.com", Password: "hunter2hunter2", Enabled: true})
	require.NoError(t, err)
	_, err = s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)

	_, err = s.AddMembership(ctx, "someone@example.com", "acme", nil)
	require.ErrorIs(t, err, ErrTenantDeleted)
}

func TestPurgingTenantPinsTierUntilCompletion(t *testing.T) {
	s := newPurgeTestService(t)
	checkPurgingTenantPinsTier(t, s)
}

func checkPurgingTenantPinsTier(t *testing.T, s *Service) {
	t.Helper()
	ctx := context.Background()
	const tier = "purge-only"
	require.NoError(t, s.iam.CreateTenantTier(ctx, &iam.TenantTier{Token: tier}))
	_, err := s.CreateTenant(ctx, TenantInput{Token: new("purge-me"), TierToken: tier})
	require.NoError(t, err)
	_, err = s.DeleteTenantTier(ctx, tier)
	require.ErrorIs(t, err, ErrTierInUse)
	started, err := s.DeleteTenant(ctx, "purge-me")
	require.NoError(t, err)
	require.True(t, started)
	tierRow, err := s.iam.TenantTierByToken(ctx, tier)
	require.NoError(t, err)
	active, err := s.CountTenantsAtTier(ctx, tierRow.ID)
	require.NoError(t, err)
	require.Zero(t, active, "the catalog counts only active tenants")
	removed, err := s.DeleteTenantTier(ctx, tier)
	require.ErrorIs(t, err, ErrTierInUse)
	require.False(t, removed)
	completePurgeOf(t, s, "purge-me", 0)
	removed, err = s.DeleteTenantTier(ctx, tier)
	require.NoError(t, err)
	require.True(t, removed)
}

// completePurgeOf drives the REAL completion path for a token: it reads the tenant row the
// delete stamped, and completes the purge through the same call the coordinator makes — which
// removes the row and releases the token.
//
// Reconstructing completion by stamping CompletedAt directly would skip the epoch check that
// is the entire subject of the test below, and the test would then be asserting against a
// state the platform can never actually reach.
func completePurgeOf(t *testing.T, s *Service, token string, rows int64) *iam.TenantPurge {
	t.Helper()
	ctx := context.Background()
	tenant, err := s.iam.TenantByToken(ctx, token)
	require.NoError(t, err)
	require.NotNil(t, tenant.PurgeEpoch, "the delete must have stamped an epoch")
	rec, err := s.iam.EnsurePurgeRecord(ctx, token, *tenant.PurgeEpoch)
	require.NoError(t, err)
	require.NoError(t, s.iam.CompleteTenantPurge(ctx, tenant, rec, rows, time.Now().UTC()))
	return rec
}

// 🔴 THE (token, epoch) TRAP. This is the one test in the visibility work that is a SECURITY
// assertion rather than a UI one.
//
// A token is RELEASED on completion, so one token carries several deletion records over an
// instance's life and only the pair (token, epoch) names a deletion. A lookup that resolved a
// token to "the latest record at that token" would attribute a predecessor's erasure evidence
// to whatever tenant holds that name now — the same cross-tenant confusion ADR-077 exists to
// close, re-entering through the very surface built to audit it.
//
// It drives the whole real sequence — create, delete, complete, RE-create at the reclaimed
// token, delete again — because the reuse is the premise. A test that seeded two records by
// hand would be asserting about a situation it had asserted into existence.
func TestADeletionLookupByTokenNeverReturnsAPredecessorsRecord(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	// The predecessor: created, deleted, and its purge completed — token back in circulation.
	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	predecessor := completePurgeOf(t, s, "acme", 4242)
	require.NoError(t, s.iam.RecordPurgeStore(ctx, &iam.TenantPurgeStore{
		TenantPurgeID: predecessor.ID, Store: "rdb", Complete: true,
		Deferred: "PREDECESSOR DATA — must never surface under the successor",
	}))

	// The successor takes the reclaimed token and is itself deleted.
	createTenant(t, s, "acme")
	_, err = s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	successor, err := s.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.False(t, predecessor.Epoch.Equal(*successor.PurgeEpoch),
		"the two deletions must have different epochs, or this test proves nothing")
	// The coordinator's first pass is what creates the record; DeleteTenant only stamps the
	// row. See TestATenantDeletedButNotYetSweptHasNoRecordYet.
	_, err = s.iam.EnsurePurgeRecord(ctx, "acme", *successor.PurgeEpoch)
	require.NoError(t, err)

	// Asking by token alone must find the IN-FLIGHT one, which is unambiguous.
	rec, lines, err := s.TenantDeletion(ctx, "acme", nil)
	require.NoError(t, err)
	assert.True(t, rec.Epoch.Equal(*successor.PurgeEpoch),
		"a token-only lookup must resolve to the deletion in flight, never to a completed one")
	assert.EqualValues(t, 0, rec.Rows, "the predecessor's row count must not surface here")
	for _, l := range lines {
		assert.NotContains(t, l.Deferred, "PREDECESSOR DATA",
			"the predecessor's ledger must not be served under the successor's deletion")
	}

	// And the predecessor is still reachable — by its epoch, which is what names it.
	old, oldLines, err := s.TenantDeletion(ctx, "acme", &predecessor.Epoch)
	require.NoError(t, err)
	assert.EqualValues(t, 4242, old.Rows, "the predecessor's own record must remain readable")
	require.Len(t, oldLines, 1)
	assert.Contains(t, oldLines[0].Deferred, "PREDECESSOR DATA")
}

// TestDeletionsListIsInstanceWideAndNewestFirst pins the ordering the history page reads in.
//
// It is the OPPOSITE of the coordinator's work-queue ordering (oldest cut first, so a backlog
// drains in the order deletions were asked for). Both are deliberate; a shared "list purges"
// helper serving both would have to get one of them wrong.
func TestDeletionsListIsInstanceWideAndNewestFirst(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	base := time.Now().UTC().Truncate(time.Second)
	for i, token := range []string{"oldest", "middle", "newest"} {
		_, err := s.iam.EnsurePurgeRecord(ctx, token, base.Add(time.Duration(i)*time.Hour))
		require.NoError(t, err)
	}

	found, err := s.TenantDeletions(ctx, deletionPage(nil))
	require.NoError(t, err)
	recs := found.Results
	require.Len(t, recs, 3, "the list is instance-wide: every tenant's records, not one tenant's")
	assert.Equal(t, []string{"newest", "middle", "oldest"},
		[]string{recs[0].Token, recs[1].Token, recs[2].Token},
		"a human asking 'what happened recently' reads newest first")
}

// TestDeletionsCanBeFilteredByCompletion covers the filter the history page's two tabs use.
// The both-directions assertion is the point: a filter that ignored its argument would satisfy
// either half alone.
func TestDeletionsCanBeFilteredByCompletion(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	createTenant(t, s, "finished")
	_, err := s.DeleteTenant(ctx, "finished")
	require.NoError(t, err)
	completePurgeOf(t, s, "finished", 7)

	createTenant(t, s, "in-flight")
	_, err = s.DeleteTenant(ctx, "in-flight")
	require.NoError(t, err)
	_, err = s.iam.EnsurePurgeRecord(ctx, "in-flight", *mustTenant(t, s, "in-flight").PurgeEpoch)
	require.NoError(t, err)

	yes, no := true, false
	done, err := s.TenantDeletions(ctx, deletionPage(&yes))
	require.NoError(t, err)
	require.Len(t, done.Results, 1)
	assert.Equal(t, "finished", done.Results[0].Token)

	open, err := s.TenantDeletions(ctx, deletionPage(&no))
	require.NoError(t, err)
	require.Len(t, open.Results, 1)
	assert.Equal(t, "in-flight", open.Results[0].Token)
}

// deletionPage asks for the first page at the default size, which is what every test that is
// not about pagination wants.
func deletionPage(completed *bool) iam.PurgeSearchCriteria {
	return iam.PurgeSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: rdb.DefaultPageSize},
		Completed:  completed,
	}
}

// TestTheDeletionHistoryCannotBeAskedForEverything is the regression guard for the defect this
// API shape was built to remove.
//
// 🔴 THE OLD SIGNATURE TOOK A BARE `limit int` AND READ `if limit > 0`, so the request a client
// makes by leaving the GraphQL argument out — the DEFAULT request — asked for every deletion
// record the instance had ever written, with a follow-up query each for its ledger. The tests
// that covered this list all passed `0, 0`, which meant they were exercising the unbounded path
// and calling it the contract.
//
// 🔑 THE CEILING IS ASSERTED THROUGH PageStart, NOT THROUGH len(Results), and that is the whole
// trick. A page of 105 records cannot distinguish "clamped to 1000" from "honoured at 10000" by
// its length — both return everything — which is how an earlier draft of this test ended up with
// a ceiling case that could not fail. But ListOf computes PageStart as (pageNumber-1)*size+1
// from the EFFECTIVE size, so asking for page 2 reports 1001 when the clamp ran and 10001 when
// it did not. The arithmetic sees what the row count cannot.
//
// TotalRecords is asserted alongside, because a clamp that also hid the true count would trade
// one wrong answer for another — and the console has no way to page without it.
func TestTheDeletionHistoryCannotBeAskedForEverything(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	base := time.Now().UTC().Truncate(time.Second)
	const total = rdb.DefaultPageSize + 5
	for i := 0; i < total; i++ {
		_, err := s.iam.EnsurePurgeRecord(ctx, fmt.Sprintf("t%03d", i), base.Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
	}

	page := func(t *testing.T, number, size int32) *iam.PurgeSearchResults {
		t.Helper()
		found, err := s.TenantDeletions(ctx, iam.PurgeSearchCriteria{
			Pagination: rdb.Pagination{PageNumber: number, PageSize: size},
		})
		require.NoError(t, err)
		assert.EqualValues(t, total, found.Pagination.TotalRecords,
			"the clamp bounds the PAGE; the caller still has to be told how many there are")
		return found
	}

	for _, size := range []int32{0, -1} {
		t.Run(fmt.Sprintf("a page size of %d is the default, never 'no limit'", size), func(t *testing.T) {
			found := page(t, 1, size)
			assert.Len(t, found.Results, int(rdb.DefaultPageSize))
			assert.EqualValues(t, 1, found.Pagination.PageStart)
			assert.EqualValues(t, rdb.DefaultPageSize, found.Pagination.PageEnd)
		})
	}

	t.Run("a page size far above the ceiling is clamped to it", func(t *testing.T) {
		found := page(t, 2, rdb.MaxPageSize*10)
		assert.EqualValues(t, rdb.MaxPageSize+1, found.Pagination.PageStart,
			"page 2 starts one past the CEILING, which is only true if the clamp ran")
		assert.Empty(t, found.Results, "page 2 of a 1000-row page size is past the end of 105 records")
	})

	// A subtest stood here named "a caller that asks for an unbounded read does not get
	// one". It set Pagination.Unbounded and checked PurgeRecords had forced it back off.
	// That field is gone from rdb.Pagination, so the subtest cannot be written — and what
	// it protected is now covered where it belongs: rdb's own TestPaginateAppliesBounds is
	// a claim over EVERY value of the type rather than over one branch of it. The clamp
	// subtests above still cover this store's side.

	t.Run("the page number selects the page", func(t *testing.T) {
		// Without this nothing anywhere reads page 2, so a store that ignored the page number
		// entirely — returning page 1 forever, which is the symptom this arc set out to fix —
		// would satisfy every other assertion here.
		found := page(t, 2, rdb.DefaultPageSize)
		require.Len(t, found.Results, total-rdb.DefaultPageSize)
		assert.EqualValues(t, rdb.DefaultPageSize+1, found.Pagination.PageStart)
		assert.EqualValues(t, total, found.Pagination.PageEnd)
		assert.Equal(t, []string{"t004", "t003", "t002", "t001", "t000"},
			[]string{found.Results[0].Token, found.Results[1].Token, found.Results[2].Token,
				found.Results[3].Token, found.Results[4].Token},
			"newest first runs ACROSS pages: page 2 carries the five oldest, still descending")
	})
}

// TestAPagesLedgerLinesMatchTheOnesReadRecordByRecord pins the batched read against the
// single-record read it replaced, which is the only thing that makes the N+1 removal safe.
//
// The record with NO lines is the case worth having: it is reachable — a deletion whose first
// pass has not run yet has an empty ledger — and it is the one a map-based grouping gets wrong,
// by dropping the record rather than giving it no lines.
func TestAPagesLedgerLinesMatchTheOnesReadRecordByRecord(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	base := time.Now().UTC().Truncate(time.Second)
	withLines, err := s.iam.EnsurePurgeRecord(ctx, "has-lines", base)
	require.NoError(t, err)
	// Seeded ANTI-SORTED — "tsdb" before "rdb", against the declared store-ASC order — which
	// is rdb's sortable_test.go rule: SQLite hands rows back in insertion order when nothing
	// names an ORDER BY, so a fixture seeded in its expected order passes whether or not the
	// code orders anything.
	//
	// 🔴 AND ON THIS TABLE THAT IS NOT ENOUGH, WHICH IS WORTH KNOWING BEFORE TRUSTING THE
	// TECHNIQUE ELSEWHERE. TenantPurgeStore carries a unique index on (tenant_purge_id, store),
	// and SQLite answers PurgeStoresFor's `WHERE tenant_purge_id IN (…)` with
	// `SEARCH … USING COVERING INDEX (tenant_purge_id=?)` — measured, not assumed — so the rows
	// arrive in (tenant_purge_id, store) order for free. DELETING the ORDER BY is therefore
	// invisible here however the fixture is seeded; only a WRONG order (store DESC) is caught.
	// The clause still has to be there for Postgres, where a small table is as likely to be
	// seq-scanned. An anti-sorted fixture proves the order is not ACCIDENTAL; it cannot prove
	// the clause is load-bearing when an index already covers the query.
	require.NoError(t, s.iam.RecordPurgeStore(ctx, &iam.TenantPurgeStore{
		TenantPurgeID: withLines.ID, Store: "tsdb", Complete: false, Deferred: "retained",
	}))
	require.NoError(t, s.iam.RecordPurgeStore(ctx, &iam.TenantPurgeStore{
		TenantPurgeID: withLines.ID, Store: "rdb", Complete: true, Rows: 3,
	}))
	noLines, err := s.iam.EnsurePurgeRecord(ctx, "no-lines-yet", base.Add(time.Second))
	require.NoError(t, err)

	batched, err := s.TenantDeletionStoresFor(ctx, []uint{withLines.ID, noLines.ID})
	require.NoError(t, err)

	for _, id := range []uint{withLines.ID, noLines.ID} {
		oneByOne, err := s.TenantDeletionStores(ctx, id)
		require.NoError(t, err)
		if len(oneByOne) == 0 {
			// The per-record read returns an empty non-nil slice and the map returns nil.
			// Nothing downstream can tell them apart — purge.Waiting ranges the slice, and
			// both range zero times — so this asserts what actually matters rather than
			// pinning which of the two representations arrives.
			assert.Empty(t, batched[id])
			continue
		}
		assert.Equal(t, oneByOne, batched[id],
			"the batched read must return exactly what the per-record read did")
		assert.Equal(t, []string{"rdb", "tsdb"}, []string{batched[id][0].Store, batched[id][1].Store},
			"store ASC, matching the per-record read the history page is compared against")
	}
	empty, err := s.TenantDeletionStoresFor(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty, "an empty page reads nothing rather than everything")
}

func mustTenant(t *testing.T, s *Service, token string) *iam.Tenant {
	t.Helper()
	tenant, err := s.iam.TenantByToken(context.Background(), token)
	require.NoError(t, err)
	return tenant
}

// TestACompletedDeletionWaitsOnNothing pins the early return in TenantDeletionProgress.
//
// A finished deletion's lines are all clean and both its windows are long elapsed, so today
// the arithmetic would reach the same answer without the check — by coincidence. If either
// window grew, a completed record would start reporting a countdown, which is a plain lie
// about a deletion that is already over. The epoch here is NOW, so the token hold is very
// much outstanding by the arithmetic alone.
func TestACompletedDeletionWaitsOnNothing(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	rec := completePurgeOf(t, s, "acme", 5)

	done, lines, err := s.TenantDeletion(ctx, "acme", &rec.Epoch)
	require.NoError(t, err)
	p := s.TenantDeletionProgress(done, lines)

	assert.Equal(t, purge.WaitNone, p.Awaiting,
		"a completed deletion is over; it must not report a countdown")
	assert.Nil(t, p.ElapsesAt)
}

// TestATenantDeletedButNotYetSweptHasARecordAtItsOwnEpochAndNothingChecked pins a state the
// console WILL hit.
//
// Deleting a tenant opens the deletion record in the same transaction as the cut, so the record
// exists from the first instant (a predecessor's completed record can never stand in for it).
// Until the coordinator's first pass it has no ledger lines, and that must read as "nothing has
// been checked", never as the clean-and-settled that an empty ledger would otherwise compute.
func TestATenantDeletedButNotYetSweptHasARecordAtItsOwnEpochAndNothingChecked(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)

	rec, lines, err := s.TenantDeletion(ctx, "acme", nil)
	require.NoError(t, err)
	assert.Nil(t, rec.CompletedAt)
	assert.Nil(t, rec.ErasedAt)
	assert.Empty(t, lines)

	p := s.TenantDeletionProgress(rec, lines)
	assert.Equal(t, purge.WaitStores, p.Awaiting, "an unchecked deletion is waiting on the stores")
	assert.NotEmpty(t, p.BlockedBy)

	tenant, err := s.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	assert.True(t, tenant.PurgeState.Deleted())
	assert.True(t, rec.Epoch.Equal(*tenant.PurgeEpoch), "the record is at the tenant's own epoch")
}

// 🔴 TestADeletionLookupNeverSurfacesACompletedRecordUnderALiveToken is the OTHER half of the
// (token, epoch) trap, and the half a mutation proved the first test does not cover.
//
// The first test has a completed predecessor AND an in-flight successor, so "the record in
// flight" and "the newest record" are the same row and a lookup that took the newest would
// pass it. The dangerous case is the one where they DIFFER: a token whose only deletion is
// finished, now held by a LIVE tenant.
//
// A console opening that live tenant asks tenantDeletion(token:) with no epoch. Resolved as
// "the newest record at this token", it would hand back the predecessor's deletion — showing
// a healthy tenant as deleted, with someone else's erasure evidence attached. Resolved as
// "the deletion in flight", there is none, and the honest answer is nothing.
func TestADeletionLookupNeverSurfacesACompletedRecordUnderALiveToken(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	predecessor := completePurgeOf(t, s, "acme", 4242)

	// The token is back in circulation and a NEW, perfectly healthy tenant takes it.
	createTenant(t, s, "acme")
	live, err := s.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.False(t, live.PurgeState.Deleted(), "the successor must be alive, or this proves nothing")

	_, _, err = s.TenantDeletion(ctx, "acme", nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound,
		"a live tenant has no deletion in flight; returning the predecessor's completed record "+
			"would attribute a prior tenant's erasure to this one")

	// The predecessor's record is not lost — it is addressed by its epoch, which is what
	// names it. This is the control: the refusal above must be about IDENTITY, not about the
	// record having become unreachable.
	old, _, err := s.TenantDeletion(ctx, "acme", &predecessor.Epoch)
	require.NoError(t, err)
	assert.EqualValues(t, 4242, old.Rows)
}

// TestTheEpochRoundTripsThroughTheApi pins the property that makes the epoch usable as half of
// an identifier: what the API publishes must be what the API accepts.
//
// The epoch is time.Now().UTC() at the cut — not truncated anywhere — and it is looked up with
// an EXACT match. Publishing it at second precision would publish an identifier that does not
// identify anything, and the first casualty would be the deletion-history page's own detail
// link. The test formats through the resolver's formatter and feeds the result straight back.
func TestTheEpochRoundTripsThroughTheApi(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()

	createTenant(t, s, "acme")
	_, err := s.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	tenant, err := s.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	_, err = s.iam.EnsurePurgeRecord(ctx, "acme", *tenant.PurgeEpoch)
	require.NoError(t, err)
	require.NotZero(t, tenant.PurgeEpoch.Nanosecond(),
		"the epoch must carry sub-second precision, or this test cannot detect losing it")

	published := tenant.PurgeEpoch.UTC().Format(time.RFC3339Nano)
	parsed, err := time.Parse(time.RFC3339Nano, published)
	require.NoError(t, err)

	rec, _, err := s.TenantDeletion(ctx, "acme", &parsed)
	require.NoError(t, err,
		"the epoch this API publishes must find the record it names when handed back")
	assert.True(t, rec.Epoch.Equal(*tenant.PurgeEpoch))
}

func TestRestrictedCreateTenantRetriesSameBirth(t *testing.T) {
	ctx := t.Context()
	t.Setenv("DC_OWNER_DM_ACCOUNT", "dm")
	t.Setenv("DC_OWNER_CD_ACCOUNT", "cd")
	s, db := newPurgeTestServiceDB(t)
	require.NoError(t, db.AutoMigrate(&iam.AgentPolicy{}))
	require.NoError(t, schema.NewTenantCreationMigration().Migrate(db.WithContext(ctx)))
	input := TenantInput{Name: "Acme", TierToken: iam.TierSilverToken, Config: map[string]any{"limit": float64(2)}}
	var allocated string
	var incarnation uint
	calls := 0
	s.SetTenantCreationInitializer(func(_ context.Context, token string, id uint) (rdb.EvidencePlacement, error) {
		calls++
		if calls == 1 {
			allocated, incarnation = token, id
			other := input
			other.Token, other.TierToken = &token, iam.TierGoldToken
			_, err := s.CreateTenant(ctx, other)
			require.True(t, conflict.Is(err), "a concurrent request with a different tier must conflict: %v", err)
			return rdb.EvidencePlacement{Known: true, Generation: 1}, nil
		}
		require.Equal(t, allocated, token)
		require.Equal(t, incarnation, id)
		return rdb.EvidencePlacement{Known: true}, nil
	})
	created, err := s.CreateTenant(ctx, input)
	if !control.Enforced {
		require.NoError(t, err)
		require.True(t, created.Enabled)
		require.Zero(t, calls)
		return
	}
	require.ErrorIs(t, err, iam.ErrTenantCreationPending)
	require.ErrorContains(t, err, fmt.Sprintf("tenant ID %q", allocated))
	input.Token = &allocated
	created, err = s.CreateTenant(ctx, input)
	require.NoError(t, err)
	require.Equal(t, incarnation, created.ID)
	require.True(t, created.Enabled)
	require.Equal(t, 2, calls)
}

// Without owner enrolment no tenant can get the creation proof, so creation must
// stay possible without one. A configured enrolment that fails must refuse.
func TestCreateTenantFollowsTheStaticEnrolment(t *testing.T) {
	if !control.Enforced {
		t.Skip("this build never restricts creation")
	}
	for _, tc := range []struct {
		name, census, dm, cd string
		restricted           bool
	}{
		{name: "no census"},
		{name: "census without a catalogue", census: "instance-config"},
		{name: "configured but not ready", census: "instance-config", dm: "dm", cd: "cd", restricted: true},
		{name: "half configured", census: "instance-config", dm: "dm", restricted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			t.Setenv("DC_CLAIM_READINESS_CONFIG_SECRET", tc.census)
			t.Setenv("DC_OWNER_DM_ACCOUNT", tc.dm)
			t.Setenv("DC_OWNER_CD_ACCOUNT", tc.cd)
			s, db := newPurgeTestServiceDB(t)
			require.NoError(t, db.AutoMigrate(&iam.AgentPolicy{}))
			require.NoError(t, schema.NewTenantCreationMigration().Migrate(db.WithContext(ctx)))
			notReady := errors.New("no trusted owner yet")
			s.SetTenantCreationInitializer(func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
				return rdb.EvidencePlacement{}, notReady
			})
			chosen := "chosen"
			for _, token := range []*string{nil, &chosen} {
				created, err := s.CreateTenant(ctx, TenantInput{Token: token, Name: "Plain", TierToken: iam.TierSilverToken})
				if tc.restricted {
					require.ErrorIs(t, err, notReady)
					continue
				}
				require.NoError(t, err)
				require.True(t, created.Enabled)
			}
			// NULL is the unknown history that activation refuses for good.
			var history []sql.NullBool
			require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).
				Raw("SELECT control_creation_pending FROM iam_tenants WHERE name = 'Plain'").Scan(&history).Error)
			require.Len(t, history, 2)
			for _, h := range history {
				require.Equal(t, sql.NullBool{Bool: tc.restricted, Valid: tc.restricted}, h)
			}
		})
	}
}
