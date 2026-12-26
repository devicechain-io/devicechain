// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func snapshotPostFixture(t *testing.T, enforce bool, second FleetConfigSetIntent) *postEnv {
	t.Helper()
	return startPostingPatch(t, snapshotPostPlanner(t, 1), enforce, second)
}

func snapshotPostPlanner(t *testing.T, n int) snapshotPlannerFixture {
	t.Helper()
	api, ctx := configTestApi(t)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&AgentProposal{}, &FleetOperation{}, &FleetOperationRuntime{},
		&FleetOperationContract{}, &FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	return seedSnapshotPlanner(t, api, ctx, n, true)
}

func startPostingPatch(t *testing.T, f snapshotPlannerFixture, enforce bool, second FleetConfigSetIntent) *postEnv {
	t.Helper()
	armed(t)
	e := &postEnv{api: f.api, ctx: f.ctx}
	e.dev = seedConfiguredDevice(t, f.api, f.ctx, []ConfigurationKey{{Key: "z", ValueType: "LONG"}, {Key: "k", ValueType: "STRING"}})
	if enforce {
		claimsWriter(t, e)
	}
	require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ?", f.snap.ID).Updates(map[string]any{
		"device_id": e.dev.ID, "device_incarnation": deviceIncarnationOf(e.dev.ID), "device_token": e.dev.Token,
	}).Error)
	f.req.ConfigSet = nil
	patch := &fleetSnapshotPatch{V: 2, Keys: []FleetConfigSetIntent{{Key: "z", ValueType: "LONG", Value: sptr("7.0")}, second}}
	op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.Equal(t, sql.NullBool{Bool: enforce, Valid: true}, op.ClaimsRequired)
	if f.db.Dialector.Name() == "sqlite" {
		installWaveRecount(t, f)
	}
	activateSnapshotFixture(t, f.api)
	e.op, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	e.lease = FleetLease{Epoch: e.op.ExecutionEpoch, Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}
	e.line = f.lines(op)[0]
	active := f.api.fleetSnapshots
	f.api.fleetSnapshots = nil
	require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
	f.api.fleetSnapshots = active
	return e
}

func TestSnapshotWithdrawalAtClaim(t *testing.T) {
	for _, refusal := range []bool{false, true} {
		t.Run(fmt.Sprintf("refusal=%t", refusal), func(t *testing.T) {
			e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
			until := time.Now().Add(3 * time.Second)
			e.api.fleetSnapshots.until.Store(&until)
			claimed := false
			fleetPostHook = func(stage string, tx *gorm.DB) {
				if stage == "claimed" {
					claimed = true
					deadline, ok := tx.Statement.Context.Deadline()
					require.True(t, ok)
					require.False(t, deadline.After(until))
					e.api.fleetSnapshots.until.Store(nil)
				}
			}
			t.Cleanup(func() { fleetPostHook = nil })
			var got FleetPostResult
			if refusal {
				var err error
				got, err = e.api.recordFleetRefusal(e.ctx, e.op.TenantId, e.op.ID, e.line.ID, e.lease,
					fleetDecision{FleetPostingRefused, "X", "refused"}, &e.line)
				require.NoError(t, err)
			} else {
				got = e.post(t)
			}
			require.True(t, claimed)
			require.Equal(t, FleetPostFenceRefused, got.Outcome)
			require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
			assertNoSnapshotEffect(t, e)
		})
	}
}

func TestSnapshotPostAfterTighterResume(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	_, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	limit := int32(1)
	safety := &FleetResumeSafety{FailureThreshold: &limit}
	resumed, err := e.api.ResumeFleetOperation(e.ctx, e.op.Token, e.op.ContractDigest, safety, alice)
	require.NoError(t, err)
	require.NotEqual(t, resumed.FailureThreshold, resumed.EffFailureThreshold)
	e.op, e.lease.Epoch = resumed, resumed.ExecutionEpoch
	require.Equal(t, FleetPosted, e.post(t).Outcome)
}

func TestSnapshotPostKeyedImagesAndPublication(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "k", AttributeValueString, "old")
	require.Len(t, e.api.controlObserver().queue, 1)
	<-e.api.controlObserver().queue
	before, found, err := attributeGeneration(e.api.RDB.DB(e.ctx), e.dev.ID, "SHARED", "k")
	require.NoError(t, err)
	require.True(t, found)
	facts, desired := &captureAttr{}, &recordingDesired{}
	e.api.DeviceAttributePublisher, e.api.DeviceDesiredPublisher = facts, desired
	tries := 0
	attributeBeforeCommitHook = func(*gorm.DB) error {
		require.Empty(t, facts.events)
		require.Empty(t, desired.snapshot())
		require.Empty(t, e.api.controlObserver().queue)
		tries++
		if tries == 1 {
			return errAttributeRowBusy
		}
		return nil
	}
	t.Cleanup(func() { attributeBeforeCommitHook = nil })
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.Equal(t, 2, tries)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Len(t, desired.snapshot(), 1)
	require.JSONEq(t, `{"z":7}`, desired.snapshot()[0].document)
	require.Len(t, facts.events, 2)
	require.Equal(t, "z", facts.events[0].AttrKey)
	require.Equal(t, float64(7), facts.events[0].Value)
	require.Equal(t, "k", facts.events[1].AttrKey)
	require.True(t, facts.events[1].Removed)
	require.Len(t, e.api.controlObserver().queue, 1)
	require.Equal(t, []string{"z", "k"}, (<-e.api.controlObserver().queue).keys)
	line := e.reload(t)
	require.EqualValues(t, 2, line.ImageVersion)
	require.EqualValues(t, 2, line.PostedRevision.Int64)
	require.Equal(t, e.lease.Epoch, line.PostedEpoch.Int64)
	require.True(t, line.SettleBy.Valid)
	var prior, posted map[string]fleetValueImage
	require.NoError(t, json.Unmarshal([]byte(line.Prior.String), &prior))
	require.NoError(t, json.Unmarshal([]byte(line.PostedValue.String), &posted))
	require.Equal(t, map[string]fleetValueImage{"k": {Present: true, Generation: before, Value: sptr("old"), ValueType: "STRING"}, "z": {}}, prior)
	var verdict fleetClaimVerdict
	require.NoError(t, json.Unmarshal([]byte(line.ClaimVerdict.String), &verdict))
	require.Equal(t, control.ModeShadow, verdict.Mode)
	require.Equal(t, control.ActionContinue, verdict.Action)
	require.Len(t, posted, 2)
	require.Equal(t, fleetValueImage{Generation: posted["k"].Generation}, posted["k"])
	require.Equal(t, fleetValueImage{Present: true, ValueType: "LONG", Value: sptr("7"), Generation: posted["z"].Generation}, posted["z"])
	for _, key := range []string{"k", "z"} {
		gen, ok, err := attributeGeneration(e.api.RDB.DB(e.ctx), e.dev.ID, "SHARED", key)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, gen, posted[key].Generation)
		require.Equal(t, gen, verdict.Generations[key])
	}
}

func TestSnapshotPostIdenticalDocument(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "z", AttributeValueLong, "7")
	desired := &recordingDesired{}
	e.api.DeviceDesiredPublisher = desired
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.EqualValues(t, 1, countRevisions(t, e.api, e.ctx))
	require.EqualValues(t, 1, e.reload(t).PostedRevision.Int64)
	require.Empty(t, desired.snapshot())
}

func TestSnapshotPostReplacement(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	db := e.api.RDB.DB(e.ctx)
	// Model an old deleter which did not also erase the line.
	require.NoError(t, db.Unscoped().Delete(e.dev).Error)
	replacement, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: e.dev.Token, DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	require.NotEqual(t, e.dev.ID, replacement.ID)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineTargetGone}, e.post(t))
	require.Equal(t, string(ledger.PostingSkipped), e.reload(t).Posting)
	assertNoSnapshotEffect(t, e)
}

func TestSnapshotPostFinalState(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("new")})
	// One group per key of the patch and one over both: a recompute that looks up only
	// one of the keys misses the group selected by the other alone.
	type scoped struct {
		id      uint
		version int32
	}
	var groups []scoped
	for _, sel := range [][2]string{{"k-alone", `attr["k"] == "new"`}, {"z-alone", `attr["z"] == 7`},
		{"combined", `attr["k"] == "new" && attr["z"] == 7`}} {
		g := createDynamicGroup(t, e.api, e.ctx, sel[0], sel[1])
		v, err := e.api.PublishEntityGroup(e.ctx, g.Token, nil, nil, "tester")
		require.NoError(t, err)
		require.NoError(t, e.api.RegisterGroupVersionForScoping(e.ctx, g.Token, v.Version))
		groups = append(groups, scoped{g.ID, v.Version})
	}
	// Count membership writes even when a second insert would be a no-op.
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Exec(`CREATE TABLE touches (n INTEGER)`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER membership_touch BEFORE INSERT ON entity_group_memberships
BEGIN INSERT INTO touches VALUES (1); END`).Error)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	for _, g := range groups {
		require.True(t, isMemberOf(t, e.api, e.ctx, "device", e.dev.ID, g.id, g.version), g.id)
	}
	// One membership write per group: the keys share one recompute.
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM touches").Row().Scan(&count))
	require.Equal(t, len(groups), count)
	require.EqualValues(t, 1, countRevisions(t, e.api, e.ctx))
	require.JSONEq(t, `{"k":"new","z":7}`, readConfig(t, e.api, e.ctx).Desired.Document)
}

func TestSnapshotPostClaims(t *testing.T) {
	unset := FleetConfigSetIntent{Key: "k", Unset: true}
	t.Run("absent unset and one interlock", func(t *testing.T) {
		e := snapshotPostFixture(t, true, unset)
		installInterlock(e.api, e.dev.Token).Value = true
		source, calls := e.api.interlocks, 0
		e.api.interlocks = func(tx *gorm.DB, tenant, device string) (control.Interlock, *control.Observation, error) {
			calls++
			return source(tx, tenant, device)
		}
		require.Equal(t, FleetPosted, e.post(t).Outcome)
		require.Equal(t, 1, calls)
		var v fleetClaimVerdict
		require.NoError(t, json.Unmarshal([]byte(e.reload(t).ClaimVerdict.String), &v))
		require.Equal(t, "acme", v.Tenant)
		require.EqualValues(t, 17, v.Epoch)
		require.EqualValues(t, 3, v.Revision)
		require.Equal(t, control.ModeEnforce, v.Mode)
		require.Equal(t, control.ActionContinue, v.Action)
		require.Positive(t, v.Generations["k"])
		require.Positive(t, v.Generations["z"])
		require.Len(t, e.api.controlObserver().queue, 1)
		audit := (<-e.api.controlObserver().queue).audit
		require.Len(t, audit.controlRows, 2)
		for i, row := range audit.controlRows {
			require.Equal(t, []string{"k", "z"}[i], row.Point)
			require.Equal(t, fmt.Sprintf("fleet/%d", e.line.ID), row.EffectID)
			require.Equal(t, control.KindBulk, row.Kind)
		}
	})
	for _, name := range []string{"capability", "projection", "pending", "stamp", "hold"} {
		t.Run(name, func(t *testing.T) {
			e := snapshotPostFixture(t, true, unset)
			db := e.api.RDB.DB(e.ctx)
			want := FleetPostResult{Outcome: FleetPostRetry, Code: fleetControlDeferred}
			switch name {
			case "capability":
				attributeClaimsEnabled = false
			case "projection":
				require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&controljournal.Policy{}).Error)
			case "pending":
				require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
			case "stamp":
				boundary := attributeBoundary
				attributeBoundary = func(j *controljournal.Journal, row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
					action := boundary(j, row, active, stamp)
					if row.Point == "z" {
						row.PolicyRevision--
					}
					return action
				}
			case "hold":
				req := deviceHold(e.dev.Token)
				req.Points = []control.Point{{Kind: control.PointKey, Name: "z"}}
				_, err := e.api.PlaceControlHold(e.ctx, req)
				require.NoError(t, err)
				want = FleetPostResult{Outcome: FleetPostRefused, Code: control.CodeControlHold}
			}
			require.Equal(t, want, e.post(t))
			require.False(t, e.reload(t).ClaimVerdict.Valid)
			assertNoSnapshotEffect(t, e)
		})
	}
}

func assertNoSnapshotEffect(t *testing.T, e *postEnv) {
	t.Helper()
	var n int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&AttributeGeneration{}).Count(&n).Error)
	require.Zero(t, n)
	require.Zero(t, countRevisions(t, e.api, e.ctx))
	require.Empty(t, e.api.controlObserver().queue)
}

func TestSnapshotPostFences(t *testing.T) {
	for _, name := range []string{"wave", "closed", "incarnation", "retarget", "seal", "epoch", "erasure", "late wave", "late incarnation"} {
		t.Run(name, func(t *testing.T) {
			e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
			db := e.api.RDB.DB(e.ctx)
			want := FleetPostLostRace
			switch name {
			case "wave":
				require.NoError(t, db.Model(&e.line).Update("wave_no", 1).Error)
			case "closed":
				require.NoError(t, db.Model(&FleetOperationWave{}).Where("operation_id = ?", e.op.ID).Update("opened_at", nil).Error)
			case "incarnation":
				require.NoError(t, db.Model(&e.line).Update("target_incarnation", 999).Error)
			case "retarget":
				// Between the unlocked read that picks the device and the locked re-read, move the
				// line to another device with a matching incarnation: only the identity comparison
				// against the first read can tell.
				fleetPostHook = func(s string, tx *gorm.DB) {
					if s == "read" {
						other := e.dev.ID + 1
						require.NoError(t, tx.Model(&FleetOperationLine{ID: e.line.ID}).Updates(map[string]any{
							"target_id": other, "target_incarnation": deviceIncarnationOf(other)}).Error)
					}
				}
				t.Cleanup(func() { fleetPostHook = nil })
			case "seal":
				require.NoError(t, db.Model(e.op).Update("planning_spec", "{}").Error)
				want = FleetPostFenceRefused
			case "epoch":
				e.lease.Epoch--
				want = FleetPostFenceRefused
			default:
				fleetPostHook = func(s string, tx *gorm.DB) {
					if s == "claim" {
						changes := map[string]map[string]any{
							"erasure":          {"redacted_at": time.Now()},
							"late wave":        {"wave_no": 1},
							"late incarnation": {"target_incarnation": 999},
						}
						require.NoError(t, tx.Model(&FleetOperationLine{ID: e.line.ID}).Updates(changes[name]).Error)
					}
				}
				t.Cleanup(func() { fleetPostHook = nil })
			}
			facts, desired := &captureAttr{}, &recordingDesired{}
			e.api.DeviceAttributePublisher, e.api.DeviceDesiredPublisher = facts, desired
			require.Equal(t, want, e.post(t).Outcome)
			require.Empty(t, facts.events)
			require.Empty(t, desired.snapshot())
			require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
			assertNoSnapshotEffect(t, e)
		})
	}
}

func TestSnapshotPostRefusal(t *testing.T) {
	for _, name := range []string{"undeclared", "type", "wave", "incarnation", "lease"} {
		t.Run(name, func(t *testing.T) {
			second := FleetConfigSetIntent{Key: "unknown", Unset: true}
			want := FleetPostResult{Outcome: FleetPostRefused, Code: FleetLineKeyUndeclared}
			if name == "type" {
				second = FleetConfigSetIntent{Key: "k", ValueType: "LONG", Value: sptr("8")}
				want.Code = CodeConfigurationValueType
			}
			e := snapshotPostFixture(t, false, second)
			fleetEffectHook = func() { t.Fatal("invalid second declaration reached the patch") }
			t.Cleanup(func() { fleetEffectHook, fleetPostHook = nil, nil })
			if name == "wave" || name == "incarnation" {
				want = FleetPostResult{Outcome: FleetPostLostRace}
				fleetPostHook = func(stage string, _ *gorm.DB) {
					if stage == "done" {
						db := e.api.RDB.DB(e.ctx)
						if name == "wave" {
							require.NoError(t, db.Model(&FleetOperationWave{}).Where("operation_id = ?", e.op.ID).Update("drained_at", time.Now()).Error)
						} else {
							require.NoError(t, db.Model(&FleetOperationLine{ID: e.line.ID}).Update("target_incarnation", 42).Error)
						}
					}
				}
			}
			if name == "lease" {
				expired := e.lease
				expired.Deadline = time.Now().Add(-time.Second)
				got, err := e.api.recordFleetRefusal(e.ctx, "acme", e.op.ID, e.line.ID, expired,
					fleetDecision{FleetPostingRefused, "X", "late"}, &e.line)
				require.NoError(t, err)
				require.Equal(t, FleetPostLeaseExpired, got.Outcome)
			} else {
				require.Equal(t, want, e.post(t))
			}
			if name != "undeclared" && name != "type" {
				require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
			}
			assertNoSnapshotEffect(t, e)
		})
	}
}

// A refusal decided in the effect's transaction is recorded in a second one that
// takes the device lock again. Missing it there is the same retryable attempt as
// missing it the first time, with the same backoff.
func TestSnapshotRefusalBusyDeviceBacksOff(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "unknown", Unset: true})
	original := fleetTryDeviceLock
	t.Cleanup(func() { fleetTryDeviceLock, fleetPostHook = original, nil })
	// Retry bookkeeping uses the real executable scope: the fixture's build is activated.
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "done" {
			fleetTryDeviceLock = func(context.Context, *gorm.DB, uint) (bool, error) { return false, nil }
		}
	}
	before := fleetClock()
	require.Equal(t, FleetPostResult{Outcome: FleetPostBusy, Code: "DEVICE_BUSY"}, e.post(t))
	line := e.reload(t)
	require.Equal(t, FleetPostingPlanned, line.Posting)
	require.EqualValues(t, 1, line.Attempts)
	require.Equal(t, "DEVICE_BUSY", line.LastErrorCode)
	require.True(t, line.NextAttemptAt.Valid)
	require.False(t, line.NextAttemptAt.Time.Before(before.Add(time.Second)))
	assertNoSnapshotEffect(t, e)
}

func TestSnapshotReversalExcludedBeforeDecoding(t *testing.T) {
	op := &FleetOperation{Kind: FleetKindConfigSet, TargetKind: fleetTargetKindSnapshot, Intent: "invalid"}
	requireFleetCode(t, fleetReversalAdmissible(op), FleetCodeReversalNotReversible)
	_, err := normalizeFleetReversal(&FleetReversalRequest{}, op)
	requireFleetCode(t, err, FleetCodeReversalNotReversible)
}
