// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

// The enforcing PostgreSQL tests of the floor and verdict passes. An enforcing
// build stores nothing for a tenant without its released owner, which only the
// claimsfixture build can make.
package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresFloorSyncSkipsBusyTenant(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchfloorscale")
	ctx := context.Background()
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, command_control_floors`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies
(tenant_id, requested, effective, revision, activation_epoch)
VALUES ('busy', 'ENFORCE', 'ENFORCE', 3, 17), ('other', 'ENFORCE', 'ENFORCE', 3, 17)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO command_control_floors
(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at)
SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() - interval '1 minute' FROM control_admission_policies`).Error)
	scaleJournal(t, api)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	now := time.Now().UTC()
	api.ControlEvidence = releasedFloors(t, heldClockReader{clock: &now})
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM command_control_floors WHERE tenant_id = 'busy' FOR SHARE").Error)
	var cursor controlFloorScan
	api.syncControlFloors(ctx, 0, &cursor)
	var synced []string
	require.NoError(t, db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Pluck("tenant_id", &synced).Error)
	require.Equal(t, []string{"other"}, synced)
	require.NoError(t, lock.Rollback().Error)
	api.syncControlFloors(ctx, 0, &cursor)
	var busy commandControlFloor
	require.NoError(t, db.Where("tenant_id = 'busy'").Take(&busy).Error)
	require.True(t, readinessFloorCurrent(busy, now))
}

// The batch cannot see a first insert that is still uncommitted, so it waits for it. A
// statement that lapses during that wait certifies nothing, and costs no other tenant. The
// same holds for the retry of a single row after the statement for the page failed.
func TestPostgresFloorEvidenceLapsesInTheUpsertWait(t *testing.T) {
	for _, single := range []bool{false, true} {
		t.Run(fmt.Sprintf("single row %v", single), func(t *testing.T) {
			f := newLapseFixture(t)
			f.releaseReader(t)
			f.api.floorLockWait = 10 * time.Second
			ctx, stop := context.WithTimeout(core.WithSystemContext(context.Background()), 30*time.Second)
			defer stop()
			observed := func() (all []floorObservation) {
				for _, tenant := range []string{"acme", "peer"} {
					obs, err := f.api.readFloorObservation(core.WithTenant(ctx, tenant), f.reader)
					require.NoError(t, err)
					all = append(all, obs)
				}
				return all
			}
			type upsert struct {
				rows int
				acme bool
				ok   bool
			}
			var upserts []upsert
			failed := false
			require.NoError(t, f.api.ControlJournal.WithFloorRefresh(ctx, 0, func(tx *gorm.DB) error {
				create := tx.Callback().Create()
				if err := create.Before("gorm:create").Register("test:fail_page", func(tx *gorm.DB) {
					if rows, ok := tx.Statement.ReflectValue.Interface().([]commandControlFloor); ok && single && !failed && len(rows) == 2 {
						failed = true
						_ = tx.AddError(errors.New("the page is refused"))
					}
				}); err != nil {
					return err
				}
				return create.After("gorm:create").Register("test:upserts", func(tx *gorm.DB) {
					rows := tx.Statement.ReflectValue.Interface().([]commandControlFloor)
					upserts = append(upserts, upsert{len(rows), rows[0].TenantId == "acme", tx.Error == nil})
				})
			}))
			require.NoError(t, f.lapseDuringTheWait(t, func() error {
				return f.api.ControlJournal.WithFloorRefresh(ctx, 0, func(tx *gorm.DB) error {
					return f.api.writeFloorBatch(ctx, tx, 0, observed())
				})
			}))
			rows := 2
			if single {
				rows = 1
				require.True(t, failed)
			}
			require.Contains(t, upserts, upsert{rows, true, true}, "PostgreSQL never accepted the row that waited")
			require.Equal(t, upsert{1, false, true}, upserts[len(upserts)-1], "the page was not stored again without the lapsed row")
			f.requireBrokersRow(t)
			var peers int64
			require.NoError(t, f.db.Model(&commandControlFloor{}).Where("tenant_id = 'peer' AND synced_at IS NOT NULL").Count(&peers).Error)
			require.EqualValues(t, 1, peers)
		})
	}
}

// A broker fact is stored alone, and its evidence can lapse in the same wait.
func TestPostgresSingleFloorEvidenceLapsesInTheUpsertWait(t *testing.T) {
	f := newLapseFixture(t)
	f.releaseReader(t)
	stored := 0
	db := f.api.ControlJournal.EvidenceDB(core.WithTenant(context.Background(), "acme"), f.api.RDB.EvidencePlacementOf(core.WithTenant(context.Background(), "acme")))
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:stored", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_control_floors" && tx.Error == nil {
			stored++
		}
	}))
	ctx, stop := context.WithTimeout(core.WithTenant(context.Background(), "acme"), 30*time.Second)
	defer stop()
	require.ErrorIs(t, f.lapseDuringTheWait(t, func() error {
		f.release(t, "acme")
		return f.api.ObserveControlFloor(f.reader.withProof(ctx, "acme"), f.reader.facts["acme"])
	}), errControlDeferred)
	require.Equal(t, 1, stored, "PostgreSQL never accepted the row that waited")
	f.requireBrokersRow(t)
}

// Locked floors, two uncommitted first inserts, and a free floor fill the page
// before a healthy tenant. Rotation reaches that tenant on a later pass, and
// the free floor beside the blocked writes is refreshed.
func TestPostgresBusyFloorsCannotStarveATenant(t *testing.T) {
	const n = dispatchFloorPage + 1
	api, _, db := floorReplicas(t, "dcdispatchfloorbusy", n)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	healthy := fmt.Sprintf("floor-%03d", n)
	const beside, blocked = "floor-064", 2 // floor-001 and floor-002
	require.NoError(t, db.Exec(`INSERT INTO command_control_floors
		(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at, synced_at)
		SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() - interval '1 hour', now() - interval '1 hour'
		FROM control_admission_policies WHERE tenant_id > 'floor-002'`).Error)
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM command_control_floors WHERE tenant_id NOT IN ? FOR SHARE", []string{beside, healthy}).Error)
	require.NoError(t, lock.Exec(`INSERT INTO command_control_floors
		(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at)
		SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() FROM control_admission_policies WHERE tenant_id <= 'floor-002'`).Error)
	// Two reads at a time use up the first pass within the page.
	var reads atomic.Int64
	api.ControlEvidence = releasedFloors(t, floorCounter(new(sync.Map), func(context.Context) { reads.Add(1); time.Sleep(20 * time.Millisecond) }))
	served := func(tenant string) bool {
		var floor commandControlFloor
		require.NoError(t, db.Where("tenant_id = ?", tenant).Take(&floor).Error)
		return time.Since(floor.ObservedAt) < 30*time.Second
	}
	var scan controlFloorScan
	passes := 0
	// A pass moves the round on by at least one tenant, so the healthy tenant has its turn within
	// one pass per tenant however slowly the reads run. A pass leaves the cursor where it found
	// it in exactly one case: it went all the way round. The tenants that were not refreshed a
	// moment ago are few by then, because the passes before stored the rest, and the last of them
	// is the one the cursor started on. So an unmoved cursor is allowed only after the round has
	// already come back to the start once (a pass ended below where it began), and only for a pass
	// that read someone. A scan that never moves fails at its first pass; a slow runner only needs
	// more passes, and the bound on them, with both tenants served, is the starvation check. The
	// free floor beside the blocked writes is waited for as well as the healthy tenant: a pass
	// that runs out of time rolls its page back, and its tenants wait for the round to come back.
	wrapped := false
	for ; passes < n && !(served(healthy) && served(beside)); passes++ {
		before, readsBefore := scan.enforcing, reads.Load()
		err := api.syncEnforcingFloors(t.Context(), 0, &scan)
		if scan.enforcing == before {
			require.True(t, wrapped, "pass %d did not move the round on before it came back to the start (returned %v)", passes+1, err)
			require.Greater(t, reads.Load(), readsBefore, "pass %d moved nowhere and read no one (returned %v)", passes+1, err)
		}
		wrapped = wrapped || scan.enforcing < before
	}
	require.True(t, served(healthy), "the healthy tenant was never served")
	require.Greater(t, passes, 1, "one pass served the healthy tenant, so the test did not exercise rotation")
	require.True(t, served(beside), "the first inserts took their page with them")
	var stored int64
	require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id <= 'floor-002'").Count(&stored).Error)
	require.Zero(t, stored, "the first %d inserts are still uncommitted", blocked)
}

// A batch of first inserts fails while another transaction holds some of them. The
// pass has time for a retry of every row, so the healthy insert must commit in one
// pass even if it is retried last.
func TestPostgresWaitingInsertsCannotStarveATenant(t *testing.T) {
	const n = 9 // Eight contenders cost one batch lock wait and up to eight individual waits.
	api, _, db := floorReplicas(t, "dcdispatchfloorwait", n)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	healthy := fmt.Sprintf("floor-%03d", n)
	broker := db.Begin()
	require.NoError(t, broker.Error)
	defer broker.Rollback()
	require.NoError(t, broker.Exec(`INSERT INTO command_control_floors
		(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at)
		SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() FROM control_admission_policies WHERE tenant_id < ?`, healthy).Error)
	api.ControlEvidence = releasedFloors(t, floorCounter(new(sync.Map), nil))
	var scan controlFloorScan
	// The pass has 500 ms, and the refused waits are the cost of the contenders, so a pass that
	// ran out of time on a slow runner leaves the rest overdue. The worker takes them up on its
	// next tick from the same cursor, and the test runs the passes it would, a few at most.
	// Starvation, the healthy insert never getting its turn, fails all of them.
	var stored []string
	for pass := 0; pass < 3 && len(stored) == 0; pass++ {
		if err := api.syncEnforcingFloors(t.Context(), 0, &scan); err != nil {
			require.ErrorContains(t, err, "deadline exceeded", "only the pass's own time may end it")
		}
		require.NoError(t, db.Model(&commandControlFloor{}).Pluck("tenant_id", &stored).Error)
	}
	require.Equal(t, []string{healthy}, stored)
}

// A floor that another replica has claimed is left to it, and is due again once released.
func TestPostgresFloorClaimBelongsToOneReplica(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchfloorclaim")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, command_control_floors`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies
		(tenant_id, requested, effective, revision, activation_epoch)
		VALUES ('claimed', 'ENFORCE', 'ENFORCE', 3, 17), ('free', 'ENFORCE', 'ENFORCE', 3, 17)`).Error)
	scaleJournal(t, api)
	now := time.Now().UTC()
	api.ControlEvidence = releasedFloors(t, heldClockReader{clock: &now})
	pass := func() []string {
		t.Helper()
		var scan controlFloorScan
		require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
		var synced []string
		require.NoError(t, db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Order("tenant_id").Pluck("tenant_id", &synced).Error)
		return synced
	}
	peer := db.Begin()
	require.NoError(t, peer.Error)
	defer peer.Rollback()
	require.NoError(t, peer.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dispatch-floor/claimed', 0))").Error)
	require.Equal(t, []string{"free"}, pass())
	require.NoError(t, peer.Rollback().Error)
	require.Equal(t, []string{"claimed", "free"}, pass())
}

func TestPostgresVerdictTailAfter512Stalls(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcdispatchverdicttail")
	for i := range 512 {
		scaleCommands(t, replicas[0], fmt.Sprintf("0-%04d", i), 1, CommandQueued)
	}
	healthy := scaleCommands(t, replicas[0], "acme", 1, CommandQueued)[0]
	enforceVerdictReplicas(t, db, replicas)
	tenants := []string{"acme"}
	for i := range 512 {
		tenants = append(tenants, fmt.Sprintf("0-%04d", i))
	}
	releaseTenants(t, replicas, tenants...)
	checkVerdictTail(t, 512, healthy, replicas...)
}

// Two replicas run the priority pass over the same tenants at the same moment. The first
// question of each waits for the other's, so the passes do overlap. A command that one
// replica is asking about is never asked about by the other, and none is left out.
func TestPostgresReplicasNeverAskTogether(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcdispatchverdictrace")
	first := replicas[0]
	const tenants, each = 4, 3
	for i := range tenants {
		// Enqueued before the tenant is enforced, so no admission is needed.
		scaleCommands(t, first, fmt.Sprintf("race-%d", i), each, CommandQueued)
	}
	enforceVerdictReplicas(t, db, replicas)
	releaseTenants(t, replicas, "race-0", "race-1", "race-2", "race-3")
	var mu sync.Mutex
	asking := make(map[string]bool)
	var together []string
	arrived := make(chan struct{}, len(replicas))
	both := make(chan struct{})
	go func() {
		for range replicas {
			<-arrived
		}
		close(both)
	}()
	for _, api := range replicas {
		var once sync.Once
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			tenant, _ := core.TenantFromContext(ctx)
			mu.Lock()
			for _, device := range devices {
				key := tenant + "/" + device
				if asking[key] {
					together = append(together, key)
				}
				asking[key] = true
			}
			mu.Unlock()
			defer func() {
				mu.Lock()
				defer mu.Unlock()
				for _, device := range devices {
					delete(asking, tenant+"/"+device)
				}
			}()
			once.Do(func() { arrived <- struct{}{} })
			select {
			case <-both:
			case <-ctx.Done(): // The turn ended first. The next pass asks again.
				return ControlEvidenceAnswer{}, ctx.Err()
			}
			answer := ControlEvidenceAnswer{Decisions: make(map[string]control.Decision)}
			for _, device := range devices {
				now := time.Now().UTC().Truncate(time.Microsecond)
				v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(time.Minute), Generation: 7, CoverageEpoch: 4,
					Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
				stampReadinessDecision(&v)
				answer.Decisions[device] = v.Decision
			}
			return answer, nil
		})
	}
	require.Eventually(t, func() bool {
		var passes sync.WaitGroup
		for _, api := range replicas {
			var scan dispatchScan
			passes.Go(func() { api.syncEnforcingVerdicts(t.Context(), 0, &scan, []string{CommandQueued.String()}) })
		}
		passes.Wait()
		var stored int64
		err := db.Model(&commandControlVerdict{}).
			Where("activation_epoch = 17 AND policy_revision = 3 AND decision::jsonb->>'Result' = 'ADMITTED'").Count(&stored).Error
		return err == nil && stored == tenants*each
	}, 30*time.Second, 50*time.Millisecond, "a replica skipped work that its peer did not do")
	select {
	case <-both:
	default:
		t.Fatal("the replicas never overlapped")
	}
	require.Empty(t, together, "two replicas asked about one command at the same time")

	// A failed read leaves a verdict that still holds, and replaces one that has lapsed.
	// This replica's clock stands still, and it has no turn to keep.
	now := time.Now().UTC().Truncate(time.Microsecond)
	first.dispatchNow = func() time.Time { return now }
	first.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{}, errors.New("unavailable")
	})
	var ids []uint
	require.NoError(t, db.Model(&Command{}).Where("tenant_id = 'race-0'").Pluck("id", &ids).Error)
	for _, c := range []struct {
		expiry  time.Time
		unknown int64
	}{{now.Add(time.Microsecond), 0}, {now, each}} {
		require.NoError(t, db.Exec(`UPDATE command_control_verdicts SET decision = jsonb_set(decision::jsonb, '{Result}', '"ADMITTED"'),
			read_at = ?, refresh_after = ? WHERE tenant_id = 'race-0'`, now.Add(-time.Second), c.expiry).Error)
		asked, _ := first.syncDispatchTenant(core.WithTenant(t.Context(), "race-0"), 0, ids, now, &failedTurns{})
		require.Len(t, asked, 1)
		var unknown int64
		require.NoError(t, db.Model(&commandControlVerdict{}).Where("tenant_id = 'race-0' AND decision::jsonb->>'Result' = 'UNKNOWN'").Count(&unknown).Error)
		require.Equal(t, c.unknown, unknown, "verdicts that lapse at %s, read at %s", c.expiry, now)
	}
}

// Two replicas run the floor pass at once, and no floor is read twice.
func TestPostgresFloorReplicasRace(t *testing.T) {
	t.Run("a peer passes while one replica reads", func(t *testing.T) {
		const n = 6
		first, second, db := floorReplicas(t, "dcdispatchfloorrace", n)
		// On a slow machine the peer's pass can outlast the read. Then start again.
		for attempt := 0; ; attempt++ {
			require.Less(t, attempt, 20, "the peer's pass always outlasted one read")
			require.NoError(t, db.Exec("TRUNCATE command_control_floors").Error)
			var reads sync.Map
			var once sync.Once
			var peerErr error
			second.ControlEvidence = releasedFloors(t, floorCounter(&reads, nil))
			first.ControlEvidence = releasedFloors(t, floorCounter(&reads, func(context.Context) {
				// The whole pass of the peer happens inside this replica's first read.
				once.Do(func() {
					var scan controlFloorScan
					peerErr = second.syncEnforcingFloors(t.Context(), 0, &scan)
				})
			}))
			var scan controlFloorScan
			err := first.syncEnforcingFloors(t.Context(), 0, &scan)
			require.NoError(t, peerErr)
			var stored int64
			require.NoError(t, db.Model(&commandControlFloor{}).Count(&stored).Error)
			if err != nil || stored != n {
				continue
			}
			requireEachFloorReadOnce(t, db, &reads, n)
			return
		}
	})
	t.Run("a replica claims what its peer has just done", func(t *testing.T) {
		const n = 6
		first, second, db := floorReplicas(t, "dcdispatchfloorrace", n)
		var reads sync.Map
		first.ControlEvidence, second.ControlEvidence = releasedFloors(t, floorCounter(&reads, nil)), releasedFloors(t, floorCounter(&reads, nil))
		// The second replica has ranked its work. The first does all of it before the
		// second asks for its claims, so those succeed.
		ranked, done := false, false
		store := func(tx *gorm.DB) {
			sql := tx.Statement.SQL.String()
			if strings.Contains(sql, "control_admission_policies") {
				ranked = true
			}
			if ranked && !done && strings.Contains(sql, "pg_try_advisory_xact_lock") {
				done = true
				var scan controlFloorScan
				require.NoError(t, first.syncEnforcingFloors(t.Context(), 0, &scan))
			}
		}
		require.NoError(t, second.ControlJournal.WithFloorRefresh(t.Context(), 0, func(tx *gorm.DB) error {
			return tx.Callback().Row().Before("gorm:row").Register("test:peer_first", store)
		}))
		var scan controlFloorScan
		require.NoError(t, second.syncEnforcingFloors(t.Context(), 0, &scan))
		require.True(t, done, "the replicas never met")
		requireEachFloorReadOnce(t, db, &reads, n)
	})
	t.Run("free running", func(t *testing.T) {
		const n = 3 * dispatchFloorPage
		first, second, db := floorReplicas(t, "dcdispatchfloorrace", n)
		var reads sync.Map
		var passes sync.WaitGroup
		start := make(chan struct{})
		for _, api := range []*Api{first, second} {
			api.ControlEvidence = releasedFloors(t, floorCounter(&reads, nil))
			passes.Go(func() {
				<-start
				var scan controlFloorScan
				_ = api.syncEnforcingFloors(t.Context(), 0, &scan)
			})
		}
		close(start)
		passes.Wait()
		reads.Range(func(tenant, count any) bool {
			require.EqualValues(t, 1, count.(*atomic.Int32).Load(), "reads of %s", tenant)
			return true
		})
		require.Eventually(t, func() bool {
			var scan controlFloorScan
			_ = first.syncEnforcingFloors(t.Context(), 0, &scan)
			var stored int64
			err := db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Count(&stored).Error
			return err == nil && stored == n
		}, 30*time.Second, 10*time.Millisecond)
	})
}

// A campaign never gets a usable answer. Stagger the two shard workers
// one tick apart. Run the peer inside the first claim on every subsequent
// tick. The tail must be read again even after it has a verdict and the
// entire prefix is still missing.
func TestPostgresVerdictCampaignRefresh(t *testing.T) {
	replicas, db, tail := verdictCampaign(t, "dcverdictrefresh", dispatchFloorCapacity)
	now := time.Now().UTC().Truncate(time.Microsecond)
	var scans [2]dispatchScan
	var reads [2]int
	var overlap bool
	pass := func(i int) { replicas[i].syncEnforcingVerdicts(t.Context(), 0, &scans[i], allActive) }
	for i, api := range replicas {
		api.dispatchBudget = time.Minute // The nested pass runs under the first claim.
		api.controlEvidenceCallTimeout = api.dispatchBudget
		api.dispatchNow = func() time.Time { return now }
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			if i == 0 && overlap {
				overlap = false
				pass(1)
			}
			if devices[0] != tail.DeviceToken {
				return ControlEvidenceAnswer{}, nil
			}
			reads[i]++
			v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(dispatchVerdictFreshness), Generation: 7, CoverageEpoch: 4,
				Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
			stampReadinessDecision(&v)
			return ControlEvidenceAnswer{Decisions: map[string]control.Decision{tail.DeviceToken: v.Decision}}, nil
		})
	}
	pass(0)
	require.Zero(t, reads)
	for tick := 1; tick <= 4; tick++ {
		now = now.Add(dispatchFloorInterval)
		overlap = true
		pass(0)
		require.False(t, overlap)
		var stored []commandControlVerdict
		require.NoError(t, db.Find(&stored).Error)
		require.Len(t, stored, 1, "tick %d", tick)
		v := stored[0]
		require.Equal(t, tail.ID, v.CommandId)
		require.Equal(t, control.OutcomeAdmitted, v.Decision.Result)
		require.Equal(t, now, v.ReadAt.UTC(), "tick %d reused an earlier read", tick)
		require.Equal(t, now.Add(dispatchVerdictFreshness), v.RefreshAfter.UTC())
	}
	require.Equal(t, [2]int{2, 2}, reads)
}

// Interrupt every first turn. Discovery saw the whole campaign, but
// each pass must yield just one key and retry the unfinished suffix.
func TestPostgresVerdictCampaignCut(t *testing.T) {
	replicas, _, _ := verdictCampaign(t, "dcverdictcut", 2*dispatchFloorPage)
	api := replicas[0]
	api.dispatchBudget = time.Minute
	var scan dispatchScan
	var starts []string
	for range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
			starts = append(starts, devices[0])
			cancel()
			return ControlEvidenceAnswer{}, context.Canceled
		})
		api.syncEnforcingVerdicts(ctx, 0, &scan, allActive)
		cancel()
	}
	require.Equal(t, []string{"lamp-1", "lamp-2", "lamp-3"}, starts)
}

func TestPostgresProposalControlAdmission(t *testing.T) {
	api := newPostgresApiOn(t, "dcproposalcontrol")
	require.NoError(t, api.RDB.DB(core.WithSystemContext(t.Context())).Exec(`TRUNCATE agent_proposals, commands,
 command_control_floors, control_activation_identities, control_activation_releases, control_activation_stages,
 control_admission_policies, purged_tenants CASCADE`).Error)
	api.CommandProposalsEnabled = true
	api.AgentDecider = &fixedCommandDecider{}
	api.ProposalTargets = fixedCommandTargets{}
	api.KillFeed = NewKillFeed(0, nil)
	api.KillFeed.Beat(time.Now())
	ctx := core.WithTenant(context.Background(), "acme")
	exerciseProposalControlAdmission(t, &commandRig{api: api, ctx: ctx})
}

func TestFinishOwnPG(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcfinishown", "first", "late")
	api := f.API
	api.Dispatch = f.DispatchStore
	s := api.shadow
	s.boot = cj.ShadowBoot{BootID: "holder", PodUID: "pod"}
	s.keyID = "key"
	require.NoError(t, sys.Exec("TRUNCATE command_shadow_boots CASCADE").Error)
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: s.boot, NodeName: "node", ProcessKeyID: s.boot.BootID, StartedAt: time.Now()}).Error)
	reserve := func(i int) {
		f.request = requests[i]
		f.request.Certificate.Producer.PodUID = "pod"
		f.request.Certificate.Producer.KeyID = "key"
		f.request.Certificate.Producer.Release = "old"
		f.reserve(t)
	}
	state := func(i int) h.AttemptState {
		r, err := storedAttempt(f.db, requests[i].Body.Binding)
		require.NoError(t, err)
		return r.State
	}
	ctx, leave, err := api.enterShadowSend(f.ctx, true)
	require.NoError(t, err)
	reserve(0)
	t.Run("open", func(t *testing.T) {
		require.Error(t, api.finishTenant(f.ctx, "acme"))
		require.Equal(t, h.Reserved, state(0))
	})
	ShadowPublishFailed(ctx, messaging.PublishBarrier{})
	leave()
	t.Run("barrier", func(t *testing.T) {
		require.Error(t, api.finishTenant(f.ctx, "acme"))
		require.Equal(t, h.Reserved, state(0))
	})
	// Simulate a clean connection in the remaining schedules.
	s.count("acme").pending = nil
	t.Run("off", func(t *testing.T) {
		var after string
		api.finishTurn(t.Context(), 0, &after)
		require.Equal(t, h.Reserved, state(0))
	})
	r, err := storedAttempt(f.db, requests[0].Body.Binding)
	require.NoError(t, err)
	proof, err := s.ownDrain(f.ctx, []dispatchReservation{r})
	require.NoError(t, err)
	require.NotZero(t, proof.digest)
	r.Attempt.Holder.Release = "new"
	renewed, err := s.ownDrain(f.ctx, []dispatchReservation{r})
	require.NoError(t, err)
	require.Equal(t, proof.digest, renewed.digest)
	r.ReservationID = uuid.NewString()
	other, err := s.ownDrain(f.ctx, []dispatchReservation{r})
	require.NoError(t, err)
	require.NotEqual(t, proof.digest, other.digest)

	var started bool
	require.NoError(t, f.db.Callback().Query().After("gorm:query").Register("test:late_send", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]dispatchReservation); !ok || started {
			return
		}
		started = true
		_, exit, err := api.enterShadowSend(f.ctx, true)
		require.NoError(t, err)
		defer exit()
		reserve(1)
	}))
	t.Cleanup(func() { require.NoError(t, f.db.Callback().Query().Remove("test:late_send")) })
	require.NoError(t, api.finishTenant(f.ctx, "acme"))
	require.True(t, started)
	require.Equal(t, h.NotSent, state(0))
	require.Equal(t, h.Reserved, state(1), "new reservation spent by an earlier proof")
	api.Dispatch = nil
	require.Error(t, api.stopShadowSends(t.Context(), true))
	var boot shadowBoot
	require.NoError(t, sys.Take(&boot).Error, "RESERVED still pins the boot")
	api.Dispatch = f.DispatchStore
	require.NoError(t, api.stopShadowSends(t.Context(), true))
	require.Equal(t, h.NotSent, state(1))
	require.ErrorIs(t, sys.Take(&shadowBoot{}).Error, gorm.ErrRecordNotFound)
}
