// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var allActive = []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String(), CommandSent.String()}

// enforceLike gives a tenant everything that the fixture gave acme.
func enforceLike(t *testing.T, api *Api, tenant string) {
	t.Helper()
	from := api.RDB.DB(core.WithTenant(t.Context(), "acme"))
	to := api.RDB.DB(core.WithTenant(t.Context(), tenant))
	var identity commandIdentity
	require.NoError(t, from.Take(&identity).Error)
	identity.TenantId = tenant
	require.NoError(t, to.Create(&identity).Error)
	var release commandRelease
	require.NoError(t, from.Take(&release).Error)
	release.TenantId = tenant
	require.NoError(t, to.Create(&release).Error)
	var floor commandControlFloor
	require.NoError(t, from.Take(&floor).Error)
	floor.TenantId = tenant
	require.NoError(t, to.Create(&floor).Error)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(t.Context())).Exec(
		"INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 'ENFORCE', 3, 17)", tenant).Error)
}

type askedFor struct {
	tenant, point string
	devices       int
}

// askReader records each question. One that stalls answers nothing until its time is up.
type askReader struct {
	ControlEvidenceReader
	stalled func(tenant, point string) bool
	asked   *[]askedFor
}

func (r askReader) ReadControlEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	tenant, _ := core.TenantFromContext(ctx)
	*r.asked = append(*r.asked, askedFor{tenant, point, len(devices)})
	if r.stalled != nil && r.stalled(tenant, point) {
		<-ctx.Done()
		return ControlEvidenceAnswer{}, ctx.Err()
	}
	return r.ControlEvidenceReader.ReadControlEvidence(ctx, devices, point, effect)
}

func TestEnforcingVerdictsShareATurnPerTenant(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	const each = dispatchFloorPage + 6
	tenants := []string{"acme", "bolt", "coil"}
	for _, tenant := range tenants {
		if tenant != "acme" {
			enforceLike(t, api, tenant)
		}
		scaleCommands(t, api, tenant, each, CommandParked)
	}
	scaleJournal(t, api)
	var asked []askedFor
	api.ControlEvidence = askReader{ControlEvidenceReader: api.ControlEvidence, asked: &asked}
	// Only the order is under test here, so one pass runs with no deadline that could end it.
	// The tests of slow stores and stalled reads below cover what a deadline does.
	api.dispatchBudget = time.Hour
	var scan dispatchScan
	api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
	require.Equal(t, []askedFor{
		{"acme", "dim", dispatchFloorPage}, {"bolt", "dim", dispatchFloorPage}, {"coil", "dim", dispatchFloorPage},
		{"acme", "dim", 6}, {"bolt", "dim", 6}, {"coil", "dim", 6},
	}, asked, "every tenant takes a page before any takes a second turn")
	var stored int64
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Model(&commandControlVerdict{}).Count(&stored).Error)
	require.EqualValues(t, each*len(tenants), stored)
	require.Empty(t, scan.questions.at, "a tenant with much to store has not failed")
}

// A turn that ends while it stores verdicts has made progress. The rest
// of its page gets another turn. A tenant that can store nothing has failed.
func TestASlowStoreIsNoFailedTurn(t *testing.T) {
	for _, stuck := range []bool{false, true} {
		t.Run(fmt.Sprint("stuck ", stuck), func(t *testing.T) {
			api, _ := commandActivationFixture(t)
			scaleCommands(t, api, "acme", dispatchFloorPage, CommandParked)
			scaleJournal(t, api)
			var asked []askedFor
			api.ControlEvidence = askReader{ControlEvidenceReader: api.ControlEvidence, asked: &asked}
			saves := 0
			require.NoError(t, api.RDB.Database.Callback().Raw().Before("gorm:raw").Register("test:slow_store", func(tx *gorm.DB) {
				if !strings.Contains(tx.Statement.SQL.String(), "INSERT INTO command_control_verdicts") {
					return
				}
				// The second save of each turn outlasts it.
				if saves++; stuck || saves%2 == 0 {
					<-tx.Statement.Context.Done()
					_ = tx.AddError(tx.Statement.Context.Err())
				}
			}))
			var scan dispatchScan
			turns := 0
			for range 5 {
				asked = nil
				api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
				turns = max(turns, len(asked))
				if stuck == (len(scan.questions.at) != 0) && (stuck || turns > 1) {
					break
				}
			}
			if stuck {
				require.NotEmpty(t, scan.questions.at)
				require.Equal(t, 1, turns)
				return
			}
			require.Equal(t, "acme", scan.enforcing)
			require.Empty(t, scan.questions.at)
			require.Greater(t, turns, 1, "the rest of the page had no second turn")
		})
	}
}

func TestStalledTenantsCannotStarveAVerdict(t *testing.T) {
	for _, stalled := range []int{4, 9} {
		t.Run(fmt.Sprint(stalled, " stalled"), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkStalledTenants(t, stalled)
			})
		})
	}
}

func checkStalledTenants(t *testing.T, stalled int) {
	t.Helper()
	api, _ := commandActivationFixture(t)
	for i := range stalled {
		tenant := fmt.Sprintf("0-%04d", i)
		enforceLike(t, api, tenant)
		scaleCommands(t, api, tenant, 1, CommandParked)
	}
	// Last by age and by ID, so every stalled tenant is ranked ahead of it at first.
	healthy := scaleCommands(t, api, "acme", 1, CommandParked)[0]
	scaleJournal(t, api)
	var asked []askedFor
	api.ControlEvidence = askReader{ControlEvidenceReader: api.ControlEvidence, asked: &asked,
		stalled: func(tenant, _ string) bool { return tenant != "acme" }}
	var scan dispatchScan
	// Four stalled turns use up a whole tick (each has a quarter of it), so on the first tick
	// the healthy tenant is asked, if at all, at the very instant the tick's time ends, and
	// whether the tick's context has noticed by then is a race. The stalled tenants being first
	// is what matters, so judge the order: when the healthy tenant is asked, every stalled one
	// has been asked before it. A turn cut off at that instant stores nothing and leads the next tick.
	var verdict commandControlVerdict
	stored := func() error {
		return api.RDB.DB(core.WithTenant(t.Context(), "acme")).Where("command_id = ?", healthy.ID).Take(&verdict).Error
	}
	seen := make(map[string]bool)
	for tick := 1; tick <= stalled+1; tick++ {
		asked = nil
		api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
		if i := slices.IndexFunc(asked, func(a askedFor) bool { return a.tenant == "acme" }); i >= 0 {
			for _, a := range asked[:i] {
				seen[a.tenant] = true
			}
			require.Len(t, seen, stalled, "the healthy tenant was asked before every stalled one had been (tick %d)", tick)
			if stored() != nil {
				asked = nil
				api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
				require.NotEmpty(t, asked)
				require.Equal(t, "acme", asked[0].tenant, "a cut turn goes first on the next tick")
			}
			break
		}
		for _, a := range asked {
			seen[a.tenant] = true
		}
	}
	require.NoError(t, stored())
	require.Equal(t, control.OutcomeAdmitted, verdict.Decision.Result)
}

func TestStalledQuestionCannotStarveItsTenant(t *testing.T) {
	for _, stuck := range []int{1, 5 * dispatchFloorPage} {
		t.Run(fmt.Sprint(stuck, " stuck"), func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			cmds := make([]Command, stuck+1)
			for i := range cmds {
				cmds[i] = Command{DeviceToken: fmt.Sprintf("lamp-%d", i), Name: "stuck", Status: CommandParked.String(),
					ControlKind: sql.NullString{String: string(control.KindDirect), Valid: true}}
				cmds[i].Token = fmt.Sprintf("cmd-%d", i)
			}
			cmds[stuck].Name = "dim"
			require.NoError(t, api.RDB.DB(ctx).CreateInBatches(withOriginClass(cmds), 100).Error)
			scaleJournal(t, api)
			var asked []askedFor
			api.ControlEvidence = askReader{ControlEvidenceReader: api.ControlEvidence, asked: &asked,
				stalled: func(_, point string) bool { return point == "stuck" }}
			var scan dispatchScan
			for range 2 {
				api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
			}
			require.Contains(t, asked, askedFor{"acme", "dim", 1})
			count := 0
			for _, a := range asked {
				if a.point == "stuck" {
					count++
				}
			}
			require.LessOrEqual(t, count, 2, "a stalled question was asked again in the same pass")
		})
	}
}

func TestFailedTurnsRank(t *testing.T) {
	var f failedTurns
	order := func(keys ...string) []string {
		slices.SortStableFunc(keys, f.rank(keys))
		return keys
	}
	f.next()
	require.Equal(t, []string{"b", "a"}, order("b", "a"), "equal ranks keep the order given")
	f.record("a", true)
	f.record("a", false)
	require.True(t, f.failedNow("a"), "another page of the same tick does not clear a failure")
	f.next()
	f.record("b", true)
	require.Equal(t, []string{"c", "a", "b"}, order("b", "a", "c"), "failures go last, the longest waiting first")
	for range failedTurnWait {
		f.next()
	}
	require.Equal(t, []string{"a", "c", "b"}, order("b", "a", "c"), "a failure that waited too long goes first")
	f.record("a", true)
	require.Equal(t, []string{"c", "b", "a"}, order("b", "a", "c"))
	f.record("b", false)
	f.next()
	f.record("a", false)
	require.Empty(t, f.at, "an answer clears the failure")
	f.record("gone", true)
	for range failedTurnMemory + 1 {
		f.next()
	}
	require.Empty(t, f.at, "a tenant that went away is forgotten")
}

// Even a turn spent waiting for the database advances the tenant cursor.
func TestATurnThatNeverAsksStillAdvances(t *testing.T) {
	api, _ := commandActivationFixture(t)
	scaleCommands(t, api, "acme", 1, CommandParked)
	scaleJournal(t, api)
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:wait", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]Command); ok {
			<-tx.Statement.Context.Done()
			_ = tx.AddError(tx.Statement.Context.Err())
		}
	}))
	var asked []askedFor
	api.ControlEvidence = askReader{ControlEvidenceReader: api.ControlEvidence, asked: &asked}
	var scan dispatchScan
	api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
	require.Empty(t, asked)
	require.Equal(t, "acme", scan.enforcing)
}

func TestLocatorsReturnOnlyWhatNeedsARefresh(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	cmd := scaleCommands(t, api, "acme", 1, CommandParked)[0]
	db := api.RDB.DB(ctx)
	keep := verdictKeep(time.Now())
	epoch, rev := int64(17), int64(3)
	for _, c := range []struct {
		name, change string
		due          bool
	}{
		{"fresh", "", false},
		{"lapses before the next visit", "UPDATE command_control_verdicts SET refresh_after = read_at", true},
		{"status", "UPDATE commands SET status = 'SENT'", true},
		{"nonce", "UPDATE commands SET dispatch_nonce = 'next'", true},
		{"placement", "UPDATE command_control_verdicts SET placement_epoch = 1", true},
		{"incarnation", "UPDATE command_control_verdicts SET incarnation = 1", true},
		{"activation", "UPDATE command_control_verdicts SET activation_epoch = 16", true},
		{"revision", "UPDATE command_control_verdicts SET policy_revision = 2", true},
		{"floor generation", "UPDATE command_control_floors SET generation = 8", true},
		{"floor coverage", "UPDATE command_control_floors SET coverage_epoch = 5", true},
		{"floor source", "UPDATE command_control_floors SET source_epoch = 1", true},
		{"floor not synced", "UPDATE command_control_verdicts SET status = 'x'; UPDATE command_control_floors SET synced_at = NULL", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.NoError(t, db.Exec("DELETE FROM command_control_verdicts").Error)
			require.NoError(t, db.Create(&commandControlVerdict{TenantId: "acme", CommandId: cmd.ID, Token: cmd.Token, Status: cmd.Status,
				Generation: 7, CoverageEpoch: 4, ActivationEpoch: &epoch, PolicyRevision: &rev,
				ReadAt: keep.Add(-time.Minute), RefreshAfter: keep.Add(time.Millisecond)}).Error)
			var before commandControlFloor
			require.NoError(t, db.Take(&before).Error)
			if c.change != "" {
				require.NoError(t, db.Exec(c.change).Error)
			}
			page, err := api.ControlJournal.EnforcingDispatchLocators(t.Context(), 0, "", 10, allActive, keep)
			require.NoError(t, err)
			require.Equal(t, c.due, len(page) == 1, "%v", page)
			require.NoError(t, db.Exec("UPDATE commands SET status = 'PARKED', dispatch_nonce = NULL").Error)
			require.NoError(t, db.Exec("UPDATE command_control_floors SET generation = 7, coverage_epoch = 4, source_epoch = 0, synced_at = ?", before.SyncedAt).Error)
		})
	}
}

// A peer stores a verdict while this replica's read fails. The failure must not replace it
// before it lapses. A SHADOW tenant keeps the rule that v1.18 pods apply to the same rows.
func TestFailedReadKeepsAPeersVerdict(t *testing.T) {
	for _, mode := range []control.Mode{control.ModeEnforce, control.ModeShadow} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkFailedReadKeepsPeerVerdict(t, mode)
			})
		})
	}
}

func checkFailedReadKeepsPeerVerdict(t *testing.T, mode control.Mode) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	if mode == control.ModeShadow {
		require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandIdentity{}).Error)
		require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandRelease{}).Error)
		require.NoError(t, db.Exec("UPDATE control_admission_policies SET requested='SHADOW', effective='SHADOW', activation_epoch=NULL").Error)
	}
	cmd := scaleCommands(t, api, "acme", 1, CommandParked)[0]
	scaleJournal(t, api)
	api.dispatchNow = func() time.Time { return time.Now().UTC() } // SQLite compares times as text.
	peer := NewApi(api.RDB)
	peer.commandBoundary, peer.ControlJournal, peer.ControlEvidence = api.commandBoundary, api.ControlJournal, api.ControlEvidence
	peer.dispatchNow = api.dispatchNow
	result := func() control.Outcome {
		var v commandControlVerdict
		require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&v).Error)
		return v.Decision.Result
	}
	api.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
		var scan dispatchScan
		peer.syncDispatchEvidence(t.Context(), 0, &scan)
		require.Equal(t, control.OutcomeAdmitted, result())
		// Make the failed observation newer than the peer's one-second verdict.
		time.Sleep(time.Millisecond)
		return ControlEvidenceAnswer{}, errors.New("unavailable")
	})
	var scan dispatchScan
	api.syncDispatchEvidence(t.Context(), 0, &scan)
	if mode == control.ModeShadow {
		require.Equal(t, control.OutcomeUnknown, result())
		return
	}
	require.Equal(t, control.OutcomeAdmitted, result())
	require.NotEmpty(t, scan.questions.at)
	// Once it has lapsed, the failure is the newest thing known.
	api.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{}, errors.New("unavailable")
	})
	api.dispatchNow = func() time.Time { return time.Now().UTC().Add(time.Minute) }
	api.syncEnforcingVerdicts(t.Context(), 0, &scan, allActive)
	require.Equal(t, control.OutcomeUnknown, result())
}

func TestInterruptedVerdictTurnResumesFirst(t *testing.T) {
	api, _ := commandActivationFixture(t)
	scaleJournal(t, api)
	scaleCommands(t, api, "acme", 1, CommandQueued)
	for _, tenant := range []string{"bolt", "coil"} {
		enforceLike(t, api, tenant)
		scaleCommands(t, api, tenant, 1, CommandQueued)
	}
	var scan dispatchScan
	var asked []string
	for _, end := range []string{"bolt", "bolt", "coil"} {
		ctx, cancel := context.WithCancel(t.Context())
		api.ControlEvidence = readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) {
			tenant, _ := core.TenantFromContext(ctx)
			asked = append(asked, tenant)
			if tenant == end {
				cancel()
			}
			return ControlEvidenceAnswer{}, ctx.Err()
		})
		api.syncEnforcingVerdicts(ctx, 0, &scan, allActive)
		cancel()
	}
	require.Equal(t, []string{"acme", "bolt", "bolt", "coil"}, asked)
}

// One row that cannot be stored costs neither its page nor the tenants beside it.
func TestARefusedFloorFailsAlone(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
	for _, tenant := range []string{"bad", "coil"} {
		require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)", tenant).Error)
	}
	scaleJournal(t, api)
	now := time.Now().UTC()
	api.ControlEvidence = heldClockReader{clock: &now}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:refuse", func(tx *gorm.DB) {
		v := tx.Statement.ReflectValue
		if v.Kind() != reflect.Slice {
			return
		}
		if rows, ok := v.Interface().([]commandControlFloor); ok &&
			slices.ContainsFunc(rows, func(row commandControlFloor) bool { return row.TenantId == "bad" }) {
			_ = tx.AddError(errors.New("refused"))
		}
	}))
	var scan controlFloorScan
	require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
	var synced []string
	require.NoError(t, db.Model(&commandControlFloor{}).Order("tenant_id").Pluck("tenant_id", &synced).Error)
	require.Equal(t, []string{"acme", "coil"}, synced)
	require.Equal(t, "coil", scan.enforcing)
}

// A turn that the end of the pass cut short says nothing about its tenant.
func TestATurnCutShortIsNoFailure(t *testing.T) {
	api, _ := commandActivationFixture(t)
	scaleCommands(t, api, "acme", 1, CommandParked)
	scaleJournal(t, api)
	var asked []askedFor
	// End the pass at the question itself, however slow the machine is.
	ctx, end := context.WithCancel(t.Context())
	defer end()
	api.ControlEvidence = askReader{ControlEvidenceReader: api.ControlEvidence, asked: &asked,
		stalled: func(string, string) bool { end(); return true }}
	var scan dispatchScan
	api.syncEnforcingVerdicts(ctx, 0, &scan, allActive)
	require.NotEmpty(t, asked)
	require.Equal(t, "acme", scan.enforcing)
	require.Empty(t, scan.questions.at)
}

// A page whose transaction is lost leaves the next page its turn.
func TestALostFloorPageCostsNoOtherPage(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
	for i := range dispatchFloorPage {
		require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)",
			fmt.Sprintf("a-%02d", i)).Error)
	}
	scaleJournal(t, api)
	now := time.Now().UTC()
	api.ControlEvidence = heldClockReader{clock: &now}
	lost := false
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:lose", func(tx *gorm.DB) {
		rows, ok := tx.Statement.ReflectValue.Interface().([]commandControlFloor)
		if ok && rows[0].TenantId != "acme" {
			lost = true
			_, _ = tx.Statement.ConnPool.ExecContext(t.Context(), "ROLLBACK")
			_ = tx.AddError(errors.New("connection lost"))
		}
	}))
	var scan controlFloorScan
	require.Error(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
	require.True(t, lost)
	require.Equal(t, "acme", scan.enforcing)
	var synced []string
	require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id = 'acme'").Pluck("tenant_id", &synced).Error)
	require.Len(t, synced, 1, "acme is alone on the second page")
}

// End the pass on the first stalled read, as if discovery and that turn used
// all the time. This exercises the one-turn lower bound without sleeping for
// 512 deadlines. On Postgres, let three unanswered reads finish before
// interrupting the fourth, and run the peer inside the first claim.
func checkVerdictTail(t *testing.T, stalled int, healthy Command, replicas ...*Api) {
	t.Helper()
	scans := make([]dispatchScan, len(replicas))
	// Every pass here ends on the cancel below, never on its budget. The budget only has
	// to be out of reach: a turn gets a quarter of it, and a turn that a stalled store
	// uses up moves on without a read, so its tenant would be missing from seen.
	// It also keeps the first claim through the nested pass.
	for _, api := range replicas {
		api.dispatchBudget = 4 * time.Minute
	}
	seen := make(map[string]bool)
	var held string
	var pass func(int)
	pass = func(i int) {
		api := replicas[i]
		reads := 0
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			tenant, _ := core.TenantFromContext(ctx)
			seen[tenant] = true
			if tenant != healthy.TenantId {
				reads++
				if i == 1 {
					require.NotEqual(t, held, tenant, "peer repeated a claimed read")
				} else if len(replicas) == 2 && reads == 1 {
					held = tenant
					pass(1)
				}
				if len(replicas) == 2 && reads < 4 {
					return ControlEvidenceAnswer{}, nil // No usable observation.
				}
				cancel()
				return ControlEvidenceAnswer{}, context.DeadlineExceeded
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(time.Minute), Generation: 7, CoverageEpoch: 4,
				Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
			stampReadinessDecision(&v)
			return ControlEvidenceAnswer{Decisions: map[string]control.Decision{devices[0]: v.Decision}}, nil
		})
		api.syncEnforcingVerdicts(ctx, 0, &scans[i], allActive)
	}
	for range stalled + 1 {
		pass(0)
		if seen[healthy.TenantId] {
			break
		}
	}
	require.True(t, seen[healthy.TenantId], "after %d passes only %d tenants had a turn", stalled+1, len(seen))
	require.Len(t, seen, stalled+1, "the healthy tenant was last in a full rotation")
	var verdict commandControlVerdict
	db := replicas[0].RDB.DB(core.WithTenant(t.Context(), healthy.TenantId))
	require.NoError(t, db.Where("command_id = ?", healthy.ID).Take(&verdict).Error)
	require.Equal(t, control.OutcomeAdmitted, verdict.Decision.Result)
	require.NotNil(t, verdict.ActivationEpoch)
	require.Equal(t, int64(17), *verdict.ActivationEpoch)
}

func TestVerdictTailAfter512Stalls(t *testing.T) {
	api, _ := commandActivationFixture(t)
	stalled := 512
	if raceEnabled {
		stalled = 128 // Still more than two pages of tenants; 512 take five minutes under the detector.
	}
	for i := range stalled {
		tenant := fmt.Sprintf("0-%04d", i)
		enforceLike(t, api, tenant)
		scaleCommands(t, api, tenant, 1, CommandParked)
	}
	healthy := scaleCommands(t, api, "acme", 1, CommandParked)[0]
	scaleJournal(t, api)
	checkVerdictTail(t, stalled, healthy, api)
}
