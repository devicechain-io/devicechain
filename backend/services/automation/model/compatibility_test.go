// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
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

func TestQualifiedBoundDistinguishesTargetAndSpecCeilings(t *testing.T) {
	seam := &cappedTestSeam{storeSeam: newStoreSeam(), count: 25_000}
	api := sqliteStorage(t).api(seam)
	api.policy = admissionPolicy{maxDevices: 25_000, revision: 1}
	ctx := tenantCtx(tenantA)
	atCap := spec{maxDevices: 25_000}
	in := create(t, api, tenantA, "qualified-cap", atCap)
	out, err := api.Preview(ctx, string(doc(atCap)), &in.Token)
	require.NoError(t, err)
	require.Equal(t, Eligible, out.Eligibility)
	require.EqualValues(t, 25_000, out.Observed.MemberCount)
	require.EqualValues(t, 25_000, seam.bound)
	mustPublish(t, api, tenantA, in)

	lower := spec{maxDevices: 24_999}
	out, err = api.Preview(ctx, string(doc(lower)), nil)
	require.NoError(t, err)
	require.Equal(t, CodeCeilingExceeded, out.Eligibility)
	require.EqualValues(t, 25_000, out.Observed.MemberCount)

	seam.count++
	out, err = api.Preview(ctx, string(doc(atCap)), nil)
	require.NoError(t, err)
	require.Equal(t, CodeTargetRejected, out.Eligibility)
	require.Equal(t, TargetTooLarge, out.TargetCode)
	require.Nil(t, out.Observed)
}

func TestClosedAdmissionOnEveryPath(t *testing.T) {
	st := sqliteStorage(t)
	seam := newStoreSeam()
	api := st.api(seam)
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
}

func TestLargeCompletedWalksKeepAllMembers(t *testing.T) {
	st := sqliteStorage(t)
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "large-members", spec{})
	large := spec{maxDevices: 10_002}
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = ?, spec_digest = ? WHERE intent_id = ? AND version = 1",
		string(doc(large)), digestOf(t, large), r.id))

	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 10_001, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	previous, err := intent.DecodeMemberSet(r.runtime().LastMemberIds)
	require.NoError(t, err)
	require.Len(t, previous, 10_001)
	require.Equal(t, int64(10_001), previous[10_000])

	// Keep the entire first 10,000, replace the tail. Clipping to that prefix
	// would lose both the joining and leaving members.
	fl.set(func(f *fleet) { f.lamps[10_000] = lampsFrom(10_002, 1, "40")[0] })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	plans := r.plans()
	require.Len(t, plans, 2)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, plans[1].JoinedCount)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, plans[1].LeftCount)
	current, err := intent.DecodeMemberSet(r.runtime().LastMemberIds)
	require.NoError(t, err)
	require.Len(t, current, 10_001)
	require.Equal(t, int64(10_002), current[10_000])
}
