// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"math"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	dmodel "github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"gorm.io/gorm"
)

type EventResolverTestSuite struct {
	suite.Suite
	API *dmtest.MockApi
}

func (suite *EventResolverTestSuite) SetupTest() {
	suite.API = new(dmtest.MockApi)
}

// Build a resolver bound to the suite mock under the given auth mode, with the
// event-time bound DISABLED (a zero policy) so these tests read reported times back
// unchanged. The bound itself is exercised by event_time_test.go.
func (suite *EventResolverTestSuite) resolver(authMode string) *EventResolver {
	rez := NewEventResolver(1, suite.API, authMode, EventTimePolicy{}, nil, nil, nil, nil, nil, nil)
	rez.SecretTransit = testSecretTransit(suite.T())
	return rez
}

// credCtx is the tenant context the credential fixtures are sealed for.
func credCtx() context.Context { return core.WithTenant(context.Background(), "acme") }

// A device whose stable token is the given value.
func deviceWithToken(token string) *dmodel.Device {
	return &dmodel.Device{
		Model:          gorm.Model{ID: 1},
		TokenReference: rdb.TokenReference{Token: token},
	}
}

// An event presenting an access-token credential and (optionally) a self-asserted
// device token.
func eventWithCredential(t testing.TB, deviceToken string) *esmodel.UnresolvedEvent {
	ctype := string(dmodel.CredentialAccessToken)
	e := &esmodel.UnresolvedEvent{Device: deviceToken, EventType: eventtype.Location}
	presentSealedToken(t, credCtx(), e, ctype, "tok-abc-0123456789abcdefghij")
	return e
}

// optional mode + no credential falls back to the trusted device-token lookup.
func (suite *EventResolverTestSuite) TestOptionalNoCredentialUsesToken() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{deviceWithToken("TEST-123")}, nil)

	event := &esmodel.UnresolvedEvent{Device: "TEST-123", EventType: eventtype.Location}
	device, _, reason, err := suite.resolver(config.AuthModeOptional).resolveDevice(context.Background(), event)

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Equal(suite.T(), "TEST-123", device.Token)
	suite.API.AssertNotCalled(suite.T(), "AuthenticateDevice")
}

// A presented credential is authenticated and the resolved device is returned;
// the trusted token path is not consulted.
func (suite *EventResolverTestSuite) TestCredentialAuthenticates() {
	suite.API.Mock.On("AuthenticateDevice").Return(deviceWithToken("TEST-123"), nil)

	device, _, reason, err := suite.resolver(config.AuthModeOptional).resolveDevice(credCtx(), eventWithCredential(suite.T(), "TEST-123"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Equal(suite.T(), "TEST-123", device.Token)
	suite.API.AssertNotCalled(suite.T(), "DevicesByToken")
}

// 🔴 AN EVENT CARRYING AN MQTT PASSWORD IS AUTHENTICATED BY AuthenticateDevice, NOT BY
// ResolveDeviceCredential. The two exist side by side on purpose: the callout compares
// through credential.Checker, under a backoff, because it answers the device; this path
// gives the sender no verdict, and routing it through the throttle would cost a KV round
// trip per event and let a device's own event stream push its connects into backoff.
// This pins the split against a later "unification" of the two.
func (suite *EventResolverTestSuite) TestPasswordCredentialUsesAuthenticateDeviceNotTheCalloutPath() {
	suite.API.Mock.On("AuthenticateDevice").Return(deviceWithToken("TEST-123"), nil)
	event := &esmodel.UnresolvedEvent{Device: "TEST-123", EventType: eventtype.Location}
	ctx := core.WithTenant(context.Background(), "acme")
	presentSealed(suite.T(), ctx, event, string(dmodel.CredentialMqttBasic), "dev1", "s3cret-0123456789")
	rez := suite.resolver(config.AuthModeRequired)
	rez.SecretTransit = testSecretTransit(suite.T())

	device, _, _, err := rez.resolveDevice(ctx, event)

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "TEST-123", device.Token)
	suite.API.AssertCalled(suite.T(), "AuthenticateDevice")
	suite.API.AssertNotCalled(suite.T(), "ResolveDeviceCredential")
}

// A credential is also honoured when the event carries no self-asserted token.
func (suite *EventResolverTestSuite) TestCredentialWithoutAssertedToken() {
	suite.API.Mock.On("AuthenticateDevice").Return(deviceWithToken("TEST-123"), nil)

	device, _, _, err := suite.resolver(config.AuthModeOptional).resolveDevice(credCtx(), eventWithCredential(suite.T(), ""))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "TEST-123", device.Token)
}

// A self-asserted token that disagrees with the authenticated device is rejected
// to prevent impersonation.
func (suite *EventResolverTestSuite) TestCredentialTokenMismatchRejected() {
	suite.API.Mock.On("AuthenticateDevice").Return(deviceWithToken("TEST-123"), nil)

	_, _, reason, err := suite.resolver(config.AuthModeOptional).resolveDevice(credCtx(), eventWithCredential(suite.T(), "OTHER-DEVICE"))

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_Unauthenticated), reason)
}

// A failed authentication surfaces as an Unauthenticated failure.
func (suite *EventResolverTestSuite) TestCredentialAuthFails() {
	suite.API.Mock.On("AuthenticateDevice").Return((*dmodel.Device)(nil), dmodel.ErrCredentialExpired)

	_, _, reason, err := suite.resolver(config.AuthModeOptional).resolveDevice(credCtx(), eventWithCredential(suite.T(), "TEST-123"))

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_Unauthenticated), reason)
}

// required mode rejects an event that presents no credential.
func (suite *EventResolverTestSuite) TestRequiredNoCredentialRejected() {
	event := &esmodel.UnresolvedEvent{Device: "TEST-123", EventType: eventtype.Location}
	_, _, reason, err := suite.resolver(config.AuthModeRequired).resolveDevice(context.Background(), event)

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_Unauthenticated), reason)
	suite.API.AssertNotCalled(suite.T(), "DevicesByToken")
	suite.API.AssertNotCalled(suite.T(), "AuthenticateDevice")
}

// disabled mode ignores a presented credential and trusts the device token.
func (suite *EventResolverTestSuite) TestDisabledIgnoresCredential() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{deviceWithToken("TEST-123")}, nil)

	device, _, _, err := suite.resolver(config.AuthModeDisabled).resolveDevice(credCtx(), eventWithCredential(suite.T(), "TEST-123"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "TEST-123", device.Token)
	suite.API.AssertNotCalled(suite.T(), "AuthenticateDevice")
}

// An unresolvable device token (no credential, optional mode) reports DeviceNotFound.
// The lookup returns ([], nil) — gorm's Find reports NO error for an absent token —
// so this pins that resolveDevice synthesizes the error itself rather than passing
// the lookup's (nil) error through. Mocking an error here would test a contract
// DevicesByToken never produces.
func (suite *EventResolverTestSuite) TestUnknownDeviceToken() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{}, nil)

	event := &esmodel.UnresolvedEvent{Device: "MISSING", EventType: eventtype.Location}
	_, _, reason, err := suite.resolver(config.AuthModeOptional).resolveDevice(context.Background(), event)

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_DeviceNotFound), reason)
}

// A genuine lookup error (the DB is unreachable) is classified ApiCallFailed, not
// DeviceNotFound — the two dispositions differ (infra failure vs a real absence),
// even though both retry via redelivery.
func (suite *EventResolverTestSuite) TestDeviceLookupErrorIsApiCallFailed() {
	suite.API.Mock.On("DevicesByToken").Return(([]*dmodel.Device)(nil), errors.New("db unreachable"))

	event := &esmodel.UnresolvedEvent{Device: "TEST-123", EventType: eventtype.Location}
	_, _, reason, err := suite.resolver(config.AuthModeOptional).resolveDevice(context.Background(), event)

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_ApiCallFailed), reason)
}

// The end-to-end pin for the crash-loop: a missing device must surface as an error
// from ResolveEvent, NOT a nil *Device handed on to HandleEvent (which nil-derefs
// and, because JetStream redelivers, crash-loops on a single unknown-token event).
// Exercises the actual dangerous path, not resolveDevice in isolation.
func (suite *EventResolverTestSuite) TestUnknownDeviceDoesNotReachHandleEvent() {
	suite.API.Mock.On("DevicesByToken").Return([]*dmodel.Device{}, nil)

	event := &esmodel.UnresolvedEvent{Device: "MISSING", EventType: eventtype.Measurement}
	assert.NotPanics(suite.T(), func() {
		_, reason, err := suite.resolver(config.AuthModeOptional).ResolveEvent(context.Background(), event)
		assert.Error(suite.T(), err)
		assert.Equal(suite.T(), uint(resolvedevent.FailureReason_DeviceNotFound), reason)
	})
}

// A measurement event for the given key/value.
func measurementEvent(key, value string) *esmodel.UnresolvedEvent {
	return &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.Measurement,
		Payload: &esmodel.UnresolvedMeasurementsPayload{
			Entries: []esmodel.UnresolvedMeasurementsEntry{
				{Measurements: map[string]string{key: value}},
			},
		},
	}
}

// The device's rule-scoping identity (device-type + active-published-profile-version
// tokens) is denormalized onto every resolved event so event-processing's DETECT
// engine can select the applicable rules without a graph read (ADR-051).
func (suite *EventResolverTestSuite) TestResolvedEventCarriesProfileScope() {
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{}}, nil)
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{DeviceTypeToken: "sensor-type", ProfileVersionToken: "temp-profile@3"}

	device := deviceWithToken("TEST-123")
	device.DeviceTypeId = 77
	results, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), device, measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Len(suite.T(), results, 1)
	assert.Equal(suite.T(), "sensor-type", results[0].Resolved.DeviceTypeToken)
	assert.Equal(suite.T(), "temp-profile@3", results[0].Resolved.ProfileVersionToken)
	// The resolver keys the scope on the device's TYPE id, not its row id.
	assert.Equal(suite.T(), uint(77), suite.API.ProfileResolutionArg)
}

// The resolver stamps the DEDUPED UNION of the reporting device's and each anchor's
// dynamic-group memberships onto the event as ScopeMemberships (ADR-062), so the DETECT
// engine's scope check is a set test on the replayed bytes. A device-facet membership and
// a geographic (area-anchor) membership both land; a membership shared by two targets
// appears once.
func (suite *EventResolverTestSuite) TestResolvedEventCarriesScopeMemberships() {
	// One tracked anchor: the device is located-in an area (row id 900).
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{
			{TargetType: "area", TargetToken: "warehouse-3", TargetId: 900},
		}}, nil)
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{}

	device := deviceWithToken("TEST-123")
	device.ID = 500
	// The device is in beta-fleet@1 + shared@1; the area is in arid-areas@2 + shared@1.
	suite.API.MembershipsFn = func(entityType string, entityId uint) []dmodel.GroupMembership {
		if entityType == "device" && entityId == 500 {
			return []dmodel.GroupMembership{{GroupToken: "beta-fleet", SelectorVersion: 1}, {GroupToken: "shared", SelectorVersion: 1}}
		}
		if entityType == "area" && entityId == 900 {
			return []dmodel.GroupMembership{{GroupToken: "arid-areas", SelectorVersion: 2}, {GroupToken: "shared", SelectorVersion: 1}}
		}
		return nil
	}

	results, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), device, measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Len(suite.T(), results, 1)
	assert.ElementsMatch(suite.T(), []resolvedevent.GroupRef{
		{GroupToken: "beta-fleet", Version: 1},
		{GroupToken: "arid-areas", Version: 2},
		{GroupToken: "shared", Version: 1}, // shared by device+area, deduped to one
	}, results[0].Resolved.ScopeMemberships)
}

// A device in an ACCESS SCOPE (ADR-081) carries the group's anchor on its events, beside its
// relationship anchors, so a member limited to the group sees what the device sent while it
// was in it. Only the DEVICE's own access memberships count — an area the device is tracked
// to being in an access-marked group does not put the device in it — and a rule-only
// membership (AccessScope false) adds no anchor. A tracked edge to the same group is not
// doubled.
func (suite *EventResolverTestSuite) TestADeviceInAnAccessScopeCarriesTheGroupAnchor() {
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{
			{TargetType: "customer", TargetToken: "acme", TargetId: 7},
			{TargetType: "area", TargetToken: "warehouse-3", TargetId: 900},
			{TargetType: "group", TargetToken: "south", TargetId: 3},
		}}, nil)
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{}

	device := deviceWithToken("TEST-123")
	device.ID = 500
	suite.API.MembershipsFn = func(entityType string, entityId uint) []dmodel.GroupMembership {
		switch {
		case entityType == "device" && entityId == 500:
			return []dmodel.GroupMembership{
				{GroupToken: "north", SelectorVersion: 2, AccessScope: true},
				{GroupToken: "south", SelectorVersion: 1, AccessScope: true},
				{GroupToken: "beta-fleet", SelectorVersion: 1},
			}
		case entityType == "area" && entityId == 900:
			return []dmodel.GroupMembership{{GroupToken: "arid-areas", SelectorVersion: 1, AccessScope: true}}
		}
		return nil
	}

	results, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), device, measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	if assert.Len(suite.T(), results, 1) {
		got := map[string]int{}
		for _, a := range results[0].Resolved.Anchors {
			got[a.AnchorType+":"+a.AnchorToken]++
		}
		assert.Equal(suite.T(), map[string]int{
			"customer:acme": 1, "area:warehouse-3": 1, "group:south": 1, "group:north": 1,
		}, got)
	}
}

// A scope-resolution failure on a new-relationship event aborts BEFORE the
// relationship is created — so a transient lookup blip cannot leave a committed
// relationship that a redelivery would duplicate (a fresh token per attempt is not
// idempotent). It also maps to the retryable ApiCallFailed reason (ADR-051 review).
func (suite *EventResolverTestSuite) TestNewRelationshipAbortsBeforeCreateOnScopeError() {
	suite.API.ProfileResolutionErr = errors.New("transient scope lookup failure")

	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.NewRelationship,
		Payload: &esmodel.UnresolvedNewRelationshipPayload{
			RelationshipType: "located-in", TargetType: "area", Target: "warehouse-3",
		},
	}
	_, reason, err := suite.resolver(config.AuthModeOptional).HandleNewRelationshipEvent(
		context.Background(), deviceWithToken("TEST-123"), event)

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_ApiCallFailed), reason)
	suite.API.AssertNotCalled(suite.T(), "CreateEntityRelationship")
}

// The SAME pre-create invariant for the membership stamp (ADR-062): a failure reading the
// device's dynamic-group memberships must abort BEFORE the relationship is created, or a
// redelivery would mint a duplicate (fresh-token) relationship. Scope resolves fine here;
// the membership read (via the AnyScopedGroups gate) is what fails.
func (suite *EventResolverTestSuite) TestNewRelationshipAbortsBeforeCreateOnMembershipError() {
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{}
	// The complete stamp reads the device's existing tracked anchors first; that read
	// succeeds and the membership union (via the AnyScopedGroups gate) is what fails.
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{}}, nil)
	suite.API.AnyScopedGroupsErr = errors.New("transient membership lookup failure")

	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.NewRelationship,
		Payload: &esmodel.UnresolvedNewRelationshipPayload{
			RelationshipType: "located-in", TargetType: "area", Target: "warehouse-3",
		},
	}
	_, reason, err := suite.resolver(config.AuthModeOptional).HandleNewRelationshipEvent(
		context.Background(), deviceWithToken("TEST-123"), event)

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_ApiCallFailed), reason)
	suite.API.AssertNotCalled(suite.T(), "CreateEntityRelationship")
}

// The complete stamp adds a new fallible read on the relationship path — the device's existing
// tracked anchors (EntityRelationships) — which must ALSO abort BEFORE the non-idempotent
// create, or a redelivery would mint a duplicate (fresh-token) relationship (ADR-062 S5).
func (suite *EventResolverTestSuite) TestNewRelationshipAbortsBeforeCreateOnAnchorError() {
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{}
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		(*dmodel.EntityRelationshipSearchResults)(nil), errors.New("transient anchor lookup failure"))

	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.NewRelationship,
		Payload: &esmodel.UnresolvedNewRelationshipPayload{
			RelationshipType: "located-in", TargetType: "area", Target: "warehouse-3",
		},
	}
	_, reason, err := suite.resolver(config.AuthModeOptional).HandleNewRelationshipEvent(
		context.Background(), deviceWithToken("TEST-123"), event)

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_ApiCallFailed), reason)
	suite.API.AssertNotCalled(suite.T(), "CreateEntityRelationship")
}

// A new-relationship (assignment) event stamps the COMPLETE membership union — the device
// AND its EXISTING tracked anchors (ADR-062 S5) — not the device alone. This is the fix for a
// spurious descope: DETECT's Plan reads a group missing from an event's stamp as "the series
// left that group", so if an assignment event on a device already located-in an arid area
// omitted the area's arid-areas membership, the engine would tear down and resolve a live
// arid-areas-scoped alarm on that device. The NEW target's own memberships are still omitted
// (safe: no prior state for a group only now joined).
func (suite *EventResolverTestSuite) TestNewRelationshipStampsTrackedAnchorMemberships() {
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{}
	// The device is already located-in an arid area (row id 900) BEFORE this assignment.
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{
			{TargetType: "area", TargetToken: "warehouse-3", TargetId: 900},
		}}, nil)
	// The assignment being created: device -> gateway.
	suite.API.Mock.On("EntityRelationshipsByToken").Return([]*dmodel.EntityRelationship{}, nil)
	// "connected-to" is an untracked tenant type, which a device may still assert.
	suite.API.Mock.On("EntityRelationshipTypesByToken").Return(
		[]*dmodel.EntityRelationshipType{{Tracked: false}}, nil)
	suite.API.Mock.On("CreateEntityRelationship").Return(
		&dmodel.EntityRelationship{TargetType: "gateway", TargetToken: "gw-1", TargetId: 42}, nil)
	// device 500 is in beta-fleet@1; the already-tracked area 900 is in arid-areas@2. The NEW
	// target (gateway 42) is in all-gateways@1 — but it is NOT a tracked anchor at resolve time,
	// so its memberships must never be READ (reading them would be a fallible call after the
	// non-idempotent create). If the code queried it, all-gateways@1 would leak into the stamp
	// and the exact-match assertion below would fail.
	suite.API.MembershipsFn = func(entityType string, entityId uint) []dmodel.GroupMembership {
		if entityType == "device" && entityId == 500 {
			return []dmodel.GroupMembership{{GroupToken: "beta-fleet", SelectorVersion: 1}}
		}
		if entityType == "area" && entityId == 900 {
			return []dmodel.GroupMembership{{GroupToken: "arid-areas", SelectorVersion: 2}}
		}
		if entityType == "gateway" && entityId == 42 {
			return []dmodel.GroupMembership{{GroupToken: "all-gateways", SelectorVersion: 1}}
		}
		return nil
	}

	device := deviceWithToken("TEST-123")
	device.ID = 500
	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.NewRelationship,
		Payload: &esmodel.UnresolvedNewRelationshipPayload{
			RelationshipType: "connected-to", TargetType: "gateway", Target: "gw-1",
		},
	}
	results, reason, err := suite.resolver(config.AuthModeOptional).HandleNewRelationshipEvent(
		context.Background(), device, event)

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Len(suite.T(), results, 1)
	// arid-areas@2 comes from the EXISTING tracked area anchor — device-only stamping (the bug)
	// would have dropped it and spuriously descoped an arid-areas-scoped rule.
	assert.ElementsMatch(suite.T(), []resolvedevent.GroupRef{
		{GroupToken: "beta-fleet", Version: 1},
		{GroupToken: "arid-areas", Version: 2},
	}, results[0].Resolved.ScopeMemberships)
}

// A new-relationship event carries the device's anchors as they are AFTER the write — the
// tracked relationships it already had, the access scopes it is in, and the new one — as
// its next telemetry event will. Stamping only the new relationship left the event visible
// to the new target alone and, through device-state's live view, denied the device's other
// owners until the ownership fact arrived (ADR-081).
func (suite *EventResolverTestSuite) TestNewRelationshipCarriesEveryAnchorTheDeviceHas() {
	suite.API.ProfileScopeResult = &dmodel.ProfileScope{}
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{
			trackedRel(7, "customer", "acme"),
		}}, nil)
	suite.API.Mock.On("EntityRelationshipsByToken").Return([]*dmodel.EntityRelationship{}, nil)
	// "connected-to" is an untracked tenant type, which a device may still assert.
	suite.API.Mock.On("EntityRelationshipTypesByToken").Return(
		[]*dmodel.EntityRelationshipType{{Tracked: false}}, nil)
	suite.API.Mock.On("CreateEntityRelationship").Return(
		&dmodel.EntityRelationship{Model: gorm.Model{ID: 9}, TargetType: "gateway", TargetToken: "gw-1", TargetId: 42}, nil)
	suite.API.MembershipsFn = func(entityType string, entityId uint) []dmodel.GroupMembership {
		if entityType == "device" && entityId == 500 {
			return []dmodel.GroupMembership{{GroupToken: "north", SelectorVersion: 1, AccessScope: true}}
		}
		return nil
	}

	device := deviceWithToken("TEST-123")
	device.ID = 500
	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.NewRelationship,
		Payload: &esmodel.UnresolvedNewRelationshipPayload{
			RelationshipType: "connected-to", TargetType: "gateway", Target: "gw-1",
		},
	}
	results, reason, err := suite.resolver(config.AuthModeOptional).HandleNewRelationshipEvent(
		context.Background(), device, event)

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	if assert.Len(suite.T(), results, 1) {
		assert.ElementsMatch(suite.T(), []resolvedevent.ResolvedAnchor{
			{AnchorType: "customer", AnchorToken: "acme", RelationshipId: 7, EntityId: 107},
			{AnchorType: "group", AnchorToken: "north"},
		}, results[0].Resolved.Anchors, "an untracked relationship's target is not an anchor")
	}
}

// A measurement violating a declared metric definition routes to the dead-letter
// path (FailureReason_Invalid) before any relationship fan-out is attempted.
func (suite *EventResolverTestSuite) TestMeasurementValidationRejects() {
	def := &dmodel.MetricDefinition{MetricKey: "temp", DataType: "DOUBLE",
		MaxValue: sql.NullFloat64{Float64: 100, Valid: true}}
	suite.API.MetricDefsResult = []*dmodel.MetricDefinition{def}

	_, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), deviceWithToken("TEST-123"), measurementEvent("temp", "150"))

	assert.Error(suite.T(), err)
	assert.Equal(suite.T(), uint(resolvedevent.FailureReason_Invalid), reason)
	suite.API.AssertNotCalled(suite.T(), "TrackedRelationshipsForDevice")
}

// A conforming measurement passes validation and resolves. With no tracked
// relationship it resolves to exactly one *anchorless* event (not dropped) —
// ADR-013 addendum 2026-07-01.
func (suite *EventResolverTestSuite) TestMeasurementValidationPasses() {
	def := &dmodel.MetricDefinition{MetricKey: "temp", DataType: "DOUBLE"}
	suite.API.MetricDefsResult = []*dmodel.MetricDefinition{def}
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{}}, nil)

	results, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), deviceWithToken("TEST-123"), measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Len(suite.T(), results, 1)
	assert.Empty(suite.T(), results[0].Resolved.Anchors)
	assert.Equal(suite.T(), uint64(1), results[0].Resolved.DeviceIncarnation)
}

func (suite *EventResolverTestSuite) TestShareOwnershipCoversEveryReadingInstant() {
	now := time.Now().UTC().Truncate(time.Second)
	assigned := now.Add(-time.Hour)
	edge := dmodel.EntityRelationship{
		Model:       gorm.Model{ID: 30, CreatedAt: assigned, UpdatedAt: assigned},
		TargetType:  "customer",
		TargetToken: "works",
		TargetId:    11,
		RelationshipType: dmodel.EntityRelationshipType{
			Model: gorm.Model{UpdatedAt: assigned}, Tracked: true,
		},
	}
	current := &dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{edge}}
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(current, nil)
	rez := suite.resolver(config.AuthModeOptional)
	rez.shareTenants = map[string]bool{"acme": true}
	rez.shareRelationships = func(context.Context, uint) (*dmodel.EntityRelationshipSearchResults, error) {
		return current, nil
	}
	for _, tc := range []struct {
		name string
		at   time.Time
		want bool
	}{
		{"same owner throughout the batch", assigned.Add(time.Minute), true},
		{"batch includes a reading from before the reassignment", assigned.Add(-time.Minute), false},
		{"explicitly missing reading instant", time.Time{}, false},
		{"reading after the ownership observation", now.Add(time.Hour), false},
	} {
		suite.Run(tc.name, func() {
			event := measurementEvent("temp", "42")
			event.OccurredTime, event.ProcessedTime = now, now
			body := event.Payload.(*esmodel.UnresolvedMeasurementsPayload)
			body.Entries = append(body.Entries, esmodel.UnresolvedMeasurementsEntry{
				OccurredTime: &tc.at, Measurements: map[string]string{"temp": "43"},
			})
			out, _, err := rez.HandleStandardEvent(credCtx(), deviceWithToken("pump"), event)
			suite.Require().NoError(err)
			suite.Require().Len(out, 1)
			suite.Require().Len(out[0].Resolved.Anchors, 1)
			anchor := out[0].Resolved.Anchors[0]
			suite.Equal("works", anchor.AnchorToken)
			suite.Equal(tc.want, anchor.ShareOwnershipVerified)
		})
	}
}

// A declared metric binds its definition id as the classifier and denormalizes the
// definition's unit + data type onto the entry, so the persisted value is
// self-describing on read without a cross-service hop (ADR-016).
func (suite *EventResolverTestSuite) TestMeasurementClassifierBound() {
	def := &dmodel.MetricDefinition{Model: gorm.Model{ID: 42}, MetricKey: "temp", DataType: "DOUBLE",
		Unit: sql.NullString{String: "Cel", Valid: true}}

	out, err := suite.resolver(config.AuthModeOptional).ResolveMeasurementsEventPayload(
		context.Background(), deviceWithToken("TEST-123"), declaring(def), measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	entry := out.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0]
	if assert.NotNil(suite.T(), entry.Classifier) {
		assert.Equal(suite.T(), uint64(42), *entry.Classifier)
	}
	assert.Equal(suite.T(), "42", entry.Value)
	if assert.NotNil(suite.T(), entry.Unit) {
		assert.Equal(suite.T(), "Cel", *entry.Unit)
	}
	if assert.NotNil(suite.T(), entry.DataType) {
		assert.Equal(suite.T(), "DOUBLE", *entry.DataType)
	}
}

// A BOOLEAN metric is normalized to 1/0 so it stores in the numeric column, and
// still carries its classifier + denormalized data type (so a reader renders the
// stored 0/1 as false/true). A unit-less metric denormalizes a nil unit.
func (suite *EventResolverTestSuite) TestMeasurementBooleanNormalized() {
	def := &dmodel.MetricDefinition{Model: gorm.Model{ID: 7}, MetricKey: "engaged", DataType: "BOOLEAN"}

	out, err := suite.resolver(config.AuthModeOptional).ResolveMeasurementsEventPayload(
		context.Background(), deviceWithToken("TEST-123"), declaring(def), measurementEvent("engaged", "true"))

	assert.NoError(suite.T(), err)
	entry := out.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0]
	assert.Equal(suite.T(), "1", entry.Value)
	assert.NotNil(suite.T(), entry.Classifier)
	if assert.NotNil(suite.T(), entry.DataType) {
		assert.Equal(suite.T(), "BOOLEAN", *entry.DataType)
	}
	assert.Nil(suite.T(), entry.Unit)
}

// An undeclared numeric measurement resolves unclassified and unchanged (lenient),
// carrying no denormalized unit/type.
func (suite *EventResolverTestSuite) TestMeasurementUndeclaredUnclassified() {

	out, err := suite.resolver(config.AuthModeOptional).ResolveMeasurementsEventPayload(
		context.Background(), deviceWithToken("TEST-123"), dmodel.ProfileResolution{}, measurementEvent("humidity", "55"))

	assert.NoError(suite.T(), err)
	entry := out.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0]
	assert.Nil(suite.T(), entry.Classifier)
	assert.Nil(suite.T(), entry.Unit)
	assert.Nil(suite.T(), entry.DataType)
	assert.Equal(suite.T(), "55", entry.Value)
}

// An undeclared NON-numeric measurement cannot land in the numeric column, so it is
// dropped rather than dead-lettering the whole event — its valid numeric siblings
// still resolve (ADR-016).
func (suite *EventResolverTestSuite) TestMeasurementUndeclaredNonNumericDropped() {

	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.Measurement,
		Payload: &esmodel.UnresolvedMeasurementsPayload{
			Entries: []esmodel.UnresolvedMeasurementsEntry{
				{Measurements: map[string]string{"temp": "42", "label": "hello"}},
			},
		},
	}

	out, err := suite.resolver(config.AuthModeOptional).ResolveMeasurementsEventPayload(
		context.Background(), deviceWithToken("TEST-123"), dmodel.ProfileResolution{}, event)

	assert.NoError(suite.T(), err)
	entries := out.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries
	if assert.Len(suite.T(), entries, 1) {
		assert.Equal(suite.T(), "temp", entries[0].Name)
		assert.Equal(suite.T(), "42", entries[0].Value)
	}
}

// An undeclared numeric value the store cannot hold (NaN, +/-Inf, 1e12 or more) is dropped the
// same way: it parses, so the non-numeric check passes it, and it would otherwise reach the
// persister and be refused there (or, for NaN, stored and poison every average over it).
func (suite *EventResolverTestSuite) TestMeasurementUndeclaredUnstorableDropped() {
	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.Measurement,
		Payload: &esmodel.UnresolvedMeasurementsPayload{
			Entries: []esmodel.UnresolvedMeasurementsEntry{
				{Measurements: map[string]string{"temp": "42", "a": "NaN", "b": "+Inf", "c": "-Inf",
					"d": "1e12", "e": "1.25e+21"}},
			},
		},
	}

	out, err := suite.resolver(config.AuthModeOptional).ResolveMeasurementsEventPayload(
		context.Background(), deviceWithToken("TEST-123"), dmodel.ProfileResolution{}, event)

	assert.NoError(suite.T(), err)
	entries := out.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries
	if assert.Len(suite.T(), entries, 1) {
		assert.Equal(suite.T(), "temp", entries[0].Name)
	}
}

// A declared metric whose data type no reading can be stored as is dropped rather than
// dead-lettering the whole event — a defensive backstop, since creating such a definition is
// already rejected (ADR-016). STRING is storable (as text), so the stand-in is a type that is not.
func (suite *EventResolverTestSuite) TestMeasurementDeclaredNonStorableDropped() {
	def := &dmodel.MetricDefinition{Model: gorm.Model{ID: 9}, MetricKey: "label", DataType: "OBJECT"}

	event := &esmodel.UnresolvedEvent{
		Device:    "TEST-123",
		EventType: eventtype.Measurement,
		Payload: &esmodel.UnresolvedMeasurementsPayload{
			Entries: []esmodel.UnresolvedMeasurementsEntry{
				{Measurements: map[string]string{"temp": "42", "label": "hello"}},
			},
		},
	}

	out, err := suite.resolver(config.AuthModeOptional).ResolveMeasurementsEventPayload(
		context.Background(), deviceWithToken("TEST-123"), declaring(def), event)

	assert.NoError(suite.T(), err)
	entries := out.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries
	if assert.Len(suite.T(), entries, 1) {
		assert.Equal(suite.T(), "temp", entries[0].Name)
	}
}

// declaring is the profile read the resolver receives for declared definitions: the one
// ProfileResolution the event reads, projecting them.
func declaring(defs ...*dmodel.MetricDefinition) dmodel.ProfileResolution {
	return dmodel.NewProfileResolution(dmodel.ProfileScope{}, defs)
}

// A tracked relationship builds a device with ID 1 as source and the given target.
func trackedRel(id uint, targetType string, targetToken string) dmodel.EntityRelationship {
	return dmodel.EntityRelationship{
		Model:       gorm.Model{ID: id},
		SourceType:  "device",
		SourceId:    1,
		TargetType:  targetType,
		TargetId:    id + 100,
		TargetToken: targetToken,
	}
}

// An unassigned device resolves to exactly one anchorless event — the event
// belongs to the device and still persists/projects (ADR-013 addendum 2026-07-01).
func (suite *EventResolverTestSuite) TestUnassignedResolvesAnchorless() {
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{}}, nil)

	results, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), deviceWithToken("TEST-123"), measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
	assert.Len(suite.T(), results, 1)
	assert.Empty(suite.T(), results[0].Resolved.Anchors)
	assert.Equal(suite.T(), uint64(1), results[0].Resolved.DeviceIncarnation)
}

// A single assignment anchors the one resolved event on that relationship's target.
func (suite *EventResolverTestSuite) TestSingleAssignmentAnchored() {
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{
			trackedRel(7, "customer", "cust-3"),
		}}, nil)

	results, _, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), deviceWithToken("TEST-123"), measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), results, 1)
	assert.Equal(suite.T(), []resolvedevent.ResolvedAnchor{
		{AnchorType: "customer", AnchorToken: "cust-3", RelationshipId: 7, EntityId: 107},
	}, results[0].Resolved.Anchors)
}

// Several assignments yield one event carrying ALL of them as anchors, so the
// event is queryable by every dimension (customer, area, asset) — ADR-013 addendum.
func (suite *EventResolverTestSuite) TestMultipleAssignmentsAllAnchored() {
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{
			trackedRel(5, "area", "area-9"),
			trackedRel(2, "customer", "cust-3"),
			trackedRel(8, "asset", "asset-1"),
		}}, nil)

	results, _, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), deviceWithToken("TEST-123"), measurementEvent("temp", "42"))

	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), results, 1)
	assert.ElementsMatch(suite.T(), []resolvedevent.ResolvedAnchor{
		{AnchorType: "area", AnchorToken: "area-9", RelationshipId: 5, EntityId: 105},
		{AnchorType: "customer", AnchorToken: "cust-3", RelationshipId: 2, EntityId: 102},
		{AnchorType: "asset", AnchorToken: "asset-1", RelationshipId: 8, EntityId: 108},
	}, results[0].Resolved.Anchors)
}

// A device type that declares no metric definitions skips validation entirely
// (an undeclared/untyped fleet is unaffected).
func (suite *EventResolverTestSuite) TestMeasurementNoDefinitionsSkipsValidation() {
	suite.API.Mock.On("TrackedRelationshipsForDevice").Return(
		&dmodel.EntityRelationshipSearchResults{Results: []dmodel.EntityRelationship{}}, nil)

	_, reason, err := suite.resolver(config.AuthModeOptional).HandleStandardEvent(
		context.Background(), deviceWithToken("TEST-123"), measurementEvent("anything", "not-a-number"))

	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint(0), reason)
}

// A StateChange session id above the storable signed-bigint range is rejected at
// resolve time as a DETERMINISTIC failure — both sinks store it in bigint, so without
// this the pgx overflow error would poison-loop the message to MaxDeliver. MaxInt64 is
// the storable boundary.
func (suite *EventResolverTestSuite) TestStateChangeSessionIdRange() {
	rez := suite.resolver(config.AuthModeOptional)
	dev := deviceWithToken("TEST-123")
	sc := func(session string) *esmodel.UnresolvedEvent {
		return &esmodel.UnresolvedEvent{
			EventType: eventtype.StateChange,
			Payload:   &esmodel.UnresolvedStateChangePayload{State: presence.StateDisconnected, SessionId: session},
		}
	}

	// The boundary value MaxInt64 is storable and resolves.
	out, err := rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, sc("9223372036854775807"))
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint64(math.MaxInt64), out.(*resolvedevent.ResolvedStateChangePayload).SessionId)

	// One above the boundary (here MaxUint64) is unstorable → deterministic rejection.
	_, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, sc("18446744073709551615"))
	assert.Error(suite.T(), err)
}

// A demotion is admitted, but only in the one shape that can actually do anything. Both
// refusals below exist because the alternative is a SILENT no-op: presence.Decide accepts a
// demotion only against the session the row already holds, so a session-less one is dropped
// downstream as "stale" — indistinguishable from a late echo, and leaving the row exactly as
// wedged as it was. Failing here makes it a producer defect instead of a mystery.
func (suite *EventResolverTestSuite) TestStateChangeDemotionShape() {
	rez := suite.resolver(config.AuthModeOptional)
	dev := deviceWithToken("TEST-123")
	stamp := time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC)
	sc := func(session, expected string) *esmodel.UnresolvedEvent {
		return &esmodel.UnresolvedEvent{
			EventType:    eventtype.StateChange,
			OccurredTime: stamp,
			Payload: &esmodel.UnresolvedStateChangePayload{
				State: presence.StateDemoted, SessionId: session, ExpectedSessionId: expected,
			},
		}
	}

	// A demotion naming the session it releases resolves.
	out, err := rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, sc("42", ""))
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "DEMOTED", out.(*resolvedevent.ResolvedStateChangePayload).State)
	assert.Equal(suite.T(), uint64(42), out.(*resolvedevent.ResolvedStateChangePayload).SessionId)

	// A demotion naming NO session is admitted, and must be: a row asserted by a producer
	// that sent no session id holds zero, so zero matches zero. Refusing it would make
	// exactly those rows the one population that can never be handed back to inferred.
	out, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, sc("", ""))
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), uint64(0), out.(*resolvedevent.ResolvedStateChangePayload).SessionId)

	// A compare-and-set precondition on a demotion is incoherent: the demotion is already
	// matched against the stored session.
	_, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, sc("42", "41"))
	assert.Error(suite.T(), err)

	// An UNSTAMPED demotion is the third silent no-op. It is applied only when it is
	// strictly newer than the row it releases, so a zero instant is rejected downstream as
	// "stale" — and the row it was releasing stays frozen, which is the condition the
	// demotion exists to end. Event-time bounding does not save it: eventtime.Effective
	// bounds the FUTURE direction only.
	unstamped := sc("42", "")
	unstamped.OccurredTime = time.Time{}
	_, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, unstamped)
	assert.Error(suite.T(), err)

	// THE COUNTERWEIGHT. Neither refusal may leak onto a connectivity claim: a producer that
	// sends no session id is explicitly supported there (parseSessionId documents empty as
	// absent), and a compare-and-set is the whole point of the reconnect-repair path.
	conn := func(session, expected string) *esmodel.UnresolvedEvent {
		return &esmodel.UnresolvedEvent{
			EventType: eventtype.StateChange,
			Payload: &esmodel.UnresolvedStateChangePayload{
				State: presence.StateConnected, SessionId: session, ExpectedSessionId: expected,
			},
		}
	}
	// Deliberately UNSTAMPED, so the demotion-only guard is proven not to leak: a
	// connectivity claim's ordering behaviour is established and is not this arc's to
	// change.
	_, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, conn("", ""))
	assert.NoError(suite.T(), err)
	_, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, conn("42", "41"))
	assert.NoError(suite.T(), err)

	// And the enum stays closed: a state nobody named is still a deterministic failure.
	_, err = rez.ResolveStateChangeEventPayload(context.Background(), dev, nil, &esmodel.UnresolvedEvent{
		EventType: eventtype.StateChange,
		Payload:   &esmodel.UnresolvedStateChangePayload{State: presence.State("RETIRED"), SessionId: "42"},
	})
	assert.Error(suite.T(), err)
}

func TestEventResolverTestSuite(t *testing.T) {
	suite.Run(t, new(EventResolverTestSuite))
}

// Verify presentedCredential treats blank/absent fields as "no credential", and an access
// token as present only when it arrives sealed for this tenant and credential type.
func TestPresentedCredential(t *testing.T) {
	ctype := string(dmodel.CredentialAccessToken)
	cid := "tok-abc-0123456789abcdefghij"
	empty := ""

	rez := &EventResolver{SecretTransit: testSecretTransit(t)}
	ctx := core.WithTenant(context.Background(), "acme")
	none := func(e *esmodel.UnresolvedEvent) {
		got, err := rez.presentedCredential(ctx, e)
		assert.NoError(t, err)
		assert.Nil(t, got)
	}
	none(&esmodel.UnresolvedEvent{})
	none(&esmodel.UnresolvedEvent{CredentialType: &ctype})
	none(&esmodel.UnresolvedEvent{CredentialType: &ctype, CredentialId: &empty})

	ev := &esmodel.UnresolvedEvent{}
	presentSealedToken(t, ctx, ev, ctype, cid)
	got, err := rez.presentedCredential(ctx, ev)
	assert.NoError(t, err)
	assert.NotNil(t, got)
	assert.Equal(t, ctype, got.CredentialType)
	assert.Equal(t, cid, got.CredentialId)
}
