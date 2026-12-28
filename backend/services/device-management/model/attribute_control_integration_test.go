// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const attributeJournalTestReadBudget = 5 * time.Second

func enablePGAttributeJournal(t testing.TB, api *Api) *controljournal.Journal {
	t.Helper()
	// Give both the snapshot and its post-commit generation check time for real I/O.
	api.attributeControlReadBudgetForTest = attributeJournalTestReadBudget
	journal := controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	api.ControlJournal = journal
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, journal.Close(ctx))
		require.NoError(t, api.CloseCommandEvidence())
	})
	return journal
}

func requireReadyAttributePrefetch(t *testing.T) {
	t.Helper()
	attributeControlPrefetchHook = func(ready <-chan struct{}) {
		select {
		case <-ready:
		case <-time.After(attributeJournalTestReadBudget):
			t.Fatal("the isolated prefetch did not finish")
		}
	}
	t.Cleanup(func() { attributeControlPrefetchHook = nil })
}

// A direct SHARED write is recorded with a decided SHADOW verdict, not UNKNOWN /
// WRITE_BOUNDARY_UNVERIFIED because the capture did not wait for its own prefetch. The verdict is
// admission's: the holder's own write over its hold is ADMITTED, another person's is
// MANUAL_OVER_HOLD. Production ordering throughout: a test hook that waits masks a missed prefetch.
func TestAttributeJournalDirectSharedOnPostgres(t *testing.T) {
	for _, holder := range []string{"", "tester", "colleague"} {
		t.Run(fmt.Sprintf("holder=%q", holder), func(t *testing.T) {
			api, ctx, tenant := controlPG(t)
			want, token := control.OutcomeAdmitted, ""
			if holder != "" {
				holderCtx := auth.WithClaims(core.WithTenant(ctx, tenant),
					&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: holder})
				hold, err := api.PlaceControlHold(holderCtx, pgDeviceHold("d-humid"))
				require.NoError(t, err)
				if holder != "tester" {
					want, token = control.OutcomeManualOverHold, hold.Token
				}
			}
			enablePGAttributeJournal(t, api)
			const writes = 10
			for i := range writes {
				setSharedClimate(t, api, ctx, "d-humid", fmt.Sprintf("value-%d", i))
			}
			rows := finishAttributeJournal(t, api, ctx)
			require.Len(t, rows, writes)
			counts := make(map[string]int)
			for _, row := range rows {
				require.Equal(t, control.ModeShadow, row.Mode)
				require.Equal(t, control.ActionContinue, row.Action)
				require.Equal(t, controljournal.BaselineCommitted, row.Baseline)
				require.Equal(t, control.KindDirect, row.Kind)
				require.Equal(t, control.ClassManual, row.Class)
				require.Equal(t, attributeStampFor(ctx).Writer, row.Writer)
				counts[fmt.Sprintf("%s/%s/%s", row.Decision.Result, row.Decision.Reason, row.Decision.ClaimToken)]++
			}
			require.Equal(t, map[string]int{fmt.Sprintf("%s/%s/%s", want, control.ReasonNone, token): writes}, counts)

			// The locked admission path, reading the same claims under its own locks, decides the
			// same effect alike.
			id, err := api.ResolveEntityToken(ctx, "device", "d-humid")
			require.NoError(t, err)
			require.NoError(t, api.runDeviceAttributeTx(ctx, "parity", func(tx *gorm.DB) error {
				require.NoError(t, lockAttributeOwnerTx(ctx, tx, "device", id))
				capture, err := api.lockedAttributeControl(tx, id, control.Activation{PolicyStamp: control.PolicyStamp{Tenant: tenant}})
				require.NoError(t, err)
				locked := capture.decision(id, "climate", control.Effect{Kind: control.KindDirect, Stamp: attributeStampFor(ctx)})
				require.Equal(t, want, locked.Result, "%+v", locked)
				require.Equal(t, token, locked.ClaimToken)
				return nil
			}))
		})
	}
}

// A direct write joins a slow evidence read BEFORE its transaction, so the wait holds no device or
// attribute lock: a second write to the same device, arriving while the first is still waiting for
// its evidence, commits first. Joined inside the transaction, the second would queue behind the
// first's locks until its budget ran out.
func TestAttributeEvidenceWaitHoldsNoLockOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	enablePGAttributeJournal(t, api)
	release := make(chan struct{})
	var parked atomic.Bool
	reading := make(chan struct{})
	attributeControlReadHook = func() {
		if parked.CompareAndSwap(false, true) {
			close(reading)
			<-release
		}
	}
	t.Cleanup(func() { attributeControlReadHook = nil })

	first := make(chan error, 1)
	go func() {
		climate := "first"
		_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "d-humid",
			Scope: string(AttributeScopeShared), AttrKey: "climate", ValueType: string(AttributeValueString), Value: &climate})
		first <- err
	}()
	<-reading
	setSharedClimate(t, api, ctx, "d-humid", "second")
	select {
	case err := <-first:
		t.Fatalf("the first write finished before the second (%v): its evidence wait held the device", err)
	default:
	}
	close(release)
	require.NoError(t, <-first)
	rows := finishAttributeJournal(t, api, ctx)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, control.OutcomeAdmitted, row.Decision.Result, "%+v", row.Decision)
	}
}

func TestAttributeJournalConfigurationPathsOnPostgres(t *testing.T) {
	for _, evidence := range []bool{false, true} {
		t.Run(fmt.Sprintf("evidence=%t", evidence), func(t *testing.T) {
			api := NewApi(newPostgresRdbManager(t))
			ctx := attributeTestTenant(fmt.Sprintf("attrs5-%d", time.Now().UnixNano()))
			d := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}, {Key: "other", ValueType: "STRING"}})
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "src", DeviceTypeToken: "sensor"})
			require.NoError(t, err)
			declareFacet(t, api, ctx, "k", "STRING")
			setShared(t, api, ctx, "src", "k", AttributeValueString, "copy")
			setShared(t, api, ctx, "src", "other", AttributeValueString, "uncovered")
			setShared(t, api, ctx, d.Token, "k", AttributeValueString, "restore")
			initial := desiredOf(t, api, ctx, d.Token).Revision
			initialCount := len(revisionsOf(t, api, ctx, d.Token))
			hold := pgDeviceHold(d.Token)
			hold.Points = []control.Point{{Kind: control.PointKey, Name: "k"}}
			_, err = api.PlaceControlHold(ctx, hold)
			require.NoError(t, err)

			if evidence {
				enablePGAttributeJournal(t, api)
				requireReadyAttributePrefetch(t)
			}
			setShared(t, api, ctx, d.Token, "k", AttributeValueString, "set")
			_, err = api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: d.Token,
				Scope: "SERVER", AttrKey: "k", ValueType: "STRING", Value: sptr("server")})
			require.NoError(t, err)
			removed, err := api.DeleteEntityAttribute(ctx, "device", d.Token, "SHARED", "k")
			require.NoError(t, err)
			require.True(t, removed)
			removed, err = api.DeleteEntityAttribute(ctx, "device", d.Token, "SHARED", "missing")
			require.NoError(t, err)
			require.False(t, removed)
			generation, exists, err := attributeGeneration(api.RDB.DB(ctx), d.ID, "SHARED", "missing")
			require.NoError(t, err)
			require.True(t, exists)
			require.Positive(t, generation)

			restored, err := api.RestoreDeviceConfiguration(ctx, d.Token, initial)
			require.NoError(t, err)
			require.JSONEq(t, `{"k":"restore"}`, restored.Desired.Document)
			copied, err := api.CopyDeviceConfiguration(ctx, "src", d.Token, nil)
			require.NoError(t, err)
			same, err := api.CopyDeviceConfiguration(ctx, "src", d.Token, nil)
			require.NoError(t, err)
			require.Equal(t, copied.Desired.Revision, same.Desired.Revision)
			input := []*FacetValueImportRow{{MemberType: "device", Token: d.Token, Key: "k", Value: "import"}}
			preview, err := api.ImportFacetValues(ctx, input, true)
			require.NoError(t, err)
			require.Equal(t, []string{"SET"}, facetOutcomes(preview))
			imported, err := api.ImportFacetValues(ctx, input, false)
			require.NoError(t, err)
			require.Equal(t, facetOutcomes(preview), facetOutcomes(imported))
			require.JSONEq(t, `{"k":"import","other":"uncovered"}`, desiredOf(t, api, ctx, d.Token).Document)
			require.Len(t, revisionsOf(t, api, ctx, d.Token), initialCount+5)
			if evidence {
				rows := finishAttributeJournal(t, api, ctx)
				require.Len(t, rows, 7)
				for _, row := range rows {
					require.Contains(t, row.EffectID, "/SHARED/")
					require.Equal(t, control.KindDirect, row.Kind)
					require.Equal(t, control.ActionContinue, row.Action)
					if row.Point == "k" {
						require.NotEqual(t, control.OutcomeUnknown, row.Decision.Result)
					} else {
						require.Equal(t, control.OutcomeAdmitted, row.Decision.Result)
					}
				}
			}
		})
	}
}

func startS5Forward(t testing.TB, api *Api, ctx context.Context, device, token string) (*FleetOperation, FleetOperationLine) {
	t.Helper()
	req := setReq(token, device)
	req.ConfigSet.Key, req.ConfigSet.Value = "k", sptr(token)
	op, err := api.CreateFleetOperation(ctx, req, "creator")
	require.NoError(t, err)
	cleanupFleetTestOperation(t, api, ctx, op.Token)
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	var line FleetOperationLine
	require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&line).Error)
	return op, line
}

func s5Lease(op *FleetOperation) FleetLease {
	return FleetLease{Epoch: op.ExecutionEpoch, Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}
}

func TestAttributeJournalHoldBracketsFleetPostingOnPostgres(t *testing.T) {
	for _, order := range []string{"hold-first", "overlap", "overlap-claimed", "before-lock", "post-first", "held-group"} {
		t.Run(order, func(t *testing.T) {
			f := newReversalPG(t)
			dev := f.devs[0]
			setShared(t, f.api, f.ctx, dev.Token, "k", AttributeValueString, "before")
			if order == "held-group" {
				setSharedClimate(t, f.api, f.ctx, dev.Token, "arid")
				publishAridGroup(t, f.api, f.ctx, "arid")
			}
			hold := pgDeviceHold(dev.Token)
			if order == "held-group" {
				hold = pgGroupHold("arid", 1)
				hold.Points[0].Name = "k"
			}
			place := func() {
				_, err := f.api.PlaceControlHold(f.ctx, hold)
				require.NoError(t, err)
			}

			if order == "hold-first" || order == "held-group" {
				place()
			} else if order == "overlap-claimed" || order == "before-lock" {
				// A released hold leaves a claim head, so the line reads before its transaction.
				prior, err := f.api.PlaceControlHold(f.ctx, hold)
				require.NoError(t, err)
				_, err = f.api.ReleaseControlHold(f.ctx, prior.Token)
				require.NoError(t, err)
			}
			enablePGAttributeJournal(t, f.api)
			requireReadyAttributePrefetch(t)
			op, line := startS5Forward(t, f.api, f.ctx, dev.Token, "post")
			if order == "before-lock" {
				// The hold commits after the read finished and before the line takes any lock.
				attributeControlPrefetchHook = func(ready <-chan struct{}) {
					<-ready
					place()
				}
			}
			if order == "overlap" || order == "overlap-claimed" {
				// The read is complete before this hook. A device hold can commit
				// while K_dev is held, but it cannot become the captured decision.
				fleetEffectHook = place
				t.Cleanup(func() { fleetEffectHook = nil })
			}
			result, err := f.api.PostFleetLine(f.ctx, op.ID, line.ID, s5Lease(op))
			fleetEffectHook = nil
			require.NoError(t, err)
			require.Equal(t, FleetPosted, result.Outcome)
			require.Empty(t, result.Code)
			require.Equal(t, FleetPostingPosted, f.line(t, op, 1).Posting)
			require.NotEqual(t, "before", *f.k(t, dev))
			f.finish(t, op)
			if order == "post-first" {
				require.NoError(t, f.api.FlushControlObservations(f.ctx))
				place()
			}
			rows := finishAttributeJournal(t, f.api, f.ctx)
			require.Len(t, rows, 1)
			require.Equal(t, fmt.Sprintf("fleet/%d", line.ID), rows[0].EffectID)
			require.Equal(t, control.KindBulk, rows[0].Kind)
			require.Equal(t, control.ActionContinue, rows[0].Action)
			switch order {
			case "hold-first", "held-group":
				require.Equal(t, control.OutcomeWouldRefuse, rows[0].Decision.Result)
				require.Equal(t, control.ReasonControlHold, rows[0].Decision.Reason)
			case "overlap", "overlap-claimed", "before-lock":
				require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
				require.Equal(t, control.ReasonGenerationRaced, rows[0].Decision.Reason)
			case "post-first":
				require.Equal(t, control.OutcomeAdmitted, rows[0].Decision.Result)
			}
		})
	}
}

// Without a claim head, or without time for the budget, a line keeps the read that its transaction
// starts and never waits for: it takes no turn in the queue and records the same reasons as before.
func TestFleetEvidenceWithoutPrereadOnPostgres(t *testing.T) {
	for scenario, want := range map[string]control.Reason{
		"never held, busy slots": control.ReasonClaimStoreUnavailable,
		"held, short lease":      control.ReasonBudgetExhausted,
	} {
		t.Run(scenario, func(t *testing.T) {
			f := newReversalPG(t)
			enablePGAttributeJournal(t, f.api)
			op, line := startS5Forward(t, f.api, f.ctx, f.devs[0].Token, "post")
			lease := s5Lease(op)
			if want == control.ReasonBudgetExhausted {
				_, err := f.api.PlaceControlHold(f.ctx, pgDeviceHold(f.devs[0].Token))
				require.NoError(t, err)
				lease.Deadline = time.Now().Add(attributeJournalTestReadBudget)
			} else {
				defer holdBoth(t, &f.api.commandEvidence)()
			}
			busy, waited := slotCount("busy"), slotCount("waited")
			result, err := f.api.PostFleetLine(f.ctx, op.ID, line.ID, lease)
			require.NoError(t, err)
			require.Equal(t, FleetPosted, result.Outcome)
			rows := finishAttributeJournal(t, f.api, f.ctx)
			require.Len(t, rows, 1)
			require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
			require.Equal(t, want, rows[0].Decision.Reason)
			require.Equal(t, busy, slotCount("busy"))
			require.Equal(t, waited, slotCount("waited"))
		})
	}
}

func TestFleetEvidenceContentionOnPostgres(t *testing.T) {
	for _, scenario := range []string{"slow", "busy", "timeout", "pause"} {
		t.Run(scenario, func(t *testing.T) {
			f := newReversalPG(t)
			dev := f.devs[0]
			hold, err := f.api.PlaceControlHold(f.ctx, pgDeviceHold(dev.Token))
			require.NoError(t, err)
			enablePGAttributeJournal(t, f.api)
			op, line := startS5Forward(t, f.api, f.ctx, dev.Token, "post")
			switch scenario {
			case "busy":
				free := holdBoth(t, &f.api.commandEvidence)
				defer free()
				attributeControlPrefetchHook = func(<-chan struct{}) { time.AfterFunc(10*time.Millisecond, free) }
				t.Cleanup(func() { attributeControlPrefetchHook = nil })
			case "slow":
				attributeControlReadHook = func() { time.Sleep(10 * time.Millisecond) }
				t.Cleanup(func() { attributeControlReadHook = nil })
			case "timeout":
				f.api.attributeControlReadBudgetForTest = attributeControlReadBudget
				attributeControlReadHook = func() { time.Sleep(2 * attributeControlReadBudget) }
				t.Cleanup(func() { attributeControlReadHook = nil })
			case "pause":
				reading, resume := make(chan struct{}), make(chan struct{})
				release := sync.OnceFunc(func() { close(resume) })
				defer release()
				var first atomic.Bool
				attributeControlReadHook = func() {
					if first.CompareAndSwap(false, true) {
						close(reading)
						<-resume
					}
				}
				t.Cleanup(func() { attributeControlReadHook = nil })
				done := make(chan FleetPostResult, 1)
				go func() {
					result, postErr := f.api.PostFleetLine(f.ctx, op.ID, line.ID, s5Lease(op))
					if postErr != nil {
						t.Errorf("posting: %v", postErr)
					}
					done <- result
				}()
				select {
				case <-reading:
				case result := <-done:
					t.Fatalf("post finished before the evidence read: %+v", result)
				case <-time.After(attributeJournalTestReadBudget):
					t.Fatal("no evidence read")
				}
				setShared(t, f.api, f.ctx, dev.Token, "k", AttributeValueString, "concurrent")
				_, err := f.api.PauseFleetOperation(f.ctx, op.Token, alice.Name)
				require.NoError(t, err)
				select {
				case result := <-done:
					t.Fatalf("post finished while evidence was parked: %+v", result)
				default:
				}
				release()
				require.Equal(t, FleetPostFenceRefused, (<-done).Outcome)
				require.Equal(t, FleetPostingPlanned, f.line(t, op, 1).Posting)
				require.Equal(t, "concurrent", *f.k(t, dev))
				rows := finishAttributeJournal(t, f.api, f.ctx)
				require.Len(t, rows, 1)
				require.Equal(t, control.KindDirect, rows[0].Kind)
				return
			}
			result, err := f.api.PostFleetLine(f.ctx, op.ID, line.ID, s5Lease(op))
			require.NoError(t, err)
			require.Equal(t, FleetPosted, result.Outcome)
			require.Equal(t, FleetPostingPosted, f.line(t, op, 1).Posting)
			require.Equal(t, "post", *f.k(t, dev))
			rows := finishAttributeJournal(t, f.api, f.ctx)
			require.Len(t, rows, 1)
			require.Equal(t, fmt.Sprintf("fleet/%d", line.ID), rows[0].EffectID)
			require.Equal(t, control.ActionContinue, rows[0].Action)
			if scenario == "timeout" {
				require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
				require.Equal(t, control.ReasonTimeout, rows[0].Decision.Reason)
			} else {
				require.Equal(t, control.OutcomeWouldRefuse, rows[0].Decision.Result)
				require.Equal(t, control.ReasonControlHold, rows[0].Decision.Reason)
				require.Equal(t, hold.Token, rows[0].Decision.ClaimToken)
			}
		})
	}
}

func TestAttributeJournalFleetReversalAndLosingAttemptsOnPostgres(t *testing.T) {
	f := newReversalPG(t)
	dev := f.devs[0]
	_, err := f.api.PlaceControlHold(f.ctx, pgDeviceHold(dev.Token))
	require.NoError(t, err)
	enablePGAttributeJournal(t, f.api)
	requireReadyAttributePrefetch(t)
	op, line := startS5Forward(t, f.api, f.ctx, dev.Token, "broken")
	before := f.k(t, dev)
	injected := errors.New("rollback after mutation")
	attributeBeforeCommitHook = func(*gorm.DB) error { return injected }
	t.Cleanup(func() { attributeBeforeCommitHook = nil })
	_, err = f.api.PostFleetLine(f.ctx, op.ID, line.ID, s5Lease(op))
	attributeBeforeCommitHook = nil
	require.ErrorIs(t, err, injected)
	require.Equal(t, before, f.k(t, dev))
	require.Equal(t, FleetPostingPlanned, f.line(t, op, 1).Posting)
	fleetPostHook = func(stage string, tx *gorm.DB) {
		if stage == "claim" {
			require.NoError(t, tx.Model(&FleetOperationLine{}).Where("id = ?", line.ID).
				Update("posting", FleetPostingCancelled).Error)
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	lost, err := f.api.PostFleetLine(f.ctx, op.ID, line.ID, s5Lease(op))
	fleetPostHook = nil
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, lost.Outcome)
	require.Equal(t, before, f.k(t, dev))
	require.Equal(t, FleetPostingPlanned, f.line(t, op, 1).Posting)
	_, err = f.api.AbortFleetOperation(f.ctx, op.Token, alice.Name)
	require.NoError(t, err)

	rev, results := f.reverseAndPost(t, f.ctx, revReq("orig", "undo"))
	require.Equal(t, FleetPosted, results[1].Outcome)
	f.finish(t, rev)
	require.Equal(t, "v0", *f.k(t, dev))
	rows := finishAttributeJournal(t, f.api, f.ctx)
	require.Len(t, rows, 1)
	require.Equal(t, "fleetop:undo", rows[0].Writer)
	require.Equal(t, control.KindBulk, rows[0].Kind)
	require.Equal(t, control.OutcomeWouldRefuse, rows[0].Decision.Result)
	var rollup ControlClaimEvent
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("path = ?", ControlPathFleet).Take(&rollup).Error)
	require.EqualValues(t, 1, rollup.Effects)
}

func TestAttributeJournalSaturatedReaderOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	enablePGAttributeJournal(t, api)
	for range commandEvidenceSlots {
		require.True(t, api.commandEvidence.trySlot())
		defer api.commandEvidence.releaseSlot()
	}
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	rows := finishAttributeJournal(t, api, ctx)
	require.Len(t, rows, 1)
	require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
	require.Equal(t, control.ReasonClaimStoreUnavailable, rows[0].Decision.Reason)
	require.Equal(t, control.ActionContinue, rows[0].Action)
}

func TestAttributeJournalReaderPanicOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
	require.NoError(t, err)
	enablePGAttributeJournal(t, api)
	requireReadyAttributePrefetch(t)
	group := api.RDB.EvidencePlacementOf(ctx).Group
	reader, err := api.commandEvidence.store(group, api.RDB.EvidenceStores()[group])
	require.NoError(t, err)
	// The read runs on a connection of its own, so the panic is planted on the statement, not the pool.
	require.NoError(t, reader.Callback().Raw().Before("gorm:raw").Register("test:panic_reader",
		func(*gorm.DB) { panic("attribute reader panic") }))
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	rows := finishAttributeJournal(t, api, ctx)
	require.Len(t, rows, 1)
	require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
	require.Equal(t, control.ReasonReaderPanic, rows[0].Decision.Reason)
	require.Equal(t, control.ActionContinue, rows[0].Action)
}

func TestAttributeJournalExpiredLeaseAndMovedCoverageOnPostgres(t *testing.T) {
	t.Run("lease deadline", func(t *testing.T) {
		api, ctx, _ := controlPG(t)
		hold, err := api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
		require.NoError(t, err)
		// Keep the head steady while the already-captured lease expires.
		until := fleetPGNow(t, api.RDB.DB(ctx)).Add(time.Second)
		require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaim{}).Where("token = ?", hold.Token).
			UpdateColumn("lease_until", until).Error)
		enablePGAttributeJournal(t, api)
		requireReadyAttributePrefetch(t)
		setSharedClimate(t, api, ctx, "d-humid", "arid")
		time.Sleep(time.Until(until) + 10*time.Millisecond)
		rows := finishAttributeJournal(t, api, ctx)
		require.Len(t, rows, 1)
		require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
		require.Equal(t, control.ReasonVerdictExpired, rows[0].Decision.Reason)
	})
	t.Run("write moves its own group membership", func(t *testing.T) {
		api, ctx, _ := controlPG(t)
		request := pgGroupHold("arid", 1)
		request.Points[0].Name = "climate"
		_, err := api.PlaceControlHold(ctx, request)
		require.NoError(t, err)
		enablePGAttributeJournal(t, api)
		requireReadyAttributePrefetch(t)
		setSharedClimate(t, api, ctx, "d-arid", "humid")
		rows := finishAttributeJournal(t, api, ctx)
		require.Len(t, rows, 1)
		require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
		require.Equal(t, control.ReasonGenerationRaced, rows[0].Decision.Reason)
	})
}

func postgresFleetTestContext(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(attributeTestTenant(fmt.Sprintf("attrs5bench-%d", time.Now().UnixNano())), 15*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func measurePostgresVersion(t testing.TB, api *Api) string {
	t.Helper()
	var version string
	require.NoError(t, api.RDB.DB(core.WithSystemContext(context.Background())).Raw("SHOW server_version").Scan(&version).Error)
	return version
}
