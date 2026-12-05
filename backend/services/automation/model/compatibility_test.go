// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func TestPhaseBRefusesChangedAdmissionPolicy(t *testing.T) {
	st := sqliteStorage(t)
	api := st.api(newStoreSeam())
	in := create(t, api, tenantA, "policy-race", spec{maxDevices: 10_000})
	before := eventsOf(t, api, tenantA, in)
	api.betweenPhases = func() {
		api.policyMu.Lock()
		defer api.policyMu.Unlock()
		api.policy = admissionPolicy{maxDevices: 9_999, revision: 1}
	}
	_, err := publish(t, api, tenantA, in)
	wantCode(t, err, CodeConflict)
	require.Equal(t, in, reread(t, api, tenantA, in.Token))
	require.Equal(t, before, eventsOf(t, api, tenantA, in))
	require.Empty(t, versionsOf(t, api, tenantA, in.Token))
}

type cappedTestSeam struct {
	*storeSeam
	count int64
	bound int64
}

func (s *cappedTestSeam) DigestBounded(_ context.Context, t Target, _ string, bound int64) (DigestAnswer, error) {
	s.bound = bound
	if s.count > bound {
		return rejected(TargetTooLarge), nil
	}
	answer := accepted(s.count)
	answer.ResolvedVersion = t.Version
	return answer, nil
}

type v112DigestSeam struct{ cappedTestSeam }

func (s *v112DigestSeam) Digest(ctx context.Context, t Target, key string) (DigestAnswer, error) {
	answer, err := s.DigestBounded(ctx, t, key, 10_000)
	s.bound = 0 // observationBound was omitted on this request
	return answer, err
}

func TestDigestRequestAgainstV112(t *testing.T) {
	ctx := context.Background()
	target := Target{GroupToken: "fleet", Version: 1}
	const futureAdmissionCeiling = 100_000
	seam := &v112DigestSeam{cappedTestSeam{count: futureAdmissionCeiling}}
	implicit, err := seam.Digest(ctx, target, "dim")
	require.NoError(t, err)
	require.True(t, implicit.Rejected)
	require.NotNil(t, implicit.Code)
	require.Equal(t, TargetTooLarge, *implicit.Code)

	for _, tc := range []struct{ size, explicitBound int64 }{
		{9_999, 9_999},
		{10_000, 0},
		{10_001, 10_001},
		{futureAdmissionCeiling, futureAdmissionCeiling},
	} {
		t.Run(fmt.Sprint(tc.size), func(t *testing.T) {
			seam.count = tc.size
			answer, err := digestAtBound(ctx, seam, target, "dim", tc.size)
			require.NoError(t, err)
			require.False(t, answer.Rejected, "v1.12 rejected a %d-member target with observationBound=%d (zero means omitted)", tc.size, seam.bound)
			require.Equal(t, tc.size, answer.MemberCount)
			require.Equal(t, tc.explicitBound, seam.bound)
		})
	}

	// The two ceilings are currently equal. A runtime test only sees accidental coupling
	// once admission is raised, so also guard the selector's dependency at today's ceiling.
	t.Run("independent of admission", func(t *testing.T) {
		file, err := parser.ParseFile(token.NewFileSet(), "seam.go", nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			if selector, ok := n.(*ast.SelectorExpr); ok && selector.Sel.Name == "MaxDevicesPerIntent" {
				t.Error("digest request routing must be independent of the admission ceiling")
			}
			return true
		})
	})
}

func TestQualifiedBoundDistinguishesTargetAndSpecCeilings(t *testing.T) {
	seam := &cappedTestSeam{storeSeam: newStoreSeam(), count: 25_000}
	ctx, cancel := WithPublishDeadline(context.Background())
	defer cancel()
	const bound = 25_000
	observe := func(ceiling int64) (*DigestAnswer, error) {
		return observeTarget(ctx, parsed(t, spec{maxDevices: ceiling}), 0, nil, seam, DefaultRulings(), bound, nil)
	}
	out, err := observe(bound)
	require.NoError(t, err)
	require.EqualValues(t, bound, out.MemberCount)
	require.EqualValues(t, bound, seam.bound)

	out, err = observe(bound - 1)
	wantCode(t, err, CodeCeilingExceeded)
	require.EqualValues(t, bound, out.MemberCount)

	seam.count++
	out, err = observe(bound)
	require.Equal(t, TargetTooLarge, wantCode(t, err, CodeTargetRejected).TargetCode)
	require.Nil(t, out)
}

func TestClosedAdmissionOnEveryPath(t *testing.T) {
	for _, policy := range []admissionPolicy{{}, {maxDevices: 25_000, revision: 1}} {
		t.Run(fmt.Sprintf("policy %d", policy.maxDevices), func(t *testing.T) {
			testClosedAdmission(t, policy)
		})
	}
}

func testClosedAdmission(t *testing.T, policy admissionPolicy) {
	t.Helper()
	st := sqliteStorage(t)
	seam := &cappedTestSeam{storeSeam: newStoreSeam(), count: 10_000}
	api := st.api(seam)
	api.policy = policy
	ctx := tenantCtx(tenantA)
	atCap := spec{maxDevices: 10_000}
	overCap := spec{maxDevices: 10_001}
	seam.members["quay-lamps"] = 10_000
	in := create(t, api, tenantA, "at-cap", atCap)
	preview, err := api.Preview(ctx, string(doc(atCap)), &in.Token)
	require.NoError(t, err)
	require.Equal(t, Eligible, preview.Eligibility)
	require.EqualValues(t, 10_000, preview.Observed.MemberCount)
	atCap.value = "41"
	in, err = api.ReplaceDraft(ctx, in.Token, string(doc(atCap)), in.DraftDigest.String, person)
	require.NoError(t, err)
	in = mustPublish(t, api, tenantA, in)
	_, err = api.Rollback(ctx, in.Token, 1, person)
	require.NoError(t, err)

	_, err = api.Preview(ctx, string(doc(overCap)), nil)
	wantCode(t, err, CodeInvalidSpec)
	_, err = api.Create(ctx, CreateRequest{Token: "over-cap", Name: "Over cap", Spec: string(doc(overCap))}, person)
	wantCode(t, err, CodeInvalidSpec)
	_, err = api.ReplaceDraft(ctx, in.Token, string(doc(overCap)), in.DraftDigest.String, person)
	wantCode(t, err, CodeInvalidSpec)

	// A newer writer has stored an oversized draft and historical version. Even an
	// idempotent republish or rollback must check admission before returning success.
	digest := digestOf(t, overCap)
	require.NoError(t, st.raw("UPDATE intents SET draft_spec = ?, draft_digest = ? WHERE id = ?",
		string(doc(overCap)), digest, in.ID))
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = ?, spec_digest = ? WHERE intent_id = ? AND version = 1",
		string(doc(overCap)), digest, in.ID))
	before := reread(t, api, tenantA, in.Token)
	events := eventsOf(t, api, tenantA, in)
	calls := seam.calls
	_, err = api.Publish(ctx, in.Token, digest, person)
	wantCode(t, err, CodeInvalidSpec)
	_, err = api.Rollback(ctx, in.Token, 1, person)
	wantCode(t, err, CodeInvalidSpec)
	require.Equal(t, calls, seam.calls)
	require.Equal(t, before, reread(t, api, tenantA, in.Token))
	require.Equal(t, events, eventsOf(t, api, tenantA, in))
	require.Len(t, versionsOf(t, api, tenantA, in.Token), 1)
}

func TestDeclaredDeviceQuotaIndependentOfIntentCount(t *testing.T) {
	quotaEntries := entries(5, intent.LifecycleShadow)
	for i := range quotaEntries {
		quotaEntries[i].Token = fmt.Sprintf("large-%d", i)
		quotaEntries[i].PublishedSpec = doc(spec{maxDevices: 98_000})
	}
	quotaEntries[0].Lifecycle = intent.LifecycleSuspended
	next := parsed(t, spec{maxDevices: 10_000})
	require.NoError(t, CheckCreate(quotaEntries))
	require.NoError(t, CheckObservedDevices(quotaEntries, 10, next))
	quotaEntries[0].PublishedSpec = doc(spec{maxDevices: 98_001})
	err := wantCode(t, CheckObservedDevices(quotaEntries, 10, next), CodeQuotaExceeded)
	require.Equal(t, QuotaObservedDevices, err.Quota)
}

func TestStoredLargerVersionAcrossReaderGenerations(t *testing.T) {
	st := sqliteStorage(t)
	seam := newStoreSeam()
	writer := st.api(seam)
	larger := spec{group: "large-group", value: "42"}
	in := mustPublish(t, writer, tenantA, create(t, writer, tenantA, "stored-large", larger))
	larger.maxDevices = 10_001
	s := parsed(t, larger)
	canonical, err := intent.Canonical(s)
	require.NoError(t, err)
	digest := digestOf(t, larger)
	require.NoError(t, st.raw("UPDATE intents SET draft_spec = ?, draft_digest = ? WHERE id = ?",
		string(canonical), digest, in.ID))
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = ?, spec_digest = ? WHERE intent_id = ? AND version = 1",
		string(canonical), digest, in.ID))

	ctx := tenantCtx(tenantA)
	old := st.api(seam)
	// v1.11 has the same parser and canonical format with this narrower ceiling.
	old.parseStored = func(doc []byte) (intent.Spec, error) {
		s, err := intent.Parse(doc)
		if err == nil && s.Ceiling.MaxDevices > 10_000 {
			return intent.Spec{}, intent.ErrInvalidSpec
		}
		return s, err
	}
	for _, api := range []*Api{old, writer} {
		require.Equal(t, string(canonical), reread(t, api, tenantA, in.Token).DraftSpec.String)
		require.Equal(t, string(canonical), versionsOf(t, api, tenantA, in.Token)[0].Spec)
		_, err = api.Publish(ctx, in.Token, digest, person)
		wantCode(t, err, CodeInvalidSpec)
		_, err = api.Rollback(ctx, in.Token, 1, person)
		wantCode(t, err, CodeInvalidSpec)
	}
	same := spec{group: "small-group"}
	preview, err := old.Preview(ctx, string(doc(same)), nil)
	require.NoError(t, err)
	require.Equal(t, CodeStoredSpecInvalid, preview.Eligibility)
	require.Equal(t, in.Token, preview.OtherIntentToken)
	preview, err = writer.Preview(ctx, string(doc(same)), nil)
	require.NoError(t, err)
	require.Equal(t, Eligible, preview.Eligibility)

	different := create(t, old, tenantA, "another-key", spec{key: "another-key"})
	events := eventsOf(t, old, tenantA, different)
	_, err = publish(t, old, tenantA, different)
	require.Equal(t, in.Token, wantCode(t, err, CodeStoredSpecInvalid).OtherIntentToken)
	require.Empty(t, versionsOf(t, old, tenantA, different.Token))
	require.Zero(t, reread(t, old, tenantA, different.Token).Epoch)
	require.Equal(t, events, eventsOf(t, old, tenantA, different))
	mustPublish(t, writer, tenantA, different)

	suspended, err := writer.Suspend(ctx, in.Token, nil, person)
	require.NoError(t, err)
	before := eventsOf(t, writer, tenantA, suspended)
	_, err = old.Resume(ctx, in.Token, person)
	wantCode(t, err, CodeStoredSpecInvalid)
	require.Equal(t, suspended, reread(t, writer, tenantA, in.Token))
	require.Equal(t, before, eventsOf(t, writer, tenantA, in))
	resumed, err := writer.Resume(ctx, in.Token, person)
	require.NoError(t, err)
	require.Equal(t, string(intent.LifecycleShadow), resumed.Lifecycle)
	require.Equal(t, suspended.Epoch+1, resumed.Epoch)
}

func TestStoredIntentGrowthSeparatesDeclaredAndCompatibilityCeilings(t *testing.T) {
	st := sqliteStorage(t)
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "growing-target", spec{})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	pages := fl.count(opPage)

	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 10_001, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	p := r.plans()[1]
	require.False(t, p.CeilingExceeded)
	require.Zero(t, p.TargetCount)
	require.Equal(t, TargetTooLarge, p.TargetRejectedCode)
	require.Equal(t, pages, fl.count(opPage))

	large := spec{maxDevices: 25_000}
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = ?, spec_digest = ? WHERE intent_id = ? AND version = 1",
		string(doc(large)), digestOf(t, large), r.id))

	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 25_001, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	p = r.plans()[2]
	require.True(t, p.CeilingExceeded)
	require.EqualValues(t, 25_001, p.TargetCount)
	require.Empty(t, p.TargetRejectedCode)
	require.Equal(t, pages, fl.count(opPage))

	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, intent.MaxCompatibleDevicesPerIntent+1, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	p = r.plans()[3]
	require.False(t, p.CeilingExceeded)
	require.Zero(t, p.TargetCount)
	require.Equal(t, TargetTooLarge, p.TargetRejectedCode)
	require.Equal(t, pages, fl.count(opPage))
}

func TestCandidateGroupUsesOnlyCurrentVersionsOfObservingIntentInTenant(t *testing.T) {
	st := sqliteStorage(t)
	api := st.api(newStoreSeam())
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "suspended", spec{}))
	_, err := api.Suspend(tenantCtx(tenantA), in.Token, nil, person)
	require.NoError(t, err)
	retired := mustPublish(t, api, tenantA, create(t, api, tenantA, "retired", spec{}))
	_, err = api.Retire(tenantCtx(tenantA), retired.Token, person)
	require.NoError(t, err)
	moved := mustPublish(t, api, tenantA, create(t, api, tenantA, "moved", spec{}))
	moved, err = api.ReplaceDraft(tenantCtx(tenantA), moved.Token, string(doc(spec{key: "other"})), moved.DraftDigest.String, person)
	require.NoError(t, err)
	mustPublish(t, api, tenantA, moved)
	foreign := mustPublish(t, api, tenantB, create(t, api, tenantB, "other-tenant", spec{}))
	// The version table has no foreign key. A version with another tenant's ID
	// must never supply the spec of a header in this tenant.
	require.NoError(t, st.raw("UPDATE intents SET tenant_id = ? WHERE id = ?", tenantA, foreign.ID))

	s := parsed(t, spec{})
	group, err := candidateGroup(api.RDB.DB(tenantCtx(tenantA)), tenantA, s.Point.ConfigKey, string(s.Class))
	require.NoError(t, err)
	require.Len(t, group, 1)
	require.Equal(t, int64(in.ID), group[0].IntentID)
	require.Equal(t, intent.LifecycleSuspended, group[0].Lifecycle)
}

func TestLargeCompletedWalksKeepAllMembers(t *testing.T) {
	const count = intent.MaxCompatibleDevicesPerIntent
	st := sqliteStorage(t)
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "large-members", spec{})
	large := spec{maxDevices: count}
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = ?, spec_digest = ? WHERE intent_id = ? AND version = 1",
		string(doc(large)), digestOf(t, large), r.id))

	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, count, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	previous, err := intent.DecodeMemberSet(r.runtime().LastMemberIds)
	require.NoError(t, err)
	require.Len(t, previous, count)
	require.Equal(t, int64(count), previous[count-1])

	// Keep the entire prefix and replace only the last member.
	fl.set(func(f *fleet) { f.lamps[count-1] = lampsFrom(count+1, 1, "40")[0] })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	plans := r.plans()
	require.Len(t, plans, 2)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, plans[1].JoinedCount)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, plans[1].LeftCount)
	current, err := intent.DecodeMemberSet(r.runtime().LastMemberIds)
	require.NoError(t, err)
	require.Len(t, current, count)
	require.Equal(t, previous[:count-1], current[:count-1])
	require.Equal(t, int64(count+1), current[count-1])
}
