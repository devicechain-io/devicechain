// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// controlObservationTables adds the tables the reader and the observer use to a fixture that
// did not create them.
func controlObservationTables(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(
		&ControlClaim{}, &ControlClaimHead{}, &ControlClaimEvent{}, &EntityGroupMembership{}, &EntityGroupFacetRef{}))
}

func TestCommandEvidenceRefusesOverflowBeforeAcquiringConnection(t *testing.T) {
	api := newEnqueueTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(commandEvidenceSlots)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	ctx := core.WithTenant(context.Background(), "device-evidence-cap")
	entered, release := make(chan struct{}, commandEvidenceSlots), make(chan struct{})
	done := make(chan error, commandEvidenceSlots)
	var finish sync.Once
	unblock := func() { finish.Do(func() { close(release) }) }
	defer unblock()
	for range commandEvidenceSlots {
		go func() {
			done <- api.commandControlReadTx(ctx, func(*gorm.DB) error {
				entered <- struct{}{}
				<-release
				return nil
			})
		}()
	}
	for range commandEvidenceSlots {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("a read inside the cap could not start: %v", err)
		case <-time.After(time.Second):
			t.Fatal("a read inside the cap did not start")
		}
	}
	probe, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, api.commandControlReadTx(probe, func(*gorm.DB) error { return nil }), errCommandEvidenceBusy)
	unblock()
	for range commandEvidenceSlots {
		require.NoError(t, <-done)
	}
}

func TestControlFloorHasCapacityWhileHandoffEvidenceIsFull(t *testing.T) {
	api := newEnqueueTestApi(t)
	ctx := core.WithTenant(t.Context(), "busy-handoff")
	controlObservationTables(t, api, ctx)
	plantHold(t, api, ctx, ControlScopeDevice, controlDeviceScopeRef(1), "owner", pointsAll)
	release := holdBoth(t, &api.commandEvidence)
	defer release()
	_, _, err := api.commandControlCoverage(ctx, []string{"device"}, true)
	require.ErrorIs(t, err, errCommandEvidenceBusy)
	floor, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.Equal(t, control.FloorPresent, floor.Presence)
	require.EqualValues(t, 1, floor.Generation)
}

func TestCommandCoverageRejectsSystemAndScopesBothProjections(t *testing.T) {
	api := newEnqueueTestApi(t)
	a := core.WithTenant(context.Background(), "evidence-a")
	b := core.WithTenant(context.Background(), "evidence-b")
	controlObservationTables(t, api, a)
	seedDeviceWithCommands(t, api, a, "shared", nil)
	seedDeviceWithCommands(t, api, b, "shared", nil)
	seedDeviceWithCommands(t, api, b, "b-only", nil)
	bOnly := controlDeviceID(t, api, b, "b-only")
	plantHold(t, api, b, ControlScopeDevice, controlDeviceScopeRef(bOnly), "operator", pointsAll)

	ids, observed, err := api.commandControlCoverage(a, []string{"shared", "b-only"})
	require.NoError(t, err)
	require.Equal(t, map[string]uint{"shared": controlDeviceID(t, api, a, "shared")}, ids)
	require.Zero(t, observed.Generation)
	_, _, err = api.commandControlCoverage(core.WithSystemContext(a), []string{"b-only"})
	require.Error(t, err)
}

// controlWriterCtx is tenant's context for a named person, or for a service when service is true (a
// service acting with no cause is the lowest class).
func controlWriterCtx(tenant, name string, service bool) context.Context {
	claims := &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: name}
	if service {
		claims = &auth.Claims{TokenType: auth.TokenTypeService, Tenant: tenant}
		claims.Subject = name
	}
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), claims)
}

// plantHold writes a live MANUAL hold row directly, with the head it moves, for a fixture that
// cannot run a placement. points is the stored points document.
func plantHold(t *testing.T, api *Api, ctx context.Context, kind ControlScopeKind, ref, holder, points string) ControlClaim {
	t.Helper()
	db := api.RDB.DB(controlFactContext(ctx))
	now := fleetClock().UTC()
	var heads []ControlClaimHead
	require.NoError(t, db.Limit(1).Find(&heads).Error)
	generation := int64(1)
	if len(heads) == 0 {
		require.NoError(t, db.Create(&ControlClaimHead{Generation: 1, RequiredProtocol: controlClaimProtocol, UpdatedAt: now}).Error)
	} else {
		generation = heads[0].Generation + 1
		require.NoError(t, db.Model(&ControlClaimHead{}).Where("generation = ?", heads[0].Generation).Update("generation", generation).Error)
	}
	claim := ControlClaim{Token: uuid.New().String(), HolderKind: ControlHolderPrincipal, HolderRef: holder,
		Purpose: string(control.PurposeHold), Class: string(control.ClassManual), ScopeKind: string(kind), ScopeRef: ref,
		Points: datatypes.JSON(points), Reason: "test", AcquiredAt: now, LeaseUntil: now.Add(time.Hour), MaxUntil: now.Add(24 * time.Hour),
		AcquiredGeneration: generation, CreatedBy: "holder"}
	require.NoError(t, db.Create(&claim).Error)
	return claim
}

const pointsAll = `[{"kind":"ALL"}]`

func controlDeviceID(t *testing.T, api *Api, ctx context.Context, token string) uint {
	t.Helper()
	var d Device
	require.NoError(t, api.RDB.DB(controlFactContext(ctx)).Where("token = ?", token).First(&d).Error)
	return d.ID
}

func controlEventsOf(t *testing.T, api *Api, ctx context.Context) []ControlClaimEvent {
	t.Helper()
	var rows []ControlClaimEvent
	require.NoError(t, api.RDB.DB(controlFactContext(ctx)).Order("id").Find(&rows).Error)
	return rows
}

// observedOn flushes and returns the rows of one path, as "outcome/class/claim=effects".
func observedOn(t *testing.T, api *Api, ctx context.Context, path string) []string {
	t.Helper()
	require.NoError(t, api.FlushControlObservations(ctx))
	var out []string
	for _, r := range controlEventsOf(t, api, ctx) {
		if r.Path == path {
			out = append(out, r.Outcome+"/"+r.Class+"/"+r.ClaimToken+"="+itoa(r.Effects))
		}
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// observationFixture is controlFixture with the fixture's own writes already judged: the tenant
// had never held a claim, so they left no row.
func observationFixture(t *testing.T) (*Api, context.Context, func(time.Duration)) {
	t.Helper()
	api, ctx, advance := controlFixture(t)
	require.NoError(t, api.FlushControlObservations(ctx))
	require.Empty(t, controlEventsOf(t, api, ctx))
	return api, ctx, advance
}

func queuedObservations(api *Api) int { return len(api.controlObserver().queue) }

func setObserverClock(api *Api, clock func() time.Time) {
	o := api.controlObserver()
	o.mu.Lock()
	o.clock = clock
	o.mu.Unlock()
}

func coverage(t *testing.T, api *Api, ctx context.Context, ids ...uint) *ControlCoverage {
	t.Helper()
	c, err := api.ControlCoverageOf(ctx, ids)
	require.NoError(t, err)
	return c
}

func claimTokens(claims []ControlClaim) []string {
	out := make([]string, 0, len(claims))
	for _, c := range claims {
		out = append(out, c.Token)
	}
	return out
}

// ---- the reader ----

func TestControlCoverageResolvesDeviceAndGroupVersionInOneObservation(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	arid, humid := controlDeviceID(t, api, ctx, "d-arid"), controlDeviceID(t, api, ctx, "d-humid")

	never := coverage(t, api, ctx, arid, humid)
	require.Zero(t, never.Generation, "a tenant that never held a claim reads generation 0")
	require.Empty(t, never.Devices[arid].Claims)
	require.Equal(t, ControlScopeResolved, never.Devices[arid].ScopeState())

	onDevice, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	onGroup, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)

	got := coverage(t, api, ctx, arid, humid)
	require.Equal(t, int64(2), got.Generation, "the generation and the claims come from one observation")
	require.True(t, got.At.Equal(controlNow()), "leases are judged on the database's clock")
	require.Equal(t, []string{onGroup.Token}, claimTokens(got.Devices[arid].Claims), "a member of the held group version is covered")
	require.Equal(t, []string{onDevice.Token}, claimTokens(got.Devices[humid].Claims), "a non-member is covered only by its own hold")
	require.Equal(t, ControlScopeResolved, got.Devices[arid].ScopeState())
	require.Equal(t, ControlScopeResolved, got.Devices[humid].ScopeState())

	// Membership is read with the claims, not remembered: a device that leaves the group is no
	// longer covered by the group's hold, and one that joins is, with no claim change between.
	setSharedClimate(t, api, ctx, "d-arid", "humid")
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	moved := coverage(t, api, ctx, arid, humid)
	require.Equal(t, int64(2), moved.Generation, "a membership change moves no claim generation")
	require.Empty(t, moved.Devices[arid].Claims)
	require.ElementsMatch(t, []string{onDevice.Token, onGroup.Token}, claimTokens(moved.Devices[humid].Claims))

	// Another tenant sees none of it.
	other := coverage(t, api, attributeTestTenant("globex"), arid, humid)
	require.Zero(t, other.Generation)
	require.Empty(t, other.Devices[arid].Claims)
	require.Empty(t, other.Devices[humid].Claims)
}

// A hold is on ONE published version. A device that belongs to another version of the same
// group is not covered by it.
func TestControlCoverageIsPerGroupVersion(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	humid := controlDeviceID(t, api, ctx, "d-humid")
	onV1, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)

	var group EntityGroup
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "arid").First(&group).Error)
	// d-humid is a member of arid@2 (materialized), and of no other version.
	require.NoError(t, api.RDB.DB(ctx).Create(&EntityGroupFacetRef{FacetKey: "climate", MemberType: string(entity.TypeDevice),
		GroupId: group.ID, SelectorVersion: 2, GroupToken: "arid"}).Error)
	require.NoError(t, api.RDB.DB(ctx).Create(&EntityGroupMembership{EntityType: string(entity.TypeDevice), EntityId: humid,
		GroupId: group.ID, SelectorVersion: 2, GroupToken: "arid"}).Error)

	got := coverage(t, api, ctx, humid)
	require.Empty(t, got.Devices[humid].Claims, "a hold on arid@1 (%s) must not cover a member of arid@2 only", onV1.Token)
	require.Equal(t, ControlScopeResolved, got.Devices[humid].ScopeState())
}

// A materialized group version nobody belongs to is RESOLVED: it has a reverse index and no
// member rows. Only a version whose reverse index is gone is UNRESOLVED, and reading it
// repairs nothing.
func TestControlScopeStateComesFromMaterializationNotFromMemberCount(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	arid := controlDeviceID(t, api, ctx, "d-arid")
	createDynamicGroup(t, api, ctx, "polar", `attr["climate"] == "polar"`)
	_, err := api.PublishEntityGroup(ctx, "polar", nil, nil, "tester")
	require.NoError(t, err)
	empty, err := api.PlaceControlHold(ctx, groupHold("polar", 1))
	require.NoError(t, err)
	held, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	members, enrolled := groupMaterialized(t, api, ctx, "polar", 1)
	require.Zero(t, members, "the fixture: polar@1 has no member")
	require.True(t, enrolled, "the fixture: polar@1 is materialized")

	got := coverage(t, api, ctx, arid)
	require.Equal(t, ControlScopeResolved, got.Devices[arid].ScopeState(), "zero memberships does not prove an unresolved scope")
	require.Empty(t, got.Devices[arid].Unresolved)
	states, err := api.ControlClaimScopeStates(ctx, []ControlClaim{*empty, *held})
	require.NoError(t, err)
	require.Equal(t, map[string]ControlScopeState{empty.Token: ControlScopeResolved, held.Token: ControlScopeResolved}, states)

	// What a pod of the previous release does to a held version: it deletes the read-model.
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Where("group_token = ?", "arid").Delete(&EntityGroupMembership{}).Error)
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Where("group_token = ?", "arid").Delete(&EntityGroupFacetRef{}).Error)

	got = coverage(t, api, ctx, arid)
	require.Equal(t, ControlScopeUnresolved, got.Devices[arid].ScopeState())
	require.Equal(t, []string{held.Token}, claimTokens(got.Devices[arid].Unresolved), "the claim is reported, not dropped")
	require.Empty(t, got.Devices[arid].Claims)
	states, err = api.ControlClaimScopeStates(ctx, []ControlClaim{*empty, *held})
	require.NoError(t, err)
	require.Equal(t, map[string]ControlScopeState{empty.Token: ControlScopeResolved, held.Token: ControlScopeUnresolved}, states)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled, "a read repairs nothing")

	// A device claim resolves while its device exists.
	onDevice, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	gone := *onDevice
	gone.Token, gone.ScopeRef = "gone", "999999"
	states, err = api.ControlClaimScopeStates(ctx, []ControlClaim{*onDevice, gone})
	require.NoError(t, err)
	require.Equal(t, ControlScopeResolved, states[onDevice.Token])
	require.Equal(t, ControlScopeUnresolved, states["gone"])
}

func TestControlCoverageLeavesOutLapsedAndReleasedClaims(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	humid := controlDeviceID(t, api, ctx, "d-humid")
	first, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	second, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	_, err = api.ReleaseControlHold(ctx, first.Token)
	require.NoError(t, err)
	require.Equal(t, []string{second.Token}, claimTokens(coverage(t, api, ctx, humid).Devices[humid].Claims))

	_, err = api.RenewControlHold(ctx, second.Token, controlNow().Add(3*time.Hour))
	require.NoError(t, err)
	advance(2 * time.Hour)
	require.Equal(t, []string{second.Token}, claimTokens(coverage(t, api, ctx, humid).Devices[humid].Claims), "a renewed lease still covers")
	advance(time.Hour)
	got := coverage(t, api, ctx, humid)
	require.Empty(t, got.Devices[humid].Claims, "a lease that has run out covers nothing, with no write")
	require.Equal(t, int64(4), got.Generation)
}

func TestControlCoverageRefusesAProtocolItCannotSpeak(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	_, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaimHead{}).Where("generation > 0").Update("required_protocol", controlClaimProtocol+1).Error)
	_, err = api.ControlCoverageOf(ctx, []uint{controlDeviceID(t, api, ctx, "d-humid")})
	require.ErrorIs(t, err, ErrControlProtocolUnsupported)
}

func TestControlDeviceCoverageAdmit(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	arid := controlDeviceID(t, api, ctx, "d-arid")
	held, err := api.PlaceControlHold(ctx, groupHold("arid", 1)) // KEY setpoint, held by principal:tester
	require.NoError(t, err)
	got := coverage(t, api, ctx, arid)
	d := got.Devices[arid]
	direct := func(class control.Class, writer string) control.Effect {
		return control.Effect{Stamp: control.Stamp{Class: class, Writer: writer}, Kind: control.KindDirect}
	}

	a, err := d.Admit(direct(control.ClassOptimization, "service:agent"), "setpoint", got.At)
	require.NoError(t, err)
	require.Equal(t, control.OutcomeWouldRefuse, a.Verdict.Outcome)
	require.Equal(t, control.CodeControlHold, a.Verdict.Code)
	require.Equal(t, held.Token, a.Verdict.Claim.Token)
	require.Equal(t, control.OutcomeAdmitted, a.Verdict.Effective(), "the raw verdict is evidence; nothing is refused")
	lease := d.Claims[0].LeaseUntil
	a, err = d.Admit(direct(control.ClassOptimization, "service:agent"), "setpoint", lease.Add(-time.Nanosecond))
	require.NoError(t, err)
	require.Equal(t, lease, a.ValidUntil)
	require.Equal(t, control.OutcomeWouldRefuse, a.Verdict.Outcome)
	a, err = d.Admit(direct(control.ClassOptimization, "service:agent"), "setpoint", lease)
	require.NoError(t, err)
	require.Equal(t, control.OutcomeAdmitted, a.Verdict.Outcome)

	a, err = d.Admit(direct(control.ClassManual, "principal:someone"), "setpoint", got.At)
	require.NoError(t, err)
	require.Equal(t, control.OutcomeManualOverHold, a.Verdict.Outcome)

	a, err = d.Admit(direct(control.ClassOptimization, "service:agent"), "other-key", got.At)
	require.NoError(t, err)
	require.Equal(t, control.OutcomeAdmitted, a.Verdict.Outcome, "a KEY hold covers its key only")
	require.False(t, a.Undecided)

	// An unresolved claim naming the key leaves a non-refusal undecided; a stored points
	// document that cannot be read is an error, never "not covered".
	unresolved := &ControlDeviceCoverage{Unresolved: d.Claims}
	a, err = unresolved.Admit(direct(control.ClassOptimization, "service:agent"), "setpoint", got.At)
	require.NoError(t, err)
	require.True(t, a.Undecided)
	a, err = unresolved.Admit(direct(control.ClassOptimization, "service:agent"), "other-key", got.At)
	require.NoError(t, err)
	require.False(t, a.Undecided)
	broken := d.Claims[0]
	broken.Points = datatypes.JSON(`{"not":"a list"}`)
	_, err = (&ControlDeviceCoverage{Claims: []ControlClaim{broken}}).Admit(direct(control.ClassManual, "principal:x"), "setpoint", got.At)
	require.Error(t, err)
}

// ---- the observer: set and unset ----

// A held device is written exactly as an unheld one: the write succeeds, the value is stored,
// and the only trace of the hold is a count.
func TestAnObservedWriteIsNeverRefusedAndIsCountedOnce(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	held, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	agent := controlWriterCtx("acme", "optimizer", true)
	someone := controlWriterCtx("acme", "someone", false)
	set := func(c context.Context, device, value string) {
		t.Helper()
		got, err := api.SetEntityAttribute(c, &EntityAttributeSetRequest{EntityType: string(entity.TypeDevice), Entity: device,
			Scope: string(AttributeScopeShared), AttrKey: "setpoint", ValueType: string(AttributeValueString), Value: &value})
		require.NoError(t, err, "a hold refuses nothing in this build")
		require.Equal(t, value, got.Value.String)
	}
	require.NoError(t, api.FlushControlObservations(ctx)) // the fixture's own writes
	before := len(controlEventsOf(t, api, ctx))

	set(agent, "d-arid", "1")   // lowest class against a MANUAL hold: would be refused
	set(someone, "d-arid", "2") // another person, directly: manual over hold
	set(ctx, "d-arid", "3")     // the holder itself: admitted
	set(agent, "d-humid", "4")  // nothing covers it: admitted
	require.Equal(t, 4, queuedObservations(api), "one observation per committed write")
	require.NoError(t, api.FlushControlObservations(ctx))

	rows := controlEventsOf(t, api, ctx)[before:]
	got := map[string]int64{}
	for _, r := range rows {
		require.Equal(t, ControlPathSet, r.Path)
		require.Equal(t, "acme", r.TenantId)
		require.True(t, r.BucketHour.Equal(controlNow().Truncate(time.Hour)))
		got[r.Outcome+"/"+r.Class+"/"+r.ClaimToken] += r.Effects
	}
	require.Equal(t, map[string]int64{
		"WOULD_REFUSE/OPTIMIZATION/" + held.Token: 1,
		"MANUAL_OVER_HOLD/MANUAL/" + held.Token:   1,
		"ADMITTED/MANUAL/":                        1,
		"ADMITTED/OPTIMIZATION/":                  1,
	}, got)

	var stored EntityAttribute
	require.NoError(t, api.RDB.DB(ctx).Where("entity_id = ? AND attr_key = ?", controlDeviceID(t, api, ctx, "d-arid"), "setpoint").First(&stored).Error)
	require.Equal(t, "3", stored.Value.String)
}

func TestUnsetIsObservedOnlyWhenItRemovedSomething(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	held, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	agent := controlWriterCtx("acme", "optimizer", true)
	require.NoError(t, api.FlushControlObservations(ctx))

	removed, err := api.DeleteEntityAttribute(agent, string(entity.TypeDevice), "d-arid", string(AttributeScopeShared), "climate")
	require.NoError(t, err)
	require.True(t, removed, "a hold refuses nothing in this build")
	removed, err = api.DeleteEntityAttribute(agent, string(entity.TypeDevice), "d-arid", string(AttributeScopeShared), "climate")
	require.NoError(t, err)
	require.False(t, removed)
	require.Equal(t, []string{"WOULD_REFUSE/OPTIMIZATION/" + held.Token + "=1"}, observedOn(t, api, ctx, ControlPathUnset))
}

// Only a device's SHARED attributes are effects a claim covers: the boundary the origin stamp
// is recorded on.
func TestOnlyDeviceSharedAttributesAreObserved(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	require.NoError(t, api.FlushControlObservations(ctx))
	v := "x"
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: string(entity.TypeDevice), Entity: "d-arid",
		Scope: string(AttributeScopeServer), AttrKey: "note", ValueType: string(AttributeValueString), Value: &v})
	require.NoError(t, err)
	_, err = api.CreateArea(ctx, &AreaCreateRequest{Token: "north", AreaTypeToken: "region"})
	require.NoError(t, err)
	_, err = api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: string(entity.TypeArea), Entity: "north",
		Scope: string(AttributeScopeShared), AttrKey: "note", ValueType: string(AttributeValueString), Value: &v})
	require.NoError(t, err)
	require.Zero(t, queuedObservations(api))
}

// A tenant that has never held a claim is counted in the metric and writes no row.
func TestANeverHeldTenantWritesNoRow(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	counter := controlAdmissionTotal.WithLabelValues(ControlPathSet, "manual", "admitted")
	require.NoError(t, api.FlushControlObservations(ctx))
	before := testutil.ToFloat64(counter)
	setSharedClimate(t, api, ctx, "d-arid", "temperate")
	require.NoError(t, api.FlushControlObservations(ctx))
	require.Equal(t, before+1, testutil.ToFloat64(counter))
	require.Empty(t, controlEventsOf(t, api, ctx))
}

// Work that did not commit is not observed: a rolled-back write leaves nothing, and a write
// that needed a second attempt is counted once.
func TestOnlyCommittedWorkIsObserved(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	require.NoError(t, api.FlushControlObservations(ctx))
	t.Cleanup(func() { attributeBeforeCommitHook = nil })
	v := "x"
	request := func() *EntityAttributeSetRequest {
		return &EntityAttributeSetRequest{EntityType: string(entity.TypeDevice), Entity: "d-arid",
			Scope: string(AttributeScopeShared), AttrKey: "setpoint", ValueType: string(AttributeValueString), Value: &v}
	}

	attributeBeforeCommitHook = func(*gorm.DB) error { return errors.New("the commit failed") }
	_, err := api.SetEntityAttribute(ctx, request())
	require.Error(t, err)
	require.Zero(t, queuedObservations(api), "a rolled-back write is not an effect")

	attempts := 0
	attributeBeforeCommitHook = func(*gorm.DB) error {
		if attempts++; attempts == 1 {
			return errAttributeRowBusy
		}
		return nil
	}
	_, err = api.SetEntityAttribute(ctx, request())
	require.NoError(t, err)
	require.Equal(t, 2, attempts, "the fixture: the write took two attempts")
	require.Equal(t, 1, queuedObservations(api), "a retried write is one effect")

	attributeBeforeCommitHook = nil
	bad := "not-a-number"
	_, err = api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: string(entity.TypeDevice), Entity: "d-arid",
		Scope: string(AttributeScopeShared), AttrKey: "n", ValueType: string(AttributeValueLong), Value: &bad})
	require.Error(t, err)
	require.Equal(t, 1, queuedObservations(api))
}

// ---- the observer: when the answer cannot be worked out ----

// A read that fails is recorded as UNAVAILABLE. The write it follows had already succeeded.
func TestAFailedObservationIsUnavailableAndTouchesNoEffect(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	_, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	require.NoError(t, api.FlushControlObservations(ctx))
	require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaimHead{}).Where("generation > 0").Update("required_protocol", controlClaimProtocol+1).Error)

	setSharedClimate(t, api, controlWriterCtx("acme", "optimizer", true), "d-arid", "arid") // succeeds
	require.Equal(t, []string{"UNAVAILABLE/OPTIMIZATION/=1"}, observedOn(t, api, ctx, ControlPathSet))
}

// A held group version whose membership is gone might cover the device: the effect is
// recorded as UNAVAILABLE, never as admitted.
func TestAnUnresolvedScopeIsRecordedAsUnavailable(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	_, err := api.PlaceControlHold(ctx, groupHold("arid", 1)) // KEY setpoint
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Where("group_token = ?", "arid").Delete(&EntityGroupMembership{}).Error)
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Where("group_token = ?", "arid").Delete(&EntityGroupFacetRef{}).Error)
	require.NoError(t, api.FlushControlObservations(ctx))
	before := len(controlEventsOf(t, api, ctx))

	agent := controlWriterCtx("acme", "optimizer", true)
	v := "21"
	for _, key := range []string{"setpoint", "unrelated"} {
		_, err := api.SetEntityAttribute(agent, &EntityAttributeSetRequest{EntityType: string(entity.TypeDevice), Entity: "d-arid",
			Scope: string(AttributeScopeShared), AttrKey: key, ValueType: string(AttributeValueString), Value: &v})
		require.NoError(t, err)
	}
	require.NoError(t, api.FlushControlObservations(ctx))
	got := map[string]int64{}
	for _, r := range controlEventsOf(t, api, ctx)[before:] {
		got[r.Outcome] += r.Effects
	}
	require.Equal(t, map[string]int64{ControlOutcomeUnavailable: 1, string(control.OutcomeAdmitted): 1}, got,
		"the key the unresolved hold names is unavailable; a key it does not name is admitted")
}

// ---- the observer: aggregation, the 30 second flush, and its bounds ----

func TestCountsAreBufferedPerHourAndFlushedAdditivelyEveryThirtySeconds(t *testing.T) {
	api, ctx, advance := observationFixture(t)
	held, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	require.NoError(t, api.FlushControlObservations(ctx))
	base := len(controlEventsOf(t, api, ctx))
	wall := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	setObserverClock(api, func() time.Time { return wall })
	agent := controlWriterCtx("acme", "optimizer", true)
	write := func(n int) {
		for i := 0; i < n; i++ {
			setSharedClimate(t, api, agent, "d-arid", "arid")
		}
		api.drainControlObservations(ctx)
	}
	heldRows := func() []ControlClaimEvent {
		var out []ControlClaimEvent
		for _, r := range controlEventsOf(t, api, ctx)[base:] {
			if r.ClaimToken == held.Token {
				out = append(out, r)
			}
		}
		return out
	}

	write(3)
	wall = wall.Add(29 * time.Second)
	require.NoError(t, api.flushControlObservationsIfDue(ctx))
	require.Empty(t, heldRows(), "nothing is written before the flush interval")
	wall = wall.Add(time.Second)
	require.NoError(t, api.flushControlObservationsIfDue(ctx))
	rows := heldRows()
	require.Len(t, rows, 1, "three effects of one kind in one hour are one row")
	require.Equal(t, int64(3), rows[0].Effects)

	// The next flush ADDS to the bucket.
	write(2)
	wall = wall.Add(30 * time.Second)
	require.NoError(t, api.flushControlObservationsIfDue(ctx))
	rows = heldRows()
	require.Len(t, rows, 1)
	require.Equal(t, int64(5), rows[0].Effects, "a flush adds to the stored count; it never replaces it")

	// A second replica's counts land in the same bucket.
	replica := NewApi(api.RDB)
	setSharedClimate(t, replica, agent, "d-arid", "arid")
	require.NoError(t, replica.FlushControlObservations(ctx))
	require.Equal(t, int64(6), heldRows()[0].Effects)

	// The next hour is a new bucket.
	_, err = api.RenewControlHold(ctx, held.Token, controlNow().Add(3*time.Hour))
	require.NoError(t, err)
	advance(time.Hour)
	write(1)
	require.NoError(t, api.FlushControlObservations(ctx))
	rows = heldRows()
	require.Len(t, rows, 2)
	require.Equal(t, int64(1), rows[1].Effects)
	require.True(t, rows[1].BucketHour.Equal(rows[0].BucketHour.Add(time.Hour)))
}

// A flush that fails keeps its counts for the next one.
func TestAFailedFlushKeepsItsCounts(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	held, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	require.NoError(t, api.FlushControlObservations(ctx))
	setSharedClimate(t, api, controlWriterCtx("acme", "optimizer", true), "d-arid", "arid")
	api.drainControlObservations(ctx)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, api.flushControlObservationBuffer(cancelled))
	require.NoError(t, api.FlushControlObservations(ctx))
	var n int64
	for _, r := range controlEventsOf(t, api, ctx) {
		if r.ClaimToken == held.Token {
			n += r.Effects
		}
	}
	require.Equal(t, int64(1), n)
}

// The queue and the buffer are bounded: past the bound an observation is dropped and counted,
// and the caller is never made to wait.
func TestTheObserverIsBounded(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	require.NoError(t, api.FlushControlObservations(ctx))
	dropped := controlAdmissionDropped.WithLabelValues("queue_full")
	before := testutil.ToFloat64(dropped)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < controlObservationQueue+7; i++ {
			api.observeControlEffect(ctx, ControlPathSet, 1, []string{"k"}, control.Stamp{Class: control.ClassManual, Writer: "principal:x"})
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("observing an effect waited on a full queue")
	}
	require.Equal(t, controlObservationQueue, queuedObservations(api))
	require.Equal(t, before+7, testutil.ToFloat64(dropped))

	o := api.controlObserver()
	full := controlAdmissionDropped.WithLabelValues("buffer_full")
	beforeFull := testutil.ToFloat64(full)
	hour := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	for i := 0; i < controlObservationBufferKeys+3; i++ {
		o.add(controlEventKey{tenant: "t", claim: uuid.New().String(), path: ControlPathSet, class: "MANUAL", outcome: "ADMITTED", hour: hour}, 1)
	}
	o.mu.Lock()
	size := len(o.buffer)
	o.mu.Unlock()
	require.Equal(t, controlObservationBufferKeys, size)
	require.Equal(t, beforeFull+3, testutil.ToFloat64(full))
}

// The worker judges and, at a graceful stop, flushes what it holds.
func TestTheWorkerFlushesAtStop(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	held, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	api.StartControlObservation()
	api.StartControlObservation() // starting a started observer does nothing
	setSharedClimate(t, api, controlWriterCtx("acme", "optimizer", true), "d-arid", "arid")
	stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	api.StopControlObservation(stopCtx)
	require.NoError(t, stopCtx.Err(), "the worker stopped in time")
	var n int64
	for _, r := range controlEventsOf(t, api, ctx) {
		if r.ClaimToken == held.Token {
			n += r.Effects
		}
	}
	require.Equal(t, int64(1), n)
	api.StopControlObservation(stopCtx) // stopping a stopped observer does nothing
}

// ---- the worker itself, under traffic that never lets its queue empty ----

// keepObserving hands the observer effects on a held device as fast as it can, so the queue is
// never empty for longer than the worker takes to judge a batch. The returned function ends it.
func keepObserving(t *testing.T, api *Api, ctx context.Context, device uint) func() {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		stamp := control.Stamp{Class: control.ClassOptimization, Writer: "service:optimizer"}
		for {
			select {
			case <-stop:
				return
			default:
				api.observeControlEffect(ctx, ControlPathSet, device, []string{"setpoint"}, stamp)
			}
		}
	}()
	var once sync.Once
	end := func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
	t.Cleanup(end)
	return end
}

// workerFixture is a held device and an observer whose worker flushes every 50 ms.
func workerFixture(t *testing.T) (*Api, context.Context, *ControlClaim, uint) {
	t.Helper()
	api, ctx, _ := observationFixture(t)
	held, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	o := api.controlObserver()
	o.flushInterval, o.tick, o.stopTimeout = 50*time.Millisecond, 10*time.Millisecond, 300*time.Millisecond
	// Registered first, so it runs last: after whatever kept the queue full has ended.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		api.StopControlObservation(ctx)
	})
	return api, ctx, held, controlDeviceID(t, api, ctx, "d-arid")
}

// The REAL worker loop, not its flush helper: while effects arrive faster than they are judged
// the queue is never empty, and the counts must still reach the table on the flush timer.
func TestTheWorkerFlushesOnItsTimerWhileEffectsKeepArriving(t *testing.T) {
	api, ctx, held, device := workerFixture(t)
	keepObserving(t, api, ctx, device)
	api.StartControlObservation()

	flushed := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !flushed; time.Sleep(20 * time.Millisecond) {
		var rows int64
		// A read that collides with the worker's write on this in-memory database is retried.
		err := api.RDB.DB(controlFactContext(ctx)).Model(&ControlClaimEvent{}).Where("claim_token = ?", held.Token).Count(&rows).Error
		flushed = err == nil && rows > 0
	}
	require.True(t, flushed, "no count was written while effects kept arriving: the worker never reached its flush")
}

// The REAL worker loop again: told to stop while effects keep arriving, the worker itself ends,
// well inside the stopper's deadline. A worker that only looked up once its queue was empty
// would still be running when the deadline let the caller go.
func TestStoppingTheWorkerEndsItWhileEffectsKeepArriving(t *testing.T) {
	api, ctx, _, device := workerFixture(t)
	keepObserving(t, api, ctx, device)
	api.StartControlObservation()
	o := api.controlObserver()
	o.runMu.Lock()
	done := o.done
	o.runMu.Unlock()
	time.Sleep(200 * time.Millisecond) // the worker is busy and the queue is full

	stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	begin := time.Now()
	api.StopControlObservation(stopCtx)
	require.Less(t, time.Since(begin), 15*time.Second, "the stop ran to its deadline")
	select {
	case <-done:
	default:
		t.Fatal("the stop returned but the worker is still running")
	}
}

// A stop whose caller gave no deadline is bounded all the same: here the worker cannot finish
// (a pass is stuck), and the stop still returns.
func TestStoppingTheWorkerNeverWaitsWithoutBound(t *testing.T) {
	api, ctx, _, device := workerFixture(t)
	o := api.controlObserver()
	o.work.Lock() // a pass that does not end
	api.StartControlObservation()
	o.runMu.Lock()
	done := o.done
	o.runMu.Unlock()
	api.observeControlEffect(ctx, ControlPathSet, device, []string{"setpoint"}, control.Stamp{Class: control.ClassManual, Writer: "principal:x"})

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		api.StopControlObservation(context.Background())
	}()
	select {
	case <-returned:
	case <-time.After(15 * time.Second):
		t.Fatal("a stop with no deadline waited on a worker that could not finish")
	}
	o.work.Unlock()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the worker did not end once its pass did")
	}
}

// ---- the observer: every other path that commits an effect ----

func TestRestoreAndCopyAreEachObservedOncePerEffect(t *testing.T) {
	api, ctx := configTestApi(t)
	controlObservationTables(t, api, ctx)
	seedDeclaredDevice(t, api, ctx, "prof", "dev", restoreDeclaration)
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dst", DeviceTypeToken: "prof-type"})
	require.NoError(t, err)
	setShared(t, api, ctx, "dev", "interval", AttributeValueLong, "30")
	setShared(t, api, ctx, "dev", "label", AttributeValueString, "north")
	target := desiredOf(t, api, ctx, "dev")
	setShared(t, api, ctx, "dev", "interval", AttributeValueLong, "60")
	setShared(t, api, ctx, "dev", "label", AttributeValueString, "south")
	onDev := plantHold(t, api, ctx, ControlScopeDevice, controlDeviceScopeRef(controlDeviceID(t, api, ctx, "dev")), "principal:holder",
		`[{"kind":"KEY","name":"interval"}]`)
	onDst := plantHold(t, api, ctx, ControlScopeDevice, controlDeviceScopeRef(controlDeviceID(t, api, ctx, "dst")), "principal:holder", pointsAll)
	agent := controlWriterCtx("acme", "optimizer", true)

	cfg, err := api.RestoreDeviceConfiguration(agent, "dev", target.Revision)
	require.NoError(t, err, "a hold refuses nothing in this build")
	require.Equal(t, target.Document, cfg.Desired.Document)
	// Two keys changed in one restore: ONE effect, recorded under the key the hold names.
	require.Equal(t, []string{"WOULD_REFUSE/OPTIMIZATION/" + onDev.Token + "=1"}, observedOn(t, api, ctx, ControlPathRestore))

	// Restoring what the device already holds changes nothing and is not an effect.
	_, err = api.RestoreDeviceConfiguration(agent, "dev", target.Revision)
	require.NoError(t, err)
	require.Equal(t, []string{"WOULD_REFUSE/OPTIMIZATION/" + onDev.Token + "=1"}, observedOn(t, api, ctx, ControlPathRestore))

	copied, err := api.CopyDeviceConfiguration(ctx, "dev", "dst", nil)
	require.NoError(t, err, "a hold refuses nothing in this build")
	require.Equal(t, target.Document, copied.Desired.Document)
	// The copy is judged on its TARGET, written by a person directly.
	require.Equal(t, []string{"MANUAL_OVER_HOLD/MANUAL/" + onDst.Token + "=1"}, observedOn(t, api, ctx, ControlPathCopy))

	// A refused copy commits nothing and is not observed.
	_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "bare"})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "undeclared", DeviceTypeToken: "bare"})
	require.NoError(t, err)
	_, err = api.CopyDeviceConfiguration(ctx, "dev", "undeclared", nil)
	require.Error(t, err)
	require.Zero(t, queuedObservations(api))
}

func TestFacetImportIsObservedPerWrittenRowAndNeverOnADryRun(t *testing.T) {
	api, ctx := facetImportFixture(t)
	controlObservationTables(t, api, ctx)
	held := plantHold(t, api, ctx, ControlScopeDevice, controlDeviceScopeRef(controlDeviceID(t, api, ctx, "d1")), "principal:holder", pointsAll)
	require.NoError(t, api.FlushControlObservations(ctx))
	rows := []*FacetValueImportRow{
		{MemberType: "device", Token: "d1", Key: "floors", Value: "3"},
		{MemberType: "device", Token: "d2", Key: "floors", Value: "bad"},
	}
	agent := controlWriterCtx("acme", "optimizer", true)

	preview, err := api.ImportFacetValues(agent, rows, true)
	require.NoError(t, err)
	require.Equal(t, []string{"SET", "INVALID"}, facetOutcomes(preview))
	require.Zero(t, queuedObservations(api), "a dry run writes nothing and is not observed")

	actual, err := api.ImportFacetValues(agent, rows, false)
	require.NoError(t, err)
	require.Equal(t, []string{"SET", "INVALID"}, facetOutcomes(actual), "a hold refuses nothing in this build")
	require.Equal(t, []string{"WOULD_REFUSE/OPTIMIZATION/" + held.Token + "=1"}, observedOn(t, api, ctx, ControlPathImport))

	again, err := api.ImportFacetValues(agent, rows[:1], false)
	require.NoError(t, err)
	require.Equal(t, []string{"EXISTS"}, facetOutcomes(again))
	require.Equal(t, []string{"WOULD_REFUSE/OPTIMIZATION/" + held.Token + "=1"}, observedOn(t, api, ctx, ControlPathImport),
		"a row that wrote nothing is not an effect")
}

// A posted line is one effect, observed where the line commits and not again in the attribute
// primitive it writes through. A line under a hold is POSTED all the same.
func TestAFleetLineIsObservedOnceWhenItPostsAndIsNeverRefused(t *testing.T) {
	// A lease that lapses DURING the transaction, after the effect was written, rolls the
	// effect back: the line did not post and nothing is observed.
	aborted := postFixture(t, "v1", false)
	aborted.lease.Deadline = time.Now().Add(700 * time.Millisecond)
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "claimed" {
			time.Sleep(900 * time.Millisecond)
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	r := aborted.post(t)
	fleetPostHook = nil
	require.Contains(t, []FleetPostOutcome{FleetPostLeaseExpired, FleetPostRetry}, r.Outcome)
	require.Equal(t, FleetPostingPlanned, aborted.reload(t).Posting)
	require.Zero(t, queuedObservations(aborted.api), "a line that rolled back is not an effect")

	e := postFixture(t, "v1", false)
	controlObservationTables(t, e.api, e.ctx)
	held := plantHold(t, e.api, e.ctx, ControlScopeDevice, controlDeviceScopeRef(e.dev.ID), "principal:holder", pointsAll)
	require.NoError(t, e.api.FlushControlObservations(e.ctx))

	// A lease that had already lapsed never starts: nothing is observed.
	live := e.lease
	e.lease.Deadline = time.Now().Add(-time.Second)
	require.Equal(t, FleetPostLeaseExpired, e.post(t).Outcome)
	require.Zero(t, queuedObservations(e.api))
	e.lease = live

	require.Equal(t, FleetPosted, e.post(t).Outcome, "a hold refuses nothing in this build")
	require.Equal(t, FleetPostingPosted, e.reload(t).Posting)
	attr, ok := attrOf(t, e)
	require.True(t, ok)
	require.Equal(t, "v1", attr.Value.String)
	require.Equal(t, 1, queuedObservations(e.api), "one observation for the line, none for the write beneath it")

	rows := observedOn(t, e.api, e.ctx, ControlPathFleet)
	require.Len(t, rows, 1)
	// A fan-out is a BULK effect: against a hold it would be refused whatever its class.
	require.True(t, strings.HasPrefix(rows[0], "WOULD_REFUSE/") && strings.HasSuffix(rows[0], "/"+held.Token+"=1"), rows[0])
	require.Empty(t, observedOn(t, e.api, e.ctx, ControlPathSet), "the line is not also counted as a direct write")

	// Posting the same line again posts nothing and observes nothing.
	require.NotEqual(t, FleetPosted, e.post(t).Outcome)
	require.Zero(t, queuedObservations(e.api))
}

// ---- the path inventory ----

// Every production caller of the attribute primitive must observe the effect it commits, or be
// listed here with the reason it is not an effect. A new path that writes a device's
// attributes and is added to neither fails this test.
func TestEveryAttributeWritePathIsObserved(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	callers := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		require.NoError(t, err)
		text := string(src)
		if !strings.Contains(text, "api.applyAttributePatchTx(") {
			continue
		}
		callers[file] = strings.Contains(text, "api.observeControlAttributeEffect(") || strings.Contains(text, "api.observeControlEffect(")
	}
	require.Equal(t, map[string]bool{
		"api_attributes.go":            true, // set, unset
		"api_configuration_restore.go": true, // restore, copy
		"api_facet_import.go":          true, // import
		"api_fleet_operation_post.go":  true, // fleet
	}, callers)
	// And the observer is never reached from inside the primitive or the transaction runner,
	// where it would count uncommitted work and maintenance that is not an effect.
	owner, err := os.ReadFile("api_attribute_owner.go")
	require.NoError(t, err)
	require.NotContains(t, string(owner), "observeControl")
}
