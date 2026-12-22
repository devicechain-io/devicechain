// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var controlClaimModels = []any{&ControlClaim{}, &ControlClaimHead{}, &ControlClaimEvent{}}

// controlClock pins the SQLite fixture clock (the store reads it where PostgreSQL reads
// clock_timestamp()) and returns a function that moves it.
func controlClock(t *testing.T) func(time.Duration) {
	t.Helper()
	old := fleetClock
	now := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	fleetClock = func() time.Time { return now }
	t.Cleanup(func() { fleetClock = old })
	return func(d time.Duration) { now = now.Add(d) }
}

// controlFixture is the scoping store with two devices and the group "arid" (climate == "arid",
// published at v1, referenced by nothing): d-arid is a member, d-humid is not.
func controlFixture(t *testing.T) (*Api, context.Context, func(time.Duration)) {
	t.Helper()
	advance := controlClock(t)
	api, ctx := newScopingTestApi(t)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&ControlClaimEvent{}))
	seedDevice(t, api, ctx, "d-arid")
	seedDevice(t, api, ctx, "d-humid")
	setSharedClimate(t, api, ctx, "d-arid", "arid")
	setSharedClimate(t, api, ctx, "d-humid", "humid")
	publishAridGroup(t, api, ctx, "arid")
	return api, ctx, advance
}

func controlNow() time.Time { return fleetClock().UTC() }

func deviceHold(token string) *ControlHoldPlaceRequest {
	return &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeDevice, Token: token},
		Points: []control.Point{{Kind: control.PointAll}}, Reason: "pump service", ExpiresAt: controlNow().Add(time.Hour)}
}

func groupHold(token string, version int32) *ControlHoldPlaceRequest {
	return &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeGroupVersion, Token: token, Version: version},
		Points: []control.Point{{Kind: control.PointKey, Name: "setpoint"}}, Reason: "site work", ExpiresAt: controlNow().Add(time.Hour)}
}

func controlGeneration(t *testing.T, api *Api, ctx context.Context) int64 {
	t.Helper()
	g, err := api.ControlClaimGeneration(ctx)
	require.NoError(t, err)
	return g
}

// groupMaterialized reports the member device tokens of group@version in the read-model and
// whether its reverse index exists.
func groupMaterialized(t *testing.T, api *Api, ctx context.Context, group string, version int32) (members int64, enrolled bool) {
	t.Helper()
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&EntityGroupMembership{}).Where("group_token = ? AND selector_version = ?", group, version).Count(&members).Error)
	var refs int64
	require.NoError(t, db.Model(&EntityGroupFacetRef{}).Where("group_token = ? AND selector_version = ?", group, version).Count(&refs).Error)
	return members, refs > 0
}

// heldMemberTokens returns the device tokens group@version's read-model holds, sorted.
func heldMemberTokens(t *testing.T, api *Api, ctx context.Context, group string, version int32) []string {
	t.Helper()
	db := api.RDB.DB(ctx)
	ids := db.Model(&EntityGroupMembership{}).Select("entity_id").
		Where("group_token = ? AND selector_version = ? AND entity_type = ?", group, version, "device")
	tokens := []string{}
	require.NoError(t, db.Model(&Device{}).Where("id IN (?)", ids).Order("token").Pluck("token", &tokens).Error)
	return tokens
}

// facetKeysOf returns the reverse-index keys group@version is enrolled under, sorted.
func facetKeysOf(t *testing.T, api *Api, ctx context.Context, group string, version int32) []string {
	t.Helper()
	keys := []string{}
	require.NoError(t, api.RDB.DB(ctx).Model(&EntityGroupFacetRef{}).
		Where("group_token = ? AND selector_version = ?", group, version).Order("facet_key").Pluck("facet_key", &keys).Error)
	return keys
}

func setSharedAttr(t *testing.T, api *Api, ctx context.Context, token, key, value string) {
	t.Helper()
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{
		EntityType: "device", Entity: token, Scope: string(AttributeScopeShared), AttrKey: key,
		ValueType: string(AttributeValueString), Value: &value,
	})
	require.NoError(t, err)
}

func clearSharedAttr(t *testing.T, api *Api, ctx context.Context, token, key string) {
	t.Helper()
	deleted, err := api.DeleteEntityAttribute(ctx, "device", token, string(AttributeScopeShared), key)
	require.NoError(t, err)
	require.True(t, deleted)
}

// heldPairFixture holds two published versions, for the caller to tear down: "arid"
// (climate == "arid", which an entity with no attributes does not match) and "fresh"
// (!("retired" in attr), which it does). d-arid is in both; d-humid is in fresh only.
func heldPairFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api, ctx, _ := controlFixture(t)
	createDynamicGroup(t, api, ctx, "fresh", `!("retired" in attr)`)
	_, err := api.PublishEntityGroup(ctx, "fresh", nil, nil, "tester")
	require.NoError(t, err)
	for _, group := range []string{"arid", "fresh"} {
		_, err := api.PlaceControlHold(ctx, groupHold(group, 1))
		require.NoError(t, err)
	}
	requireHeldPairAsPlaced(t, api, ctx)
	return api, ctx
}

// requireHeldPairAsPlaced asserts the rows a placement builds for heldPairFixture's versions:
// the reverse index for every selector key (and the creation marker for the empty-matching
// one) and the exact members.
func requireHeldPairAsPlaced(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	require.Equal(t, []string{"climate"}, facetKeysOf(t, api, ctx, "arid", 1))
	require.Equal(t, []string{createEnrollFacetKey, "retired"}, facetKeysOf(t, api, ctx, "fresh", 1))
	require.Equal(t, []string{"d-arid"}, heldMemberTokens(t, api, ctx, "arid", 1))
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "fresh", 1))
}

// requireHeldPairFollowsAttributes moves both selectors' attributes and asserts exact joins and
// leaves: a restored version that lacks its reverse index keeps its old members whatever
// they write.
func requireHeldPairFollowsAttributes(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1), "d-humid joins arid")
	setSharedClimate(t, api, ctx, "d-arid", "humid")
	require.Equal(t, []string{"d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1), "d-arid leaves arid")

	setSharedAttr(t, api, ctx, "d-arid", "retired", "yes")
	require.Equal(t, []string{"d-humid"}, heldMemberTokens(t, api, ctx, "fresh", 1), "a retired d-arid leaves fresh")
	clearSharedAttr(t, api, ctx, "d-arid", "retired")
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "fresh", 1), "d-arid rejoins fresh")

	// A device created now joins the empty-matching version through the creation marker.
	seedDevice(t, api, ctx, "d-new")
	require.Equal(t, []string{"d-arid", "d-humid", "d-new"}, heldMemberTokens(t, api, ctx, "fresh", 1))
	require.Equal(t, []string{"d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
}

// tearDownHeldVersion removes a held version's rows the way a pod that does not count holds
// does. withMarker leaves instead what an enrollment repair that writes only the creation
// marker and the members leaves behind.
func tearDownHeldVersion(t *testing.T, api *Api, ctx context.Context, group string, withMarker bool) {
	t.Helper()
	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, group, 1))
	require.Empty(t, facetKeysOf(t, api, ctx, group, 1))
	require.Empty(t, heldMemberTokens(t, api, ctx, group, 1))
	if !withMarker {
		return
	}
	db := api.RDB.DB(ctx)
	var g EntityGroup
	require.NoError(t, db.Where("token = ?", group).First(&g).Error)
	require.NoError(t, db.Create(&EntityGroupFacetRef{GroupId: g.ID, SelectorVersion: 1, GroupToken: group,
		MemberType: "device", FacetKey: createEnrollFacetKey}).Error)
	var devices []Device
	require.NoError(t, db.Order("id").Find(&devices).Error)
	for _, d := range devices {
		require.NoError(t, db.Create(&EntityGroupMembership{EntityType: "device", EntityId: d.ID,
			GroupId: g.ID, SelectorVersion: 1, GroupToken: group}).Error)
	}
	require.Equal(t, []string{createEnrollFacetKey}, facetKeysOf(t, api, ctx, group, 1))
}

func TestPlaceControlHoldStoresTheClaimAndMovesTheGeneration(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	require.Zero(t, controlGeneration(t, api, ctx), "a tenant that never held a claim has no generation")

	claim, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	var device Device
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "d-arid").First(&device).Error)

	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.Equal(t, "acme", stored.TenantId)
	require.Equal(t, ControlHolderPrincipal, stored.HolderKind)
	require.Equal(t, "principal:tester", stored.HolderRef)
	require.Equal(t, "tester", stored.CreatedBy)
	require.Equal(t, string(control.PurposeHold), stored.Purpose)
	require.Equal(t, string(control.ClassManual), stored.Class)
	require.Equal(t, string(ControlScopeDevice), stored.ScopeKind)
	require.Equal(t, fmt.Sprint(device.ID), stored.ScopeRef, "a device scope is stored by row id, never by token")
	require.JSONEq(t, `[{"kind":"ALL"}]`, string(stored.Points))
	require.Equal(t, "pump service", stored.Reason)
	require.True(t, stored.AcquiredAt.Equal(controlNow()))
	require.True(t, stored.LeaseUntil.Equal(controlNow().Add(time.Hour)))
	require.True(t, stored.MaxUntil.Equal(controlNow().Add(MaxControlHoldDuration)))
	require.Equal(t, int64(1), stored.AcquiredGeneration)
	require.False(t, stored.ReleasedAt.Valid)
	require.True(t, stored.LiveAt(controlNow()))

	var head ControlClaimHead
	require.NoError(t, api.RDB.DB(ctx).First(&head).Error)
	require.Equal(t, int64(1), head.Generation)
	require.Equal(t, int32(controlClaimProtocol), head.RequiredProtocol)

	second, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	require.Equal(t, "arid@1", second.ScopeRef)
	require.Equal(t, rdb.Anchors{"group:arid"}, second.ScopeAnchors)
	require.JSONEq(t, `[{"kind":"KEY","name":"setpoint"}]`, string(second.Points))
	require.Equal(t, int64(2), second.AcquiredGeneration)
	require.Equal(t, int64(2), controlGeneration(t, api, ctx))
}

// Every change to a claim row moves the tenant's generation by exactly one, and a call that
// changes nothing moves nothing. A reader validates its cached claims against this number.
func TestEveryControlClaimChangeMovesTheGenerationOnce(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	step := func(want int64, what string) {
		t.Helper()
		require.Equal(t, want, controlGeneration(t, api, ctx), what)
	}
	device, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	step(1, "a device placement")
	group, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	step(2, "a group placement")

	renewed, err := api.RenewControlHold(ctx, device.Token, controlNow().Add(2*time.Hour))
	require.NoError(t, err)
	require.True(t, renewed.LeaseUntil.Equal(controlNow().Add(2*time.Hour)))
	require.Equal(t, int64(1), renewed.AcquiredGeneration, "a renewal keeps the claim's place in the acquisition order")
	step(3, "a renewal")
	_, err = api.RenewControlHold(ctx, group.Token, controlNow().Add(30*time.Minute))
	require.NoError(t, err)
	step(4, "a group renewal")

	released, err := api.ReleaseControlHold(ctx, device.Token)
	require.NoError(t, err)
	require.True(t, released.ReleasedAt.Valid)
	require.Equal(t, sql.NullString{String: "tester", Valid: true}, released.ReleasedBy)
	require.Equal(t, sql.NullString{String: ControlReleaseReleased, Valid: true}, released.ReleaseReason)
	require.Equal(t, sql.NullInt64{Int64: 5, Valid: true}, released.ReleasedGeneration)
	step(5, "a release")

	again, err := api.ReleaseControlHold(ctx, device.Token)
	require.NoError(t, err)
	require.True(t, again.ReleasedAt.Time.Equal(released.ReleasedAt.Time), "releasing a released hold changes nothing")
	step(5, "a release that changed nothing")

	_, err = api.RenewControlHold(ctx, device.Token, controlNow().Add(time.Hour))
	require.ErrorIs(t, err, ErrControlHoldNotLive)
	_, err = api.PlaceControlHold(ctx, &ControlHoldPlaceRequest{Scope: ControlScope{Kind: ControlScopeDevice, Token: "d-arid"}})
	require.ErrorIs(t, err, ErrInvalidControlHold)
	step(5, "a refused change")

	n, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	step(5, "a sweep with nothing lapsed")
	advance(time.Hour)
	n, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	step(6, "a sweep that marked a lapse")
	swept, err := api.ControlClaimByToken(ctx, group.Token)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: ControlReleaseExpired, Valid: true}, swept.ReleaseReason)
	require.Equal(t, sql.NullInt64{Int64: 6, Valid: true}, swept.ReleasedGeneration)
	require.False(t, swept.ReleasedBy.Valid, "nobody released a hold that lapsed")
}

func TestControlHoldBounds(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	key := func(name string) control.Point { return control.Point{Kind: control.PointKey, Name: name} }
	many := make([]control.Point, MaxControlClaimPoints+1)
	for i := range many {
		many[i] = key(fmt.Sprintf("k%d", i))
	}
	cases := map[string]func(*ControlHoldPlaceRequest){
		"an expiry past seven days":   func(r *ControlHoldPlaceRequest) { r.ExpiresAt = controlNow().Add(MaxControlHoldDuration + time.Second) },
		"an expiry that has passed":   func(r *ControlHoldPlaceRequest) { r.ExpiresAt = controlNow() },
		"no expiry":                   func(r *ControlHoldPlaceRequest) { r.ExpiresAt = time.Time{} },
		"an empty reason":             func(r *ControlHoldPlaceRequest) { r.Reason = " \t" },
		"a reason over the bound":     func(r *ControlHoldPlaceRequest) { r.Reason = strings.Repeat("r", MaxControlHoldReasonBytes+1) },
		"no points":                   func(r *ControlHoldPlaceRequest) { r.Points = nil },
		"too many points":             func(r *ControlHoldPlaceRequest) { r.Points = many },
		"the reserved FAMILY pattern": func(r *ControlHoldPlaceRequest) { r.Points = []control.Point{{Kind: "FAMILY", Name: "hvac"}} },
		"ALL beside a key":            func(r *ControlHoldPlaceRequest) { r.Points = []control.Point{{Kind: control.PointAll}, key("a")} },
		"a key named twice":           func(r *ControlHoldPlaceRequest) { r.Points = []control.Point{key("a"), key("a")} },
		"a key with no name":          func(r *ControlHoldPlaceRequest) { r.Points = []control.Point{key("")} },
		"a key over the stored bound": func(r *ControlHoldPlaceRequest) { r.Points = []control.Point{key(strings.Repeat("k", 257))} },
		"an AREA scope":               func(r *ControlHoldPlaceRequest) { r.Scope.Kind = "AREA" },
		"an ASSET scope":              func(r *ControlHoldPlaceRequest) { r.Scope.Kind = "ASSET" },
		"a device scope with version": func(r *ControlHoldPlaceRequest) { r.Scope.Version = 1 },
		"a group scope with no version": func(r *ControlHoldPlaceRequest) {
			r.Scope = ControlScope{Kind: ControlScopeGroupVersion, Token: "arid"}
		},
	}
	for name, mutate := range cases {
		req := deviceHold("d-arid")
		mutate(req)
		_, err := api.PlaceControlHold(ctx, req)
		require.ErrorIs(t, err, ErrInvalidControlHold, name)
	}
	_, err := api.PlaceControlHold(ctx, nil)
	require.ErrorIs(t, err, ErrInvalidControlHold)
	require.Zero(t, countOf(t, api, ctx, &ControlClaim{}), "a refused placement stores nothing")
	require.Zero(t, controlGeneration(t, api, ctx), "and moves no generation")

	// The edges that are allowed: exactly seven days, a reason at the bound, the most points.
	atBound := deviceHold("d-arid")
	atBound.ExpiresAt = controlNow().Add(MaxControlHoldDuration)
	atBound.Reason = strings.Repeat("r", MaxControlHoldReasonBytes)
	atBound.Points = many[:MaxControlClaimPoints]
	claim, err := api.PlaceControlHold(ctx, atBound)
	require.NoError(t, err)

	// A renewal moves the expiry inside the hold's own window, never past it.
	_, err = api.RenewControlHold(ctx, claim.Token, claim.MaxUntil.Add(time.Microsecond))
	require.ErrorIs(t, err, ErrInvalidControlHold)
	_, err = api.RenewControlHold(ctx, claim.Token, controlNow())
	require.ErrorIs(t, err, ErrInvalidControlHold)
	_, err = api.RenewControlHold(ctx, claim.Token, controlNow().Add(time.Minute))
	require.NoError(t, err)
}

func TestControlScopeMustResolve(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	static := string(MembershipStatic)
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "listed", MemberType: "device", MembershipMode: &static})
	require.NoError(t, err)
	dynamic, areas := string(MembershipDynamic), `attr["zone"] == "north"`
	_, err = api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "zones", MemberType: "area", MembershipMode: &dynamic, Selector: &areas})
	require.NoError(t, err)
	_, err = api.PublishEntityGroup(ctx, "zones", nil, nil, "tester")
	require.NoError(t, err)
	createDynamicGroup(t, api, ctx, "draft", `attr["climate"] == "arid"`)

	for name, scope := range map[string]ControlScope{
		"an unknown device":              {Kind: ControlScopeDevice, Token: "nope"},
		"an unknown group":               {Kind: ControlScopeGroupVersion, Token: "nope", Version: 1},
		"a version never published":      {Kind: ControlScopeGroupVersion, Token: "arid", Version: 2},
		"a group that was not published": {Kind: ControlScopeGroupVersion, Token: "draft", Version: 1},
		"a static group":                 {Kind: ControlScopeGroupVersion, Token: "listed", Version: 1},
		"a group of areas":               {Kind: ControlScopeGroupVersion, Token: "zones", Version: 1},
	} {
		req := deviceHold("d-arid")
		req.Scope = scope
		_, err := api.PlaceControlHold(ctx, req)
		require.ErrorIs(t, err, ErrControlScopeUnresolved, name)
	}
	require.Zero(t, countOf(t, api, ctx, &ControlClaim{}))
}

func TestLiveControlClaimsAreBoundedPerTenant(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	rows := make([]ControlClaim, 0, MaxLiveControlClaims)
	for i := 0; i < MaxLiveControlClaims; i++ {
		rows = append(rows, ControlClaim{Token: fmt.Sprintf("seed-%d", i), HolderKind: ControlHolderPrincipal, HolderRef: "principal:tester",
			Purpose: string(control.PurposeHold), Class: string(control.ClassManual), ScopeKind: string(ControlScopeDevice), ScopeRef: "999999",
			Points: []byte(`[{"kind":"ALL"}]`), Reason: "seed", AcquiredAt: controlNow(), LeaseUntil: controlNow().Add(time.Hour),
			MaxUntil: controlNow().Add(MaxControlHoldDuration), AcquiredGeneration: 1, ScopeAnchors: rdb.Anchors{}, CreatedBy: "tester"})
	}
	require.NoError(t, api.RDB.DB(ctx).CreateInBatches(rows, 100).Error)

	_, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	var over *limit.Error
	require.ErrorAs(t, err, &over, "the 1001st live claim is refused")
	require.Equal(t, MaxLiveControlClaims, over.Max)

	// Another tenant's claims do not count against this one.
	other := attributeTestTenant("globex")
	_, err = api.CreateDeviceType(other, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	seedDevice(t, api, other, "d-other")
	_, err = api.PlaceControlHold(other, deviceHold("d-other"))
	require.NoError(t, err)

	// A released claim frees its place.
	require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaim{}).Where("token = ?", "seed-0").Update("released_at", controlNow()).Error)
	_, err = api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	_, err = api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.ErrorAs(t, err, &over)

	// And so does a lapse, with no write: live is judged against the clock.
	advance(2 * time.Hour)
	_, err = api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
}

func TestControlHoldExpiryIsPassive(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	claim, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	live := func() int {
		t.Helper()
		found, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
		require.NoError(t, err)
		return len(found.Results)
	}
	require.Equal(t, 1, live())
	advance(time.Hour - time.Microsecond)
	require.Equal(t, 1, live(), "live until the lease, to the microsecond")
	advance(time.Microsecond)
	require.Zero(t, live(), "a lease that ends now is not live now")

	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.False(t, stored.ReleasedAt.Valid, "the lapse wrote nothing")
	require.False(t, stored.LiveAt(controlNow()))
	require.Equal(t, int64(1), controlGeneration(t, api, ctx), "and moved no generation")
	all, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{})
	require.NoError(t, err)
	require.Len(t, all.Results, 1, "the lapsed claim is still listed as history")

	_, err = api.RenewControlHold(ctx, claim.Token, controlNow().Add(time.Hour))
	require.ErrorIs(t, err, ErrControlHoldNotLive, "a lapsed hold is not renewed back to life")
	released, err := api.ReleaseControlHold(ctx, claim.Token)
	require.NoError(t, err)
	require.True(t, released.ReleasedAt.Valid, "releasing a lapsed hold records the release")
}

func TestControlClaimsListFiltersByScope(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	arid, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	humid, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	group, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	tokens := func(c ControlClaimSearchCriteria) []string {
		t.Helper()
		found, err := api.ControlClaims(ctx, c)
		require.NoError(t, err)
		out := []string{}
		for _, r := range found.Results {
			out = append(out, r.Token)
		}
		return out
	}
	require.Equal(t, []string{group.Token, humid.Token, arid.Token}, tokens(ControlClaimSearchCriteria{}), "newest acquisition first")
	require.Equal(t, []string{arid.Token}, tokens(ControlClaimSearchCriteria{Scope: &ControlScope{Kind: ControlScopeDevice, Token: "d-arid"}}))
	require.Equal(t, []string{group.Token}, tokens(ControlClaimSearchCriteria{Scope: &ControlScope{Kind: ControlScopeGroupVersion, Token: "arid", Version: 1}}))
	require.Empty(t, tokens(ControlClaimSearchCriteria{Scope: &ControlScope{Kind: ControlScopeDevice, Token: "nope"}}), "an unknown scope finds nothing")
	_, err = api.ControlClaims(ctx, ControlClaimSearchCriteria{Scope: &ControlScope{Kind: "AREA", Token: "x"}})
	require.ErrorIs(t, err, ErrInvalidControlHold, "an unsupported scope kind is an error, not an empty answer")

	// A device deleted and created again under the same token is another device: the claim on
	// the first one does not cover it.
	_, err = api.DeleteDevice(ctx, "d-humid")
	require.NoError(t, err)
	seedDevice(t, api, ctx, "d-humid")
	require.Empty(t, tokens(ControlClaimSearchCriteria{Scope: &ControlScope{Kind: ControlScopeDevice, Token: "d-humid"}}))
}

func TestControlClaimsAreTenantIsolated(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	claim, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)

	other := attributeTestTenant("globex")
	found, err := api.ControlClaims(other, ControlClaimSearchCriteria{})
	require.NoError(t, err)
	require.Empty(t, found.Results)
	_, err = api.ControlClaimByToken(other, claim.Token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.RenewControlHold(other, claim.Token, controlNow().Add(2*time.Hour))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.ReleaseControlHold(other, claim.Token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.PlaceControlHold(other, deviceHold("d-arid"))
	require.ErrorIs(t, err, ErrControlScopeUnresolved, "another tenant's device does not resolve")
	require.Zero(t, controlGeneration(t, api, other), "the generation is the tenant's own")
	n, err := api.SweepExpiredControlClaims(other)
	require.NoError(t, err)
	require.Zero(t, n)

	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.True(t, stored.LiveAt(controlNow()), "nothing the other tenant did touched it")
	require.Equal(t, int64(1), controlGeneration(t, api, ctx))

	// Fail closed: no tenant in the context reads nothing.
	var rows []ControlClaim
	require.Error(t, api.RDB.Database.Find(&rows).Error)
	_, err = api.SweepExpiredControlClaims(context.Background())
	require.Error(t, err)
}

// Only a person under their own first-party sign-in holds control. An empty writer is never a
// holder, and neither is an agent, a service account or a platform service.
func TestOnlyAPersonHoldsControl(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	as := func(c *auth.Claims) context.Context {
		return auth.WithClaims(core.WithTenant(context.Background(), "acme"), c)
	}
	subject := func(c *auth.Claims, sub string) *auth.Claims {
		c.Subject = sub
		return c
	}
	for name, caller := range map[string]context.Context{
		"no token":          core.WithTenant(context.Background(), "acme"),
		"a nameless token":  as(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme"}),
		"an agent":          as(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "tester", ClientId: "agent-1"}),
		"a service account": as(subject(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: auth.ServiceAccountSubjectPrefix + "bot"}, auth.ServiceAccountSubjectPrefix+"bot")),
		"a service":         as(subject(&auth.Claims{TokenType: auth.TokenTypeService, Tenant: "acme"}, "event-processing")),
	} {
		_, err := api.PlaceControlHold(caller, deviceHold("d-arid"))
		require.ErrorIs(t, err, ErrInvalidControlHold, name)
	}
	require.Zero(t, countOf(t, api, ctx, &ControlClaim{}))

	claim, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	agent := as(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "tester", ClientId: "agent-1"})
	_, err = api.RenewControlHold(agent, claim.Token, controlNow().Add(2*time.Hour))
	require.ErrorIs(t, err, ErrInvalidControlHold)
	_, err = api.ReleaseControlHold(agent, claim.Token)
	require.ErrorIs(t, err, ErrInvalidControlHold)

	// Another person may release it: release follows access, never who placed the hold.
	colleague := as(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "colleague"})
	released, err := api.ReleaseControlHold(colleague, claim.Token)
	require.NoError(t, err)
	require.Equal(t, "colleague", released.ReleasedBy.String)
	require.Equal(t, "principal:tester", released.HolderRef)
}

// The stored row maps onto core/control's arbitration value so that the three rulings hold on
// what this store actually writes: the holder's own effect is exempt only at the claim's class
// or above, an empty writer is never the holder, and an equal-class bulk effect by a person is
// refused only by a HOLD.
func TestStoredControlHoldArbitratesAsRuled(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	placed, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	stored, err := api.ControlClaimByToken(ctx, placed.Token)
	require.NoError(t, err)
	claim := stored.Claim()
	require.Equal(t, control.Claim{Token: stored.Token, Holder: "principal:tester", Purpose: control.PurposeHold,
		Class: control.ClassManual, LeaseUntil: stored.LeaseUntil, AcquiredGeneration: stored.AcquiredGeneration}, claim)

	admit := func(class control.Class, writer string, kind control.Kind, c control.Claim) control.Verdict {
		return control.Admit(control.Effect{Stamp: control.Stamp{Class: class, Writer: writer}, Kind: kind}, []control.Claim{c}, controlNow())
	}
	holder, colleague := "principal:tester", "principal:colleague"

	require.Equal(t, control.OutcomeAdmitted, admit(control.ClassManual, holder, control.KindDirect, claim).Outcome)
	require.Equal(t, control.Verdict{Outcome: control.OutcomeWouldRefuse, Code: control.CodeControlHold, Claim: claim},
		admit(control.ClassManual, holder, control.KindBulk, claim))
	v := admit(control.ClassOptimization, holder, control.KindDirect, claim)
	require.Equal(t, control.OutcomeWouldRefuse, v.Outcome, "the holder's name on a lower-class effect (their agent) is not exempt")
	require.Equal(t, control.CodeControlHold, v.Code)
	require.Equal(t, stored.Token, v.Claim.Token)
	v = admit(control.ClassSchedule, holder, control.KindDirect, claim)
	require.Equal(t, control.OutcomeWouldRefuse, v.Outcome)

	require.Equal(t, control.OutcomeManualOverHold, admit(control.ClassManual, "", control.KindDirect, claim).Outcome,
		"an empty writer is never the holder: it is judged as anyone else at its class")
	require.Equal(t, control.OutcomeWouldRefuse, admit(control.ClassManual, "", control.KindBulk, claim).Outcome)

	require.Equal(t, control.OutcomeManualOverHold, admit(control.ClassManual, colleague, control.KindDirect, claim).Outcome)
	v = admit(control.ClassManual, colleague, control.KindBulk, claim)
	require.Equal(t, control.OutcomeWouldRefuse, v.Outcome, "a HOLD refuses an equal-class bulk effect by another person")
	require.Equal(t, control.CodeControlHold, v.Code)
	standing := claim
	standing.Purpose = control.PurposeStanding
	require.Equal(t, control.OutcomeAdmitted, admit(control.ClassManual, colleague, control.KindBulk, standing).Outcome,
		"and only a HOLD does: another purpose at the same human class is shared")

	require.Equal(t, control.OutcomeAdmitted, v.Effective(), "nothing refuses in this build")

	covers := func(key string) bool {
		t.Helper()
		ok, err := stored.Covers(key)
		require.NoError(t, err)
		return ok
	}
	require.True(t, covers("setpoint"))
	require.False(t, covers("mode"))
	require.False(t, covers(""))
	all := ControlClaim{Points: []byte(`[{"kind":"ALL"}]`)}
	ok, err := all.Covers("anything")
	require.NoError(t, err)
	require.True(t, ok)
	for _, unreadable := range []string{`[]`, `{}`, `[{"kind":"FAMILY","name":"hvac"}]`, `not json`} {
		_, err := (&ControlClaim{Points: []byte(unreadable)}).Covers("setpoint")
		require.Error(t, err, "points this build cannot read are an error, never 'not covered': %s", unreadable)
	}

	advance(time.Hour)
	require.Equal(t, control.OutcomeAdmitted, admit(control.ClassOptimization, colleague, control.KindBulk, claim).Outcome,
		"a lapsed lease decides nothing")
}

// A held group version is a reference in the enrollment refcount: its membership is
// materialized with the hold and stays while any reference stands.
func TestControlHoldKeepsItsGroupVersionMaterialized(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled, "nothing references the group yet")

	first, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members, "the hold materialized the version's members (d-arid)")
	require.True(t, enrolled)

	// Membership is maintained while held: a device that starts matching joins.
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	members, _ = groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(2), members)

	second, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	_, err = api.ReleaseControlHold(ctx, first.Token)
	require.NoError(t, err)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled, "the second hold still references it")

	// Another kind of reference comes and goes; the hold alone keeps the rows.
	_, err = api.SetEntityGroupAccessScope(ctx, "arid", true)
	require.NoError(t, err)
	_, err = api.SetEntityGroupAccessScope(ctx, "arid", false)
	require.NoError(t, err)
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(2), members, "removing the access scope must not tear down what a hold still reads")
	require.True(t, enrolled)

	_, err = api.ReleaseControlHold(ctx, second.Token)
	require.NoError(t, err)
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members, "the last reference went, and the rows with it")
	require.False(t, enrolled)
}

func TestReleasingAHoldLeavesAnotherReferenceItsRows(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	_, err := api.SetEntityGroupAccessScope(ctx, "arid", true)
	require.NoError(t, err)
	claim, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	_, err = api.ReleaseControlHold(ctx, claim.Token)
	require.NoError(t, err)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members, "the access scope still reads the rows the released hold shared")
	require.True(t, enrolled)
}

// A lapsed hold keeps counting as a reference until the sweep marks it, and the sweep that
// marks it tears the rows down in the same transaction.
func TestExpiredControlHoldLetsItsGroupVersionGo(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	lapsing, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	longer := groupHold("arid", 1)
	longer.ExpiresAt = controlNow().Add(3 * time.Hour)
	_, err = api.PlaceControlHold(ctx, longer)
	require.NoError(t, err)

	advance(2 * time.Hour)
	_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled)
	n, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled, "the longer hold is live and still references the version")
	swept, err := api.ControlClaimByToken(ctx, lapsing.Token)
	require.NoError(t, err)
	require.Equal(t, ControlReleaseExpired, swept.ReleaseReason.String)

	advance(2 * time.Hour)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled, "a lapse writes nothing, so the rows wait for the sweep")
	n, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled)
	n, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a marked claim is not swept twice")
}

// A pod of the previous release does not know the hold reference and may tear a held version's
// rows down. The next renewal puts them back.
func TestRenewingAHoldRematerializesAVersionAnOlderPodTornDown(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	claim, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "arid", 1))
	_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled)

	_, err = api.RenewControlHold(ctx, claim.Token, controlNow().Add(2*time.Hour))
	require.NoError(t, err)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members)
	require.True(t, enrolled)
}

// v110RemoveAccessScope does what a pod of the previous release does when a group stops being an
// access scope: clear the flag, count the references THAT release knows (live rules and the
// access scope, never a hold), and tear the version down when it counts none.
func v110RemoveAccessScope(t *testing.T, api *Api, ctx context.Context, token string, version int32) {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var group EntityGroup
		if err := tx.Where("token = ?", token).First(&group).Error; err != nil {
			return err
		}
		if err := api.lockMembershipFamily(ctx, tx, group.MemberType); err != nil {
			return err
		}
		if err := tx.Model(&EntityGroup{}).Where("id = ?", group.ID).Update("access_scope_at", nil).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&DetectionRuleScopeRef{}).Where("group_token = ? AND group_version = ?", token, version).Count(&n).Error; err != nil {
			return err
		}
		access, err := accessReferenceOnTx(tx, token, version)
		if err != nil {
			return err
		}
		if access {
			n++
		}
		if n > 0 {
			return nil
		}
		_, _, err = api.deregisterGroupVersionOnTx(ctx, tx, group.ID, version)
		return err
	}))
}

// 🔴 THE ROLLING-UPGRADE WINDOW, AND ITS BOUND. A pod of the previous release removes a held
// group version's last other reference, counts zero and tears the membership down under a live
// hold. Reading the claim repairs nothing; the next sweep pass does, without anyone renewing.
func TestControlSweepRestoresAHeldVersionAnOlderPodTornDown(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	_, err := api.SetEntityGroupAccessScope(ctx, "arid", true)
	require.NoError(t, err)
	claim, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	other, err := api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)

	v110RemoveAccessScope(t, api, ctx, "arid", 1)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members, "the older pod saw no reference it knows and tore the rows down")
	require.False(t, enrolled)

	// Reads do not repair: this is the window.
	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.True(t, stored.LiveAt(controlNow()))
	_, err = api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
	require.NoError(t, err)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled)

	generation := controlGeneration(t, api, ctx)
	n, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "nothing lapsed; the pass still re-asserts what is held")
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members, "one sweep pass restored the held version's members, with no renewal")
	require.True(t, enrolled)
	require.Equal(t, generation+1, controlGeneration(t, api, ctx), "restored coverage must move the claim generation")
	for _, token := range []string{claim.Token, other.Token} {
		stored, err = api.ControlClaimByToken(ctx, token)
		require.NoError(t, err)
		require.False(t, stored.ReleasedAt.Valid)
	}

	// The restored version is maintained again, joins and leaves both, and a healthy pass
	// changes nothing.
	require.Equal(t, []string{"climate"}, facetKeysOf(t, api, ctx, "arid", 1), "the reverse index came back with the members")
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
	setSharedClimate(t, api, ctx, "d-arid", "humid")
	require.Equal(t, []string{"d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
	setSharedClimate(t, api, ctx, "d-arid", "arid")
	n, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))

	// A released hold is not re-asserted: the pass must not resurrect what nothing references.
	_, err = api.ReleaseControlHold(ctx, claim.Token)
	require.NoError(t, err)
	_, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled)
}

// The sweep rebuilds a held version in full, both one an older pod left with no rows and one
// left with only the creation marker and members (what an enrollment repair that does not
// rebuild leaves): the marker is not enrollment, so it must not stop the rebuild.
func TestControlSweepRebuildsAHeldVersionInFull(t *testing.T) {
	for _, withMarker := range []bool{false, true} {
		t.Run(fmt.Sprintf("marker=%v", withMarker), func(t *testing.T) {
			api, ctx := heldPairFixture(t)
			tearDownHeldVersion(t, api, ctx, "arid", withMarker)
			tearDownHeldVersion(t, api, ctx, "fresh", withMarker)

			generation := controlGeneration(t, api, ctx)
			n, err := api.SweepExpiredControlClaims(ctx)
			require.NoError(t, err)
			require.Zero(t, n)
			requireHeldPairAsPlaced(t, api, ctx)
			require.Equal(t, generation+1, controlGeneration(t, api, ctx), "a sweep repair moves the claim head")
			requireHeldPairFollowsAttributes(t, api, ctx)
		})
	}
}

func TestControlSweepRollsBackCoverageWhenTheHeadWriteFails(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	_, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "arid", 1))
	generation := controlGeneration(t, api, ctx)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec(`CREATE TRIGGER refuse_claim_head_update
		BEFORE UPDATE ON control_claim_heads
		BEGIN SELECT RAISE(ABORT, 'claim head update refused'); END`).Error)

	_, err = api.SweepExpiredControlClaims(ctx)
	require.ErrorContains(t, err, "claim head update refused")
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members, "the failed head update must roll back the member rows")
	require.False(t, enrolled, "the failed head update must roll back the reverse index")
	require.Equal(t, generation, controlGeneration(t, api, ctx))

	require.NoError(t, db.Exec(`DROP TRIGGER refuse_claim_head_update`).Error)
	_, err = api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Equal(t, int64(1), members)
	require.True(t, enrolled)
	require.Equal(t, generation+1, controlGeneration(t, api, ctx))
}

// The startup enrollment repair rebuilds a held version an older pod tore down by the same
// registration a placement does: the reverse index for every selector key, not only the
// creation marker, so the restored membership keeps following its members' attributes. Both
// kinds of selector: one an entity with no attributes does not match (which the marker-only
// repair skips altogether) and one it does.
func TestStartupRepairRestoresAHeldVersionInFull(t *testing.T) {
	for _, withMarker := range []bool{false, true} {
		t.Run(fmt.Sprintf("marker=%v", withMarker), func(t *testing.T) {
			api, ctx := heldPairFixture(t)
			tearDownHeldVersion(t, api, ctx, "arid", withMarker)
			tearDownHeldVersion(t, api, ctx, "fresh", withMarker)

			generation := controlGeneration(t, api, ctx)
			before, err := api.ReadControlFloor(ctx)
			require.NoError(t, err)
			require.NoError(t, api.ReconcileMembershipEnrollment(context.Background()))
			requireHeldPairAsPlaced(t, api, ctx)
			require.Equal(t, generation, controlGeneration(t, api, ctx), "a repair changes no claim")
			after, err := api.ReadControlFloor(ctx)
			require.NoError(t, err)
			require.Greater(t, after.CoverageEpoch, before.CoverageEpoch)
			requireHeldPairFollowsAttributes(t, api, ctx)
		})
	}
}

// A held version whose selector references two keys and whose reverse index lost the row of
// ONE of them is torn down too: a row under the other key is not enrollment. Both repairers
// rebuild it, and the restored version follows writes to the key whose row was missing.
func TestRepairRebuildsAHeldVersionMissingOneSelectorKey(t *testing.T) {
	for _, repairer := range []string{"sweep", "startup"} {
		for _, missing := range []string{"climate", "retired"} {
			t.Run(repairer+"/"+missing, func(t *testing.T) {
				api, ctx, _ := controlFixture(t)
				createDynamicGroup(t, api, ctx, "dry", `attr["climate"] == "arid" && !("retired" in attr)`)
				_, err := api.PublishEntityGroup(ctx, "dry", nil, nil, "tester")
				require.NoError(t, err)
				_, err = api.PlaceControlHold(ctx, groupHold("dry", 1))
				require.NoError(t, err)
				require.Equal(t, []string{"climate", "retired"}, facetKeysOf(t, api, ctx, "dry", 1))
				require.Equal(t, []string{"d-arid"}, heldMemberTokens(t, api, ctx, "dry", 1))
				require.NoError(t, api.RDB.DB(ctx).Unscoped().
					Where("group_token = ? AND selector_version = ? AND facet_key = ?", "dry", 1, missing).
					Delete(&EntityGroupFacetRef{}).Error)
				require.NotContains(t, facetKeysOf(t, api, ctx, "dry", 1), missing, "negative control: the key's row is gone")

				if repairer == "sweep" {
					n, err := api.SweepExpiredControlClaims(ctx)
					require.NoError(t, err)
					require.Zero(t, n)
				} else {
					require.NoError(t, api.ReconcileMembershipEnrollment(context.Background()))
				}
				require.Equal(t, []string{"climate", "retired"}, facetKeysOf(t, api, ctx, "dry", 1), "the missing key's row is back")

				setSharedAttr(t, api, ctx, "d-arid", "retired", "yes")
				require.Empty(t, heldMemberTokens(t, api, ctx, "dry", 1), "a retired d-arid leaves dry")
				clearSharedAttr(t, api, ctx, "d-arid", "retired")
				require.Equal(t, []string{"d-arid"}, heldMemberTokens(t, api, ctx, "dry", 1), "d-arid rejoins dry")
				setSharedClimate(t, api, ctx, "d-humid", "arid")
				require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "dry", 1), "d-humid joins dry")
				setSharedClimate(t, api, ctx, "d-arid", "humid")
				require.Equal(t, []string{"d-humid"}, heldMemberTokens(t, api, ctx, "dry", 1), "d-arid leaves dry")
			})
		}
	}
}

// Negative control: with no hold (and no other reference) the repair leaves a version alone,
// and a released hold is not restored.
func TestStartupRepairLeavesAnUnheldVersionAlone(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	createDynamicGroup(t, api, ctx, "loose", `!("retired" in attr)`)
	_, err := api.PublishEntityGroup(ctx, "loose", nil, nil, "tester")
	require.NoError(t, err)
	claim, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	_, err = api.ReleaseControlHold(ctx, claim.Token)
	require.NoError(t, err)
	require.NoError(t, api.ReconcileMembershipEnrollment(context.Background()))
	for _, group := range []string{"loose", "arid"} {
		members, enrolled := groupMaterialized(t, api, ctx, group, 1)
		require.Zero(t, members, group)
		require.False(t, enrolled, group)
	}
}

// A group can still be deleted while held (nothing in this build makes a hold a reason to
// refuse a delete). The claim then no longer resolves: it cannot be renewed, a new hold cannot
// be placed on the scope, and it can always be released.
func TestAHoldOnADeletedGroupStaysReleasable(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	first, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	second, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	deleted, err := api.DeleteEntityGroup(ctx, "arid")
	require.NoError(t, err)
	require.True(t, deleted)
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled)

	_, err = api.RenewControlHold(ctx, first.Token, controlNow().Add(2*time.Hour))
	require.ErrorIs(t, err, ErrControlScopeUnresolved)
	_, err = api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.ErrorIs(t, err, ErrControlScopeUnresolved)
	n, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err, "the sweep steps over a held scope that no longer resolves")
	require.Zero(t, n)
	generation := controlGeneration(t, api, ctx)
	released, err := api.ReleaseControlHold(ctx, first.Token)
	require.NoError(t, err, "a hold whose scope is gone, with another still unreleased on it, is releasable")
	require.True(t, released.ReleasedAt.Valid)
	require.Equal(t, generation+1, controlGeneration(t, api, ctx))
	_, err = api.ReleaseControlHold(ctx, second.Token)
	require.NoError(t, err)
}

// The lock order is family before claims, and no device lock after claims. The helpers refuse
// the wrong order on every dialect, so a transaction that takes it fails here rather than
// deadlocking in production.
func TestControlClaimLockOrderIsFamilyBeforeClaims(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	var device Device
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "d-arid").First(&device).Error)

	err := api.runControlClaimTx(ctx, false, func(tx *gorm.DB, _ time.Time) error {
		require.True(t, controlClaimTxStateOf(tx).claims)
		require.ErrorIs(t, api.lockMembershipFamily(ctx, tx, "device"), errControlClaimLockOrder, "a family taken after the claims lock")
		_, err := lockCreatedDeviceForMembership(tx, device.ID)
		require.ErrorIs(t, err, errControlClaimLockOrder, "a device lock after the claims lock")
		require.ErrorIs(t, controlClaimLockOrderOK(tx, ""), errControlClaimLockOrder)
		return nil
	})
	require.NoError(t, err)

	err = api.runControlClaimTx(ctx, true, func(tx *gorm.DB, _ time.Time) error {
		state := controlClaimTxStateOf(tx)
		require.True(t, state.claims)
		require.True(t, state.families["device"], "the group-scoped change took the device family first")
		require.NoError(t, api.lockMembershipFamily(ctx, tx, "device"), "re-taking a family it already holds is free")
		require.ErrorIs(t, api.lockMembershipFamily(ctx, tx, "area"), errControlClaimLockOrder, "another family is a new lock")
		_, err := lockCreatedDeviceForMembership(tx, device.ID)
		require.ErrorIs(t, err, errControlClaimLockOrder)
		return nil
	})
	require.NoError(t, err)

	// The attribute runner's device lock is refused too if a claims transaction ever nests it.
	err = api.runControlClaimTx(ctx, true, func(tx *gorm.DB, _ time.Time) error {
		state := &attributeTxState{path: "set"}
		inner := tx.WithContext(context.WithValue(tx.Statement.Context, attributeTxContextKey{}, state))
		require.ErrorIs(t, lockDeviceAttributes(ctx, inner, device.ID), errControlClaimLockOrder)
		_, err := tryLockDeviceAttributes(ctx, inner, device.ID)
		require.ErrorIs(t, err, errControlClaimLockOrder)
		return nil
	})
	require.NoError(t, err)

	// Outside a claim transaction the helpers are untouched, and the generation cannot move.
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		require.NoError(t, api.lockMembershipFamily(ctx, tx, "device"))
		_, err := bumpControlClaimHeadTx(tx, controlNow())
		require.Error(t, err, "the generation moves only under the claims lock")
		require.Error(t, lockControlClaims(ctx, tx), "and the claims lock is taken only by the runner")
		return nil
	}))
	require.Zero(t, controlGeneration(t, api, ctx))
}

// The migration declares its own shapes; this is the guard between them and the live models.
func TestControlClaimModelsMatchTheMigration(t *testing.T) {
	migrated := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewControlClaimsSchema().Migrate(migrated))
	require.NoError(t, migrated.Exec("CREATE TABLE control_admission_journal (tenant_id text)").Error)
	floor := schema.NewControlFloorSchema()
	require.NoError(t, floor.Migrate(migrated))
	require.NoError(t, floor.Migrate(migrated))
	live := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, live.AutoMigrate(controlClaimModels...))
	for _, table := range []string{"control_claims", "control_claim_heads", "control_claim_events"} {
		want := tableShape(t, migrated, table)
		require.NotEmpty(t, want, table)
		require.Equal(t, want, tableShape(t, live, table), table)
		require.Equal(t, indexNames(t, migrated, table), indexNames(t, live, table), table)
		require.Empty(t, checkConstraints(t, migrated, table), "the vocabulary columns carry no CHECK: %s", table)
	}
	require.Equal(t, []string{"idx_control_claims_live_scope", "uix_control_claims_tenant_token"}, indexNames(t, migrated, "control_claims"))
	var partial string
	require.NoError(t, migrated.Raw(`SELECT sql FROM sqlite_master WHERE name = 'idx_control_claims_live_scope'`).Scan(&partial).Error)
	require.Contains(t, partial, "released_at IS NULL", "the live-scope index covers unreleased claims only")
	require.Contains(t, partial, "`tenant_id`,`scope_kind`,`scope_ref`")
}

// The migration is re-runnable: migrations run outside a transaction and replay from the top
// after a failure, so a second pass over a complete or a partly built schema must succeed and
// change nothing.
func TestControlClaimsMigrationIsRerunnable(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	m := schema.NewControlClaimsSchema()
	require.Equal(t, "20270107120000", m.ID)
	require.NoError(t, m.Migrate(db))
	shape := func() map[string]map[string]columnShape {
		out := map[string]map[string]columnShape{}
		for _, table := range []string{"control_claims", "control_claim_heads", "control_claim_events"} {
			out[table] = tableShape(t, db, table)
		}
		return out
	}
	first := shape()
	require.NoError(t, db.Exec(`INSERT INTO control_claim_heads (tenant_id, generation, required_protocol) VALUES ('acme', 7, 1)`).Error)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, m.Migrate(db))
	require.Equal(t, first, shape())
	var generation int64
	require.NoError(t, db.Raw(`SELECT generation FROM control_claim_heads WHERE tenant_id = 'acme'`).Scan(&generation).Error)
	require.Equal(t, int64(7), generation, "a replay keeps the rows")

	// A first pass that stopped after one table and before an index.
	require.NoError(t, db.Exec(`DROP TABLE control_claim_events`).Error)
	require.NoError(t, db.Exec(`DROP INDEX idx_control_claims_live_scope`).Error)
	require.NoError(t, m.Migrate(db))
	require.Equal(t, first, shape())
	require.Contains(t, indexNames(t, db, "control_claims"), "idx_control_claims_live_scope")
	require.Error(t, m.Rollback(db), "there is no rollback during a rolling upgrade")
}

func TestControlClaimsAreAuditedAndTheirBookkeepingIsNot(t *testing.T) {
	db := partialupdatetest.NewSQLiteDB(t, controlClaimModels...)
	ctx := core.WithTenant(context.Background(), "acme")
	audited := func(table string) int64 {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM audit_events WHERE table_name LIKE ?`, "%"+table).Scan(&n).Error)
		return n
	}
	claim := &ControlClaim{Token: "c1", HolderKind: ControlHolderPrincipal, HolderRef: "principal:tester",
		Purpose: string(control.PurposeHold), Class: string(control.ClassManual), ScopeKind: string(ControlScopeDevice), ScopeRef: "1",
		Points: []byte(`[{"kind":"ALL"}]`), Reason: "r", AcquiredAt: time.Now(), LeaseUntil: time.Now().Add(time.Hour),
		MaxUntil: time.Now().Add(time.Hour), AcquiredGeneration: 1, CreatedBy: "tester"}
	require.NoError(t, db.WithContext(ctx).Create(claim).Error)
	require.Equal(t, "acme", claim.TenantId)
	require.Equal(t, "c1", claim.AuditLabel())
	require.Equal(t, int64(1), audited("control_claims"), "placing a hold is an operator action and is journaled")
	require.NoError(t, db.WithContext(ctx).Model(&ControlClaim{}).Where("id = ?", claim.ID).Update("released_at", time.Now()).Error)
	require.Equal(t, int64(2), audited("control_claims"), "and so is releasing it")

	head := &ControlClaimHead{Generation: 1, RequiredProtocol: 1}
	require.NoError(t, db.WithContext(ctx).Create(head).Error)
	require.Equal(t, "acme", head.TenantId, "the head's key is the tenant, stamped from the context")
	require.NoError(t, db.WithContext(ctx).Model(&ControlClaimHead{}).Where("generation = ?", 1).Update("generation", 2).Error)
	event := &ControlClaimEvent{ClaimToken: "c1", Path: "attribute", Class: "MANUAL", Outcome: "ADMITTED", BucketHour: time.Now().Truncate(time.Hour), Effects: 1}
	require.NoError(t, db.WithContext(ctx).Create(event).Error)
	require.NoError(t, db.WithContext(ctx).Model(&ControlClaimEvent{}).Where("id = ?", event.ID).Update("effects", gorm.Expr("effects + ?", 41)).Error)
	for _, table := range []string{"control_claim_heads", "control_claim_events"} {
		require.Zero(t, audited(table), "%s must stay out of the audit journal", table)
	}
	require.Equal(t, int64(2), audited("control_claims"), "negative control: the exemption is per model")

	// One head per tenant, and one evidence row per bucket.
	require.Error(t, db.WithContext(ctx).Create(&ControlClaimHead{Generation: 9, RequiredProtocol: 1}).Error)
	dup := *event
	dup.ID = 0
	require.Error(t, db.WithContext(ctx).Create(&dup).Error)
	other := core.WithTenant(context.Background(), "globex")
	require.NoError(t, db.WithContext(other).Create(&ControlClaimHead{Generation: 1, RequiredProtocol: 1}).Error)
	var heads []ControlClaimHead
	require.NoError(t, db.WithContext(other).Find(&heads).Error)
	require.Len(t, heads, 1)
	require.Equal(t, int64(1), heads[0].Generation)
}

func TestControlScopeRefsRoundTrip(t *testing.T) {
	for _, c := range []struct {
		token   string
		version int32
	}{{"arid", 1}, {"north@site", 12}, {"a", 2147483647}} {
		token, version, ok := parseControlGroupScopeRef(controlGroupScopeRef(c.token, c.version))
		require.True(t, ok)
		require.Equal(t, c.token, token)
		require.Equal(t, c.version, version)
	}
	for _, bad := range []string{"", "arid", "@1", "arid@", "arid@0", "arid@-1", "arid@x", "arid@99999999999"} {
		_, _, ok := parseControlGroupScopeRef(bad)
		require.False(t, ok, bad)
	}
	require.Equal(t, "42", controlDeviceScopeRef(42))
	raw, err := controlPointsDocument([]control.Point{{Kind: control.PointKey, Name: "b"}, {Kind: control.PointKey, Name: "a"}})
	require.NoError(t, err)
	var docs []controlPointDoc
	require.NoError(t, json.Unmarshal(raw, &docs))
	require.Equal(t, []controlPointDoc{{Kind: "KEY", Name: "a"}, {Kind: "KEY", Name: "b"}}, docs, "keys are stored sorted")
	require.False(t, errors.Is(ErrControlClaimsBusy, ErrInvalidControlHold))
}
