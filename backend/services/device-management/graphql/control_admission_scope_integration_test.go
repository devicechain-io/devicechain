// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

// What a member with limited access may learn from the admission evidence and from a claim's
// scope state, on a real server: both are decided by scope predicates that are PostgreSQL's.

// scopedViewer is a member limited to customer acme that holds device:read and no control:hold.
func scopedViewer(f controlHoldPG) context.Context {
	return f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "viewer",
		Authorities: []string{string(auth.DeviceRead)}, ScopeAnchors: []string{"customer:acme"}})
}

// everyAnswer asks about every pump on three keys, directly and in bulk, and returns each whole
// answer but its clock: everything a caller could compare between two moments.
func everyAnswer(ctx context.Context, t *testing.T) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, key := range []string{"setpoint", "mode", "another-key"} {
		for _, kind := range []string{"DIRECT", "BULK"} {
			a := mustAdmission(ctx, t, []string{"acme-pump", "globex-pump", "no-such-pump"}, key, askedEffect{class: "MANUAL", kind: kind})
			delete(a.top, "observedAt")
			out[key+" "+kind] = a.top
		}
	}
	return out
}

// 🔴 A member with limited access and no control:hold is answered only from what it can see. A
// claim outside its part of the tenant is indistinguishable from one that was never placed:
// placing it, tearing its group version down (so it is unresolved on the probed key), renewing
// it and releasing it change NOTHING in the member's answers, the generation included, which is
// not told at all. The controls prove the hidden claims are real and do cover the member's own
// device: an unscoped viewer and a scoped holder of control:hold are told what they decide.
func TestScopedViewerIsAnsweredOnlyFromClaimsItCanSeeOnPostgres(t *testing.T) {
	r, f := newAdmissionPG(t)
	operator, viewer := f.operator(), scopedViewer(f)
	acme := []string{"acme-pump"}
	bulk := askedEffect{class: "MANUAL", kind: "BULK"}

	before := everyAnswer(viewer, t)
	first := mustAdmission(viewer, t, acme, "setpoint", bulk)
	require.Nil(t, first.top["claimGeneration"], "the generation is withheld, not served as 0")
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), first.of(t, "acme-pump"))

	// Hidden claims: one on globex's device, one on the group version that holds acme-pump.
	globexHold := placeHold(t, operator, deviceHoldRequest("globex-pump"))["token"].(string)
	groupHold := placeHold(t, operator, groupHoldRequest("north", 1))["token"].(string)
	require.Equal(t, before, everyAnswer(viewer, t), "placing a hidden claim changed the member's answer")
	open := r.person("unscoped-viewer", auth.DeviceRead)
	told := mustAdmission(open, t, acme, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", nil), told.of(t, "acme-pump"), "the control: the claim covers the member's device")
	require.Equal(t, "2", told.top["claimGeneration"])
	holder := mustAdmission(f.holdMember("acme-user", "customer:acme"), t, acme, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", nil), holder.of(t, "acme-pump"),
		"a scoped holder of control:hold is told the outcome, not the claim")
	require.Equal(t, "2", holder.top["claimGeneration"])

	// The group version is torn down: the hidden claim is now unresolved on the keys it names.
	require.NoError(t, r.db().Unscoped().Where("group_token = ?", "north").Delete(&model.EntityGroupFacetRef{}).Error)
	require.Equal(t, before, everyAnswer(viewer, t), "a hidden unresolved claim changed the member's answer")
	require.Equal(t, answer("UNRESOLVED_SCOPE", nil, nil, nil), mustAdmission(open, t, acme, "setpoint", bulk).of(t, "acme-pump"),
		"the control: the unresolved claim decides the same question for a caller that sees it")
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), mustAdmission(open, t, acme, "another-key", bulk).of(t, "acme-pump"),
		"the control: the answer differs by key, which is what probing would read")

	// Hidden claim changes move the tenant's generation and nothing the member is told.
	requireServed(t, serve(t, operator, renewHoldDoc, map[string]any{"t": groupHold, "e": inAnHour()}), "renewing the hidden group hold")
	requireServed(t, serve(t, operator, releaseHoldDoc, map[string]any{"t": globexHold}), "releasing the hidden device hold")
	require.NotEqual(t, "2", mustAdmission(open, t, acme, "setpoint", bulk).top["claimGeneration"], "the control: the generation moved")
	require.Equal(t, before, everyAnswer(viewer, t), "a hidden claim change changed the member's answer")

	// A claim inside the member's scope does decide its answer; the generation stays withheld.
	requireServed(t, serve(t, operator, releaseHoldDoc, map[string]any{"t": groupHold}), "releasing the group hold")
	placeHold(t, operator, deviceHoldRequest("acme-pump"))
	visible := mustAdmission(viewer, t, acme, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", nil), visible.of(t, "acme-pump"))
	require.Nil(t, visible.top["claimGeneration"])
}

// 🔴 A claim stays readable by the anchors stamped when it was placed, so a member can still read
// a hold on a device that has since left its part of the tenant. scopeState must not tell it the
// device still exists: once the device is outside the member's scope the state is UNRESOLVED,
// and it is the same answer after the device is deleted. The operator is told the truth.
func TestScopeStateIsComputedUnderTheCallersScopeOnPostgres(t *testing.T) {
	_, f := newAdmissionPG(t)
	operator, acme := f.operator(), f.holdMember("acme-user", "customer:acme")
	token := placeHold(t, operator, deviceHoldRequest("acme-pump"))["token"].(string)
	const doc = `query($t: String!) { controlClaim(token: $t) { token scopeState scope { kind deviceToken } } }`
	read := func(ctx context.Context) map[string]any {
		t.Helper()
		out := serve(t, ctx, doc, map[string]any{"t": token})
		requireServed(t, out, "controlClaim with scopeState")
		claim, _ := out.data["controlClaim"].(map[string]any)
		require.NotNil(t, claim, "the claim must still be readable")
		return claim
	}
	inScope := map[string]any{"token": token, "scopeState": "RESOLVED", "scope": map[string]any{"kind": "DEVICE", "deviceToken": "acme-pump"}}
	require.Equal(t, inScope, read(acme))
	require.Equal(t, inScope, read(operator))

	// A group version is RESOLVED for the group's own member.
	north := f.holdMember("north-user", "group:north")
	groupHold := placeHold(t, north, groupHoldRequest("north", 1))["token"].(string)
	states := serve(t, north, `query($t: String!) { controlClaim(token: $t) { scopeState } }`, map[string]any{"t": groupHold})
	requireServed(t, states, "the group's member reading its hold")
	require.Equal(t, "RESOLVED", states.data["controlClaim"].(map[string]any)["scopeState"])

	// The device leaves acme: the member keeps the claim and is no longer told of the device.
	_, err := f.api.RemoveEntityRelationship(operator, "acme-pump-to-acme")
	require.NoError(t, err)
	gone := map[string]any{"token": token, "scopeState": "UNRESOLVED", "scope": map[string]any{"kind": "DEVICE", "deviceToken": nil}}
	require.Equal(t, gone, read(acme), "a device outside the member's scope must read as one that no longer exists")
	require.Equal(t, inScope, read(operator), "the control: the device still exists")

	// The device is deleted: the member's answer does not move, and now the operator's matches it.
	_, err = f.api.DeleteDevice(operator, "acme-pump")
	require.NoError(t, err)
	require.Equal(t, gone, read(acme))
	require.Equal(t, gone, read(operator))
}
