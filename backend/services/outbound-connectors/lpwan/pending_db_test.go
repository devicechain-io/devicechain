// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"

	"github.com/devicechain-io/dc-outbound-connectors/schema"
)

// The store over a real (SQLite) database whose table is created by the MIGRATION, not by
// AutoMigrate of the live model: the migration's own snapshot must be a table the live model works on.
func newDBPending(t *testing.T) *DBPending {
	t.Helper()
	return newDBPendingAt(t, ":memory:")
}

func newDBPendingAt(t *testing.T, dsn string) *DBPending {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, schema.NewLpwanPendingAcksSchema().Migrate(db))
	require.NoError(t, schema.NewLpwanPendingAcksDeviceRefSchema().Migrate(db))
	// Re-runnable: replaying the appended migration is a no-op.
	require.NoError(t, schema.NewLpwanPendingAcksDeviceRefSchema().Migrate(db))
	require.NoError(t, schema.NewLpwanAckFrameCounterSchema().Migrate(db))
	require.NoError(t, schema.NewLpwanAckFrameCounterSchema().Migrate(db))
	require.NoError(t, schema.NewLpwanAckRetryIndex().Migrate(db))
	require.NoError(t, schema.NewLpwanAckRetryIndex().Migrate(db))
	require.NoError(t, schema.NewLpwanUnsentUntilSchema().Migrate(db))
	require.NoError(t, schema.NewLpwanUnsentUntilSchema().Migrate(db))
	return NewDBPending(&rdb.RdbManager{Database: db})
}

func TestSweepUsesIndexedRanges(t *testing.T) {
	s := newDBPending(t)
	db := s.rdb.Database
	// Explain the statements actually executed by Expired. An ordered scan of
	// the whole deadline index still visits every future row on a quiet sweep.
	var plans []string
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:explain", func(tx *gorm.DB) {
		var steps []struct{ Detail string }
		require.NoError(t, db.Raw("EXPLAIN QUERY PLAN "+tx.Statement.SQL.String(), tx.Statement.Vars...).Scan(&steps).Error)
		for _, step := range steps {
			plans = append(plans, step.Detail)
		}
	}))
	_, err := s.Expired(context.Background(), time.Now(), 100)
	require.NoError(t, err)
	plan := strings.Join(plans, "\n")
	require.Contains(t, plan, "SEARCH lpwan_pending_acks USING INDEX idx_lpwan_pending_acks_deadline_at (deadline_at<?)")
	require.Contains(t, plan, "USING INDEX idx_lpwan_pending_acks_retry")
}

func TestSweepRecoversAcknowledgementWithoutReportRedelivery(t *testing.T) {
	r := newAckRig(t)
	ctx := context.Background()
	store := newDBPending(t)
	r.f.pending = store
	p := r.seed(t, func(p *Pending) { p.DeadlineAt = r.now.Add(time.Second) })
	require.NoError(t, store.Add(ctx, p))
	r.resp.fail = errors.New("broker down")
	rep := report("ack", true)
	rep.FCntDown = 0 // zero is also a valid frame counter
	require.False(t, r.deliver(t, rep, 1).acked)
	held, err := store.Lookup(ctx, p.Tenant, p.QueueItemID)
	require.NoError(t, err)
	require.True(t, held.DeadlineAt.After(r.now.Add(time.Hour)), "an old pod must not time out this row")

	// A different replica sweeps after even the last expected redelivery.
	other := newAckRig(t)
	other.f.pending = store
	other.now = r.now.Add(time.Hour)
	// More timeouts than one batch, even in another tenant, must not
	// displace a device's answer. Fill only the spare slot, oldest first.
	other.f.opts.SweepBatch = 2
	for i, item := range []string{"oldest", "middle", "newest"} {
		require.NoError(t, store.Add(ctx, Pending{Tenant: "other", QueueItemID: item, CommandToken: item,
			DeadlineAt: r.now.Add(time.Duration(i) * time.Minute)}))
	}
	other.f.Sweep(ctx)
	require.Len(t, other.resp.envs, 2)
	got := other.resp.envs[0]
	require.True(t, got.Success)
	require.Equal(t, "oldest", other.resp.envs[1].CommandToken)
	require.Equal(t, p.DispatchNonce, got.DispatchNonce)
	require.JSONEq(t, `{"stage":"acknowledged","queueItemId":"`+itemID+`","fCntDown":0}`, *got.Payload)
	_, err = store.Lookup(ctx, p.Tenant, p.QueueItemID)
	require.ErrorIs(t, err, ErrNoPending)
}

func TestRecordedAckFencesPreviouslyListedV116Sweeper(t *testing.T) {
	checkV116Claim(t, false)
}

func TestV116ClaimRemainsFencedAcrossRepeatedAckPublicationFailures(t *testing.T) {
	checkV116Claim(t, true)
}

func checkV116Claim(t *testing.T, failSweep bool) {
	t.Helper()
	r := newAckRig(t)
	ctx := context.Background()
	s := newDBPending(t)
	r.f.pending = s
	p := r.seed(t, func(p *Pending) { p.DeadlineAt = r.now.Add(-time.Minute) })
	require.NoError(t, s.Add(ctx, p))

	// v1.16 lists before the acknowledgement and claims by ID much later.
	var listed []LpwanPendingAck
	require.NoError(t, s.db(ctx, p.Tenant).
		Where("deadline_at <= ? AND (settling_until IS NULL OR settling_until <= ?)", r.now.UTC(), r.now.UTC()).
		Order("deadline_at ASC").Limit(1).Find(&listed).Error)
	require.Len(t, listed, 1)
	r.resp.fail = errors.New("broker down")
	rep := report("ack", true)
	rep.FCntDown = 37
	require.False(t, r.deliver(t, rep, 1).acked)
	r.now = r.now.Add(SettleLease + time.Second)
	if failSweep {
		// Reclaim without a fresh counter, fail to publish again, then let
		// even that second lease expire before the old pod tries its claim.
		r.f.Sweep(ctx)
		require.Equal(t, 2, r.m.get(AckResponseFail))
		r.now = r.now.Add(SettleLease + time.Second)
	}
	id := listed[0].ID
	res := s.db(ctx, p.Tenant).Model(&LpwanPendingAck{ID: id}).
		Where("id = ? AND (settling_until IS NULL OR settling_until <= ?)", id, r.now.UTC()).
		Update("settling_until", r.now.Add(SettleLease).UTC().Truncate(time.Microsecond))
	require.NoError(t, res.Error)
	require.Zero(t, res.RowsAffected, "v1.16 would publish a timeout")

	other := newAckRig(t)
	other.now = r.now
	other.f.pending = s
	other.f.Sweep(ctx)
	require.Len(t, other.resp.envs, 1)
	got := other.resp.envs[0]
	require.True(t, got.Success)
	require.Equal(t, p.DispatchNonce, got.DispatchNonce)
	require.JSONEq(t, `{"stage":"acknowledged","queueItemId":"`+itemID+`","fCntDown":37}`, *got.Payload)
	_, err := s.Lookup(ctx, p.Tenant, itemID)
	require.ErrorIs(t, err, ErrNoPending)
}

// Interpose only between the feed's last read and the real conditional write.
type racingPending struct {
	*DBPending
	beforeSave func(*Pending, time.Time)
	saved      bool
}

func (s *racingPending) RecordUnsent(ctx context.Context, p *Pending, token time.Time) (bool, error) {
	s.beforeSave(p, token)
	saved, err := s.DBPending.RecordUnsent(ctx, p, token)
	s.saved = saved
	return saved, err
}

func TestDBRecordUnsentLosesToConcurrentTransmission(t *testing.T) {
	for _, race := range []string{"transmitted", "superseded"} {
		t.Run(race, func(t *testing.T) {
			ctx := context.Background()
			r := newAckRig(t)
			dsn := filepath.Join(t.TempDir(), "pending.db")
			store := newDBPendingAt(t, dsn)
			otherDB, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
			require.NoError(t, err)
			pool, err := otherDB.DB()
			require.NoError(t, err)
			defer pool.Close()
			require.NoError(t, rdb.RegisterTenantScoping(otherDB))
			other := NewDBPending(&rdb.RdbManager{Database: otherDB})
			p := r.seedTTS(t)
			require.NoError(t, store.Add(ctx, p))
			s := &racingPending{DBPending: store}
			r.f.pending = s
			s.beforeSave = func(row *Pending, token time.Time) {
				if race == "transmitted" {
					require.NoError(t, other.MarkTransmitted(ctx, row.Tenant, row.ID, r.now))
					return
				}
				next, won, err := other.Claim(ctx, row, token, SettleLease, nil)
				require.NoError(t, err)
				require.True(t, won)
				require.True(t, next.After(token))
			}
			a := r.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 1)
			require.False(t, s.saved, "stale settler persisted UNSENT")
			require.Equal(t, 1, r.m.get(AckContended))
			require.False(t, a.acked)
			require.Empty(t, r.resp.envs)
			got, err := store.Lookup(ctx, p.Tenant, p.QueueItemID)
			require.NoError(t, err)
			require.False(t, got.Unsent)
			if race == "transmitted" {
				require.NotNil(t, got.TransmittedAt)
				require.True(t, got.TransmittedAt.Equal(r.now))
			}
		})
	}
}

func TestUnsentRetryFencesOldClaimsAndChecksTransmission(t *testing.T) {
	ctx := context.Background()
	s := newDBPending(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, s.Add(ctx, Pending{Tenant: "acme", QueueItemID: itemID, DeadlineAt: now}))
	p, err := s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)
	first, won, err := s.Claim(ctx, p, now, SettleLease, nil)
	require.NoError(t, err)
	require.True(t, won)
	saved, err := s.RecordUnsent(ctx, &Pending{ID: p.ID, Tenant: "other"}, first)
	require.NoError(t, err)
	require.False(t, saved)
	saved, err = s.RecordUnsent(ctx, p, first)
	require.NoError(t, err)
	require.True(t, saved)

	// The old claim predicate must lose even with a pre-failure snapshot.
	_, won, err = s.Claim(ctx, p, first, SettleLease, nil)
	require.NoError(t, err)
	require.False(t, won)
	due, err := s.Expired(ctx, first, 1)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.True(t, due[0].Unsent)
	require.NoError(t, s.MarkTransmitted(ctx, p.Tenant, p.ID, first))
	second, won, err := s.Claim(ctx, &due[0], first, SettleLease, nil)
	require.NoError(t, err)
	require.True(t, won)
	require.NotNil(t, due[0].TransmittedAt, "a late transmission must veto a safe retry")
	require.NoError(t, s.Delete(ctx, p.Tenant, p.ID, first))
	_, err = s.Lookup(ctx, p.Tenant, itemID)
	require.NoError(t, err)
	require.NoError(t, s.Delete(ctx, p.Tenant, p.ID, second))
	_, err = s.Lookup(ctx, p.Tenant, itemID)
	require.ErrorIs(t, err, ErrNoPending)
}

func TestTheStoreRoundTripsAndIsolatesTenants(t *testing.T) {
	s := newDBPending(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	p := Pending{Tenant: "acme", Integration: "cs1", DeviceToken: "dev-1", DevEUI: "0102030405060708",
		CommandToken: "cmd-1", DispatchNonce: "n1", QueueItemID: itemID, DeadlineAt: now.Add(time.Hour)}
	require.NoError(t, s.Add(ctx, p))

	got, err := s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)
	require.Equal(t, "n1", got.DispatchNonce)
	require.Equal(t, "cmd-1", got.CommandToken)
	require.Nil(t, got.TransmittedAt)

	_, err = s.Lookup(ctx, "other", itemID)
	require.ErrorIs(t, err, ErrNoPending, "the same queue item id in another tenant is not this downlink")
	_, err = s.Lookup(ctx, "acme", "6e0a6c1e-6a1c-4f38-9d2b-0c7a2b7d9f22")
	require.ErrorIs(t, err, ErrNoPending)

	// (tenant, queue item id) is unique.
	require.Error(t, s.Add(ctx, p))
	// ...but another tenant may hold the same id.
	p2 := p
	p2.Tenant = "other"
	require.NoError(t, s.Add(ctx, p2))

	first := now.Add(time.Minute)
	require.NoError(t, s.MarkTransmitted(ctx, "acme", got.ID, first))
	require.NoError(t, s.MarkTransmitted(ctx, "acme", got.ID, first.Add(time.Hour)))
	got, err = s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)
	require.NotNil(t, got.TransmittedAt)
	require.True(t, got.TransmittedAt.Equal(first), "the first transmission report wins")

	// A delete needs the lease: without it, or in the wrong tenant, nothing is removed.
	tok, won, err := s.Claim(ctx, got, now, time.Minute, nil)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, s.Delete(ctx, "other", got.ID, tok))
	require.NoError(t, s.Delete(ctx, "acme", got.ID, tok.Add(time.Second)))
	_, err = s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)
	require.NoError(t, s.Delete(ctx, "acme", got.ID, tok))
	_, err = s.Lookup(ctx, "acme", itemID)
	require.ErrorIs(t, err, ErrNoPending)
	require.NoError(t, s.Delete(ctx, "acme", got.ID, tok), "deleting what is gone is not an error")
}

func TestExpiredIsCrossTenantAndBoundedAndOrdered(t *testing.T) {
	s := newDBPending(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	add := func(tenant, item string, deadline time.Time) {
		require.NoError(t, s.Add(ctx, Pending{Tenant: tenant, Integration: "cs1", DeviceToken: "d", DevEUI: "0102030405060708",
			CommandToken: "c-" + item, DispatchNonce: "n", QueueItemID: item, DeadlineAt: deadline}))
	}
	add("acme", "i-late", now.Add(time.Hour))
	add("acme", "i-2", now.Add(-time.Minute))
	add("other", "i-1", now.Add(-time.Hour))
	add("other", "i-3", now)

	due, err := s.Expired(ctx, now, 10)
	require.NoError(t, err)
	var items []string
	for _, d := range due {
		items = append(items, d.QueueItemID)
	}
	require.Equal(t, []string{"i-1", "i-2", "i-3"}, items, "overdue across tenants, oldest first, the future one excluded")

	due, err = s.Expired(ctx, now, 2)
	require.NoError(t, err)
	require.Len(t, due, 2)
}

func TestClaimIsAtomicAndExpiresAndHidesTheRecordFromTheSweep(t *testing.T) {
	s := newDBPending(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	require.NoError(t, s.Add(ctx, Pending{Tenant: "acme", Integration: "cs1", DeviceToken: "d", DevEUI: "0102030405060708",
		CommandToken: "c", DispatchNonce: "n", QueueItemID: itemID, DeadlineAt: now.Add(-time.Minute)}))
	p, err := s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)

	tok1, won, err := s.Claim(ctx, p, now, time.Minute, nil)
	require.NoError(t, err)
	require.True(t, won)
	_, won, err = s.Claim(ctx, p, now.Add(30*time.Second), time.Minute, nil)
	require.NoError(t, err)
	require.False(t, won, "a second settler cannot take a held record")
	due, err := s.Expired(ctx, now.Add(30*time.Second), 10)
	require.NoError(t, err)
	require.Empty(t, due, "a held record is not offered to the sweep")

	_, won, err = s.Claim(ctx, &Pending{Tenant: "other", ID: p.ID}, now.Add(2*time.Minute), time.Minute, nil)
	require.NoError(t, err)
	require.False(t, won, "another tenant cannot claim it")
	tok2, won, err := s.Claim(ctx, p, now.Add(2*time.Minute), time.Minute, nil)
	require.NoError(t, err)
	require.True(t, won, "an expired lease can be taken again")

	// The first settler, overtaken after its lease expired, deletes nothing; the holder does.
	require.NoError(t, s.Delete(ctx, "acme", p.ID, tok1))
	_, err = s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err, "a settler that no longer holds the lease must not delete the record")
	require.NoError(t, s.Delete(ctx, "acme", p.ID, tok2))
	_, err = s.Lookup(ctx, "acme", itemID)
	require.ErrorIs(t, err, ErrNoPending)
}

func TestDeleteGoneRemovesALeasedRowOfThatTenantOnly(t *testing.T) {
	s := newDBPending(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	for _, tenant := range []string{"acme", "other"} {
		require.NoError(t, s.Add(ctx, Pending{Tenant: tenant, Integration: "cs1", DeviceToken: "d", DevEUI: "0102030405060708",
			CommandToken: "c", DispatchNonce: "n", QueueItemID: itemID, DeadlineAt: now}))
	}
	got, err := s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)
	_, won, err := s.Claim(ctx, got, now, time.Minute, nil)
	require.NoError(t, err)
	require.True(t, won)

	// Another tenant naming this row's id deletes nothing: the delete is tenant-scoped.
	require.NoError(t, s.DeleteGone(ctx, "other", got.ID))
	_, err = s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err, "a delete from another tenant removed this tenant's row")

	require.NoError(t, s.DeleteGone(ctx, "acme", got.ID), "a lease is not needed")
	require.NoError(t, s.DeleteGone(ctx, "acme", got.ID), "deleting one already gone is not an error")
	_, err = s.Lookup(ctx, "acme", itemID)
	require.ErrorIs(t, err, ErrNoPending)
	_, err = s.Lookup(ctx, "other", itemID)
	require.NoError(t, err, "another tenant's row was deleted")
}

func TestADeviceRefRoundTripsAndAChirpStackRowHasNone(t *testing.T) {
	s := newDBPending(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	require.NoError(t, s.Add(ctx, Pending{Tenant: "acme", Integration: "tts1", DeviceToken: "d", DeviceRef: "app1/dev1",
		CommandToken: "c", DispatchNonce: "n", QueueItemID: "dc:0123456789abcdef0123456789abcdef", DeadlineAt: now}))
	require.NoError(t, s.Add(ctx, Pending{Tenant: "acme", Integration: "cs1", DeviceToken: "d", DevEUI: "0102030405060708",
		CommandToken: "c2", DispatchNonce: "n", QueueItemID: itemID, DeadlineAt: now}))
	tts, err := s.Lookup(ctx, "acme", "dc:0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	require.Equal(t, "app1/dev1", tts.DeviceRef)
	require.Empty(t, tts.DevEUI)
	cs, err := s.Lookup(ctx, "acme", itemID)
	require.NoError(t, err)
	require.Empty(t, cs.DeviceRef)
	require.Equal(t, "0102030405060708", cs.DevEUI)
}
