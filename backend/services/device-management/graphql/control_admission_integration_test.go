// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

// The served admission evidence on a real server, through the real migration chain: the same
// scenarios as the SQLite run, plus the one only PostgreSQL can decide, which claims a member
// with limited access may be told of.

func newAdmissionPG(t *testing.T) (admissionRig, controlHoldPG) {
	t.Helper()
	f := newControlHoldPG(t)
	t.Cleanup(func() { require.NoError(t, f.api.CloseCommandEvidence()) })
	// The evidence reader dials on its first read, inside that read's short deadline. Connect it here,
	// so that no test's first answer depends on how long authentication took. The trace goes in
	// first: the reader's pool takes its logger when it is opened.
	trace := traceAdmissionSQL(f.api)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	require.NoError(t, f.api.OpenCommandEvidenceForTest(ctx))
	return admissionRig{api: f.api, tenant: f.tenant, trace: trace}, f
}

func TestControlAdmissionAnswersEveryKindOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	admissionAnswerKinds(t, r)
}

func TestCommandControlEvidenceReadsNeverHeldBatchInOneStatementOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	commandControlEvidenceReadsNeverHeldBatchInOneStatement(t, r)
}

func TestServedCommandControlEvidenceRequiresCommandDeliveryAndReturnsFreshnessOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	servedCommandControlEvidenceRequiresCommandDeliveryAndReturnsFreshness(t, r)
}

func TestCommandControlEvidenceKeepsDeviceAndHeadTenantScopedOnPostgres(t *testing.T) {
	a, _ := newAdmissionPG(t)
	commandControlEvidenceKeepsDeviceAndHeadTenantScoped(t, a)
}

func TestControlAdmissionConfinesEveryoneButAServiceToItsOwnOriginOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	admissionOriginRules(t, r)
}

func TestControlAdmissionUnavailableIsAnErrorNotAnAnswerOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	admissionUnavailableProtocol(t, r)
}

func TestControlAdmissionGenerationIsALosslessStringOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	admissionGenerationRoundTrip(t, r)
}

func TestControlAdmissionChangesNothingOnPostgres(t *testing.T) {
	r, _ := newAdmissionPG(t)
	admissionIsInert(t, r)
}

// 🔴 HIDDEN == MISSING. A member limited to customer acme, holding control:hold, asks about its
// own device, which the operator's hold on the group version north@1 covers. That claim is
// outside the member's part of the tenant: the member is told the effect would be refused and
// by which kind of refusal, and NOT which claim. Globex's device reads exactly as a missing one.
// The controls: an unscoped colleague and the group's own member are told the claim.
func TestScopedAdmissionHidesWhatTheMemberCannotSeeOnPostgres(t *testing.T) {
	r, f := newAdmissionPG(t)
	operator := f.operator()
	globexHold := placeHold(t, operator, deviceHoldRequest("globex-pump"))["token"].(string)
	groupHold := placeHold(t, operator, groupHoldRequest("north", 1))["token"].(string)
	acme := f.holdMember("acme-user", "customer:acme")
	require.Equal(t, []string{}, claimTokens(t, acme, nil), "the premise: the member can read neither claim")

	pumps := []string{"acme-pump", "globex-pump", "no-such-pump"}
	bulk, direct := askedEffect{class: "MANUAL", kind: "BULK"}, askedEffect{class: "MANUAL", kind: "DIRECT"}

	seen := mustAdmission(acme, t, pumps, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", nil), seen.of(t, "acme-pump"),
		"the outcome is told, the claim outside the member's scope is not")
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), seen.of(t, "globex-pump"))
	require.Equal(t, seen.of(t, "no-such-pump"), seen.of(t, "globex-pump"), "a hidden device must read as a missing one")
	over := mustAdmission(acme, t, pumps, "setpoint", direct)
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, nil), over.of(t, "acme-pump"))
	for _, a := range []admission{seen, over} {
		text := asText(a.top)
		require.NotContains(t, text, groupHold, "the member was told a claim outside its scope")
		require.NotContains(t, text, globexHold, "the member was told a claim outside its scope")
	}

	// The controls: the same question, answered with the claim for callers that can read it.
	colleague := r.person("colleague", auth.DeviceRead, auth.ControlHold)
	open := mustAdmission(colleague, t, pumps, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", groupHold), open.of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", globexHold), open.of(t, "globex-pump"))
	north := f.holdMember("north-user", "group:north")
	inGroup := mustAdmission(north, t, pumps, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", groupHold), inGroup.of(t, "acme-pump"),
		"a scoped member is told a claim inside its scope")
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), inGroup.of(t, "globex-pump"))

	// A claim inside acme's scope decides once the group's is gone: now the member is told it.
	requireServed(t, serve(t, operator, releaseHoldDoc, map[string]any{"t": groupHold}), "releasing the group hold")
	ownScope := placeHold(t, operator, deviceHoldRequest("acme-pump"))["token"].(string)
	require.Equal(t, []string{ownScope}, claimTokens(t, acme, map[string]any{"liveOnly": true}))
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", ownScope),
		mustAdmission(acme, t, pumps, "setpoint", bulk).of(t, "acme-pump"))

	// Inside the scope but without control:hold: the claim could not be read, so it is not told.
	viewer := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "viewer",
		Authorities: []string{string(auth.DeviceRead)}, ScopeAnchors: []string{"customer:acme"}})
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", nil),
		mustAdmission(viewer, t, pumps, "setpoint", bulk).of(t, "acme-pump"))
}
