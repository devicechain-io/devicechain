// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// The storage suite: every lifecycle write through the Api, against a database. It runs on SQLite
// here (TestStorageSuiteOnSQLite) and, under the integration tag, against PostgreSQL as the area's
// DML-only runtime role (TestStorageSuiteOnPostgresAsTheRuntimeRole), so the same assertions
// cover the real grants, the real lock and the real database clock.

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	tenantA = "acme"
	tenantB = "globex"
	person  = "jane@acme.test"
)

func tenantCtx(tenant string) context.Context {
	ctx := core.WithTenant(context.Background(), tenant)
	return auth.WithClaims(ctx, &auth.Claims{Tenant: tenant, Username: person, TokenType: auth.TokenTypeAccess})
}

// storeSeam is a concurrency-safe fake of device-management's seam for the storage suite: every
// target is a published dynamic group whose members all declare LONG, members[group] of them
// (5 by default), and two groups intersect exactly when the pair is in overlaps.
type storeSeam struct {
	mu       sync.Mutex
	members  map[string]int64
	overlaps map[[2]string]bool
	fail     error
	calls    int
	// state changes the digest every target answers.
	state int
	// large, when set, is what one member of every target holds: a value the digest reports by its
	// length alone, and DigestOversize reads.
	large string
	// between, when set, runs before DigestOversize reads: what changed since Digest did.
	between func(*storeSeam)
}

func (s *storeSeam) DigestOversize(ctx context.Context, t Target, key string, bound int64) (DigestAnswer, error) {
	s.mu.Lock()
	if s.between != nil {
		s.between(s)
	}
	large := "sha256:" + s.large
	s.mu.Unlock()
	a, err := s.Digest(ctx, t, key)
	if a.MemberCount > bound {
		return DigestAnswer{Rejected: true, Code: ptr("TARGET_TOO_LARGE")}, err
	}
	if a.OversizeCount > 0 {
		a.OversizeDigest = &large
	}
	return a, err
}

func newStoreSeam() *storeSeam {
	return &storeSeam{members: map[string]int64{}, overlaps: map[[2]string]bool{}}
}

func (s *storeSeam) overlap(a, b string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overlaps[[2]string{a, b}], s.overlaps[[2]string{b, a}] = true, true
}

func (s *storeSeam) Digest(_ context.Context, t Target, _ string) (DigestAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.fail != nil {
		return DigestAnswer{}, s.fail
	}
	n, ok := s.members[t.GroupToken]
	if !ok {
		n = 5
	}
	a := DigestAnswer{ResolvedVersion: t.Version, MemberCount: n, PresentCount: 0, Digest: ptr("sha256:" + fmt.Sprintf("%064d", s.state))}
	if s.large != "" {
		a.PresentCount, a.OversizeCount = 1, 1
	}
	if n > 0 {
		a.Declarations = []Declaration{{DeclaredValueType: ptr(intent.ValueTypeLong), Count: n}}
	}
	return a, nil
}

func (s *storeSeam) Intersect(_ context.Context, a, b Target) (IntersectAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.fail != nil {
		return IntersectAnswer{}, s.fail
	}
	return IntersectAnswer{Intersects: ptr(s.overlaps[[2]string{a.GroupToken, b.GroupToken}])}, nil
}

// storage is one database the suite runs against.
type storage struct {
	// api builds an Api over the database, as one pod would.
	api func(seam Seam) *Api
	// raw runs a statement as the database's owner, for planting state the Api cannot write.
	raw func(stmt string, args ...any) error
}

type storageOpener func(t *testing.T) storage

func sqliteStorage(t *testing.T) storage {
	// The tables come from the chain, not from the live models, so the migration's own indexes
	// (the token's uniqueness among them) are what the suite runs against.
	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(db))
	require.NoError(t, schema.NewIntentStatusEpochSchema().Migrate(db))
	require.NoError(t, schema.NewShadowStorageSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	require.NoError(t, schema.NewAgentProposalsSchema().Migrate(db))
	require.NoError(t, schema.NewOutcomesSchema().Migrate(db))
	mgr := &rdb.RdbManager{Database: db}
	return storage{
		api: func(seam Seam) *Api { return NewApi(mgr, seam) },
		raw: func(stmt string, args ...any) error { return db.Exec(stmt, args...).Error },
	}
}

func TestStorageSuiteOnSQLite(t *testing.T) { runStorageSuite(t, sqliteStorage) }

func create(t *testing.T, api *Api, tenant, token string, s spec) *Intent {
	t.Helper()
	in, err := api.Create(tenantCtx(tenant), CreateRequest{Token: token, Name: "n " + token, Spec: string(doc(s))}, person)
	require.NoError(t, err)
	return in
}

func publish(t *testing.T, api *Api, tenant string, in *Intent) (*Intent, error) {
	t.Helper()
	return api.Publish(tenantCtx(tenant), in.Token, in.DraftDigest.String, person)
}

func mustPublish(t *testing.T, api *Api, tenant string, in *Intent) *Intent {
	t.Helper()
	out, err := publish(t, api, tenant, in)
	require.NoError(t, err)
	return out
}

func versionsOf(t *testing.T, api *Api, tenant, token string) []IntentVersion {
	t.Helper()
	found, err := api.IntentVersions(tenantCtx(tenant), token, rdb.Pagination{PageNumber: 1, PageSize: 100})
	require.NoError(t, err)
	return found.Results
}

func eventsOf(t *testing.T, api *Api, tenant string, in *Intent) []IntentEvent {
	t.Helper()
	var evs []IntentEvent
	require.NoError(t, api.RDB.DB(tenantCtx(tenant)).Where("intent_id = ?", int64(in.ID)).Order("id").Find(&evs).Error)
	return evs
}

func kinds(evs []IntentEvent) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Kind
	}
	return out
}

func reread(t *testing.T, api *Api, tenant, token string) *Intent {
	t.Helper()
	in, err := api.IntentByToken(tenantCtx(tenant), token)
	require.NoError(t, err)
	return in
}

func runStorageSuite(t *testing.T, open storageOpener) {
	t.Run("the whole lifecycle, its epochs, versions and events", func(t *testing.T) { lifecycleWalk(t, open(t)) })
	t.Run("every lifecycle cell", func(t *testing.T) { everyCell(t, open) })
	t.Run("publish refuses with no seam or a failing one and writes nothing", func(t *testing.T) { seamRefusals(t, open(t)) })
	t.Run("overlap", func(t *testing.T) { overlap(t, open(t)) })
	t.Run("the intents quota", func(t *testing.T) { intentsQuota(t, open(t)) })
	t.Run("the observed-devices quota", func(t *testing.T) { observedQuota(t, open(t)) })
	t.Run("phase B refuses what moved after phase A", func(t *testing.T) { phaseBRefusesMoves(t, open(t)) })
	t.Run("tenants are isolated", func(t *testing.T) { isolation(t, open(t)) })
	t.Run("a fenced tenant is refused every mutation", func(t *testing.T) { fenced(t, open(t)) })
	t.Run("a stored spec this build refuses blocks publish", func(t *testing.T) { storedSpecInvalid(t, open(t)) })
	t.Run("the compare-and-set refuses a row that moved", func(t *testing.T) { casRefusesAMovedRow(t, open(t)) })
	t.Run("a preview decides as publish does and writes nothing", func(t *testing.T) { previews(t, open(t)) })
	runTickSuite(t, open)
	runEvaluateSuite(t, open)
	runStatusSuite(t, open)
	runPruneSuite(t, open)
	runHistorySuite(t, open)
	t.Run("reviewed promotion stays in SHADOW", func(t *testing.T) { promotionWorkflow(t, open(t)) })
	t.Run("an agent proposes an intent and people approve it", func(t *testing.T) { agentIntents(t, open(t)) })
}

func lifecycleWalk(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := create(t, api, tenantA, "dim-quay", spec{})
	require.Equal(t, string(intent.LifecycleDraft), in.Lifecycle)
	require.Equal(t, int64(0), in.Epoch)
	require.Equal(t, person, in.Owner)
	require.Equal(t, digestOf(t, spec{}), in.DraftDigest.String)

	// A draft edit is a compare-and-set on the draft digest, and moves no epoch.
	_, err := api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "42"})), "sha256:stale", person)
	wantCode(t, err, CodeConflict)
	in, err = api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "42"})), in.DraftDigest.String, person)
	require.NoError(t, err)
	require.Equal(t, int64(0), in.Epoch)
	require.Equal(t, digestOf(t, spec{value: "42"}), in.DraftDigest.String)

	in = mustPublish(t, api, tenantA, in)
	require.Equal(t, string(intent.LifecycleShadow), in.Lifecycle)
	require.Equal(t, int64(1), in.Epoch)
	require.Equal(t, int32(1), in.PublishedVersion.Int32)
	require.True(t, in.ShadowSince.Valid)

	// Idempotence: the published digest again writes nothing and bumps nothing.
	again := mustPublish(t, api, tenantA, in)
	require.Equal(t, int64(1), again.Epoch)
	require.Len(t, versionsOf(t, api, tenantA, in.Token), 1)

	in, err = api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "43"})), in.DraftDigest.String, person)
	require.NoError(t, err)
	require.Equal(t, string(intent.LifecycleShadow), in.Lifecycle, "a draft edit leaves the published intent in SHADOW")
	in = mustPublish(t, api, tenantA, in)
	require.Equal(t, int64(2), in.Epoch)
	require.Equal(t, int32(2), in.PublishedVersion.Int32)

	in, err = api.Rollback(ctx, in.Token, 1, person)
	require.NoError(t, err)
	require.Equal(t, int64(3), in.Epoch)
	require.Equal(t, int32(3), in.PublishedVersion.Int32)
	vs := versionsOf(t, api, tenantA, in.Token)
	require.Len(t, vs, 3)
	require.Equal(t, int32(3), vs[0].Version, "newest first")
	require.Equal(t, vs[2].SpecDigest, vs[0].SpecDigest, "a rollback re-publishes the earlier spec")
	require.Equal(t, digestOf(t, spec{value: "43"}), in.DraftDigest.String, "a rollback leaves the draft alone")
	_, err = api.Rollback(ctx, in.Token, 9, person)
	wantCode(t, err, CodeNotInState)

	// Every version's digest is the digest of its own stored spec.
	for _, v := range vs {
		s, err := intent.Parse([]byte(v.Spec))
		require.NoError(t, err)
		d, err := intent.SpecDigest(s)
		require.NoError(t, err)
		require.Equal(t, v.SpecDigest, d)
		require.Equal(t, intent.CompilerBuild, v.CompilerBuild)
		require.Equal(t, person, v.PublishedBy)
	}

	shadowSince := in.ShadowSince.Time
	in, err = api.Suspend(ctx, in.Token, ptr("dock works"), person)
	require.NoError(t, err)
	require.Equal(t, string(intent.LifecycleSuspended), in.Lifecycle)
	require.Equal(t, SuspendCodeManual, in.SuspendCode)
	require.Equal(t, int64(4), in.Epoch)
	_, err = publish(t, api, tenantA, in)
	wantCode(t, err, CodeNotInState)
	_, err = api.Rollback(ctx, in.Token, 1, person)
	wantCode(t, err, CodeNotInState)

	in, err = api.Resume(ctx, in.Token, person)
	require.NoError(t, err)
	require.Equal(t, string(intent.LifecycleShadow), in.Lifecycle)
	require.Equal(t, "", in.SuspendCode)
	require.Equal(t, int64(5), in.Epoch)
	require.False(t, in.ShadowSince.Time.Before(shadowSince), "resume restarts shadow_since")
	require.True(t, in.ShadowSince.Time.Equal(in.StateChangedAt.Time), "resume sets shadow_since to its own time")

	in, err = api.Retire(ctx, in.Token, person)
	require.NoError(t, err)
	require.Equal(t, string(intent.LifecycleRetired), in.Lifecycle)
	require.Equal(t, int64(6), in.Epoch)

	evs := eventsOf(t, api, tenantA, in)
	require.Equal(t, []string{EventCreated, EventPublished, EventPublished, EventRolledBack, EventSuspended, EventResumed, EventRetired}, kinds(evs))
	for i, e := range evs {
		require.Equal(t, int64(i), e.Epoch.Int64, "event %d records the epoch it moved to", i)
		require.Equal(t, person, e.Actor.String)
	}
	require.Equal(t, "dock works", evs[4].Note.String)

	// A retired token is never reusable.
	_, err = api.Create(ctx, CreateRequest{Token: in.Token, Name: "again", Spec: string(doc(spec{}))}, person)
	wantCode(t, err, CodeConflict)
}

// reach puts a new intent in lifecycle l through the Api (ACTIVE, which nothing writes, is
// planted directly).
func reach(t *testing.T, st storage, api *Api, token string, l intent.Lifecycle) *Intent {
	t.Helper()
	ctx := tenantCtx(tenantA)
	in := create(t, api, tenantA, token, spec{key: "k-" + token})
	var err error
	switch l {
	case intent.LifecycleDraft:
	case intent.LifecycleShadow:
		in = mustPublish(t, api, tenantA, in)
	case intent.LifecycleSuspended:
		in = mustPublish(t, api, tenantA, in)
		in, err = api.Suspend(ctx, token, nil, person)
	case intent.LifecycleRetired:
		in, err = api.Retire(ctx, token, person)
	case intent.LifecycleActive:
		in = mustPublish(t, api, tenantA, in)
		require.NoError(t, st.raw(`UPDATE intents SET lifecycle = 'ACTIVE' WHERE token = ?`, token))
		in = reread(t, api, tenantA, token)
	}
	require.NoError(t, err)
	require.Equal(t, string(l), in.Lifecycle)
	return in
}

// everyCell drives each (lifecycle, op) pair of the transition table through the Api and checks
// the outcome is the table's: allowed cells land in their lifecycle with the epoch rule, every
// other cell is NOT_IN_STATE and changes nothing.
func everyCell(t *testing.T, open storageOpener) {
	from := []intent.Lifecycle{intent.LifecycleDraft, intent.LifecycleShadow, intent.LifecycleSuspended,
		intent.LifecycleRetired, intent.LifecycleActive}
	ops := []Op{OpUpdateDraft, OpPublish, OpRollback, OpSuspend, OpResume, OpRetire}
	st := open(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	n := 0
	for _, l := range from {
		for _, op := range ops {
			n++
			token := fmt.Sprintf("cell-%d", n)
			before := reach(t, st, api, token, l)
			var after *Intent
			var err error
			switch op {
			case OpUpdateDraft:
				after, err = api.ReplaceDraft(ctx, token, string(doc(spec{key: "k-" + token, value: "77"})), before.DraftDigest.String, person)
			case OpPublish:
				if before.Lifecycle == string(intent.LifecycleShadow) {
					// Make it a real publish rather than the idempotent one.
					before, err = api.ReplaceDraft(ctx, token, string(doc(spec{key: "k-" + token, value: "78"})), before.DraftDigest.String, person)
					require.NoError(t, err)
				}
				after, err = api.Publish(ctx, token, before.DraftDigest.String, person)
			case OpRollback:
				if before.Lifecycle == string(intent.LifecycleShadow) {
					// Publish a second version, so rolling back to the first is a real change.
					before, err = api.ReplaceDraft(ctx, token, string(doc(spec{key: "k-" + token, value: "79"})), before.DraftDigest.String, person)
					require.NoError(t, err)
					before, err = api.Publish(ctx, token, before.DraftDigest.String, person)
					require.NoError(t, err)
				}
				after, err = api.Rollback(ctx, token, 1, person)
			case OpSuspend:
				after, err = api.Suspend(ctx, token, nil, person)
			case OpResume:
				after, err = api.Resume(ctx, token, person)
			case OpRetire:
				after, err = api.Retire(ctx, token, person)
			}
			want, refused := Transition(l, op)
			cur := reread(t, api, tenantA, token)
			if refused != nil {
				wantCode(t, err, CodeNotInState)
				require.Equal(t, before.Epoch, cur.Epoch, "%s/%s: a refusal changes nothing", l, op)
				require.Equal(t, before.Lifecycle, cur.Lifecycle)
				continue
			}
			require.NoError(t, err, "%s/%s", l, op)
			require.Equal(t, string(want.To), after.Lifecycle, "%s/%s", l, op)
			wantEpoch := before.Epoch
			if want.BumpEpoch {
				wantEpoch++
			}
			require.Equal(t, wantEpoch, cur.Epoch, "%s/%s: the epoch rule", l, op)
			require.NotEqual(t, string(intent.LifecycleActive), cur.Lifecycle, "nothing writes ACTIVE")
		}
	}
}

func seamRefusals(t *testing.T, st storage) {
	ctx := tenantCtx(tenantA)
	none := st.api(nil)
	in := create(t, none, tenantA, "no-seam", spec{})
	_, err := publish(t, none, tenantA, in)
	wantCode(t, err, CodeDependencyUnavailable)

	failing := newStoreSeam()
	failing.fail = &SeamError{Code: SeamTimeout, Message: "slow"}
	_, err = publish(t, st.api(failing), tenantA, in)
	e := wantCode(t, err, CodeDependencyUnavailable)
	require.Equal(t, SeamTimeout, e.SeamCode)

	cur := reread(t, none, tenantA, in.Token)
	require.Equal(t, string(intent.LifecycleDraft), cur.Lifecycle)
	require.Equal(t, int64(0), cur.Epoch)
	require.False(t, cur.PublishedVersion.Valid)
	require.Empty(t, versionsOf(t, none, tenantA, in.Token))
	require.Equal(t, []string{EventCreated}, kinds(eventsOf(t, none, tenantA, in)))
	_ = ctx
}

func overlap(t *testing.T, st storage) {
	seam := newStoreSeam()
	api := st.api(seam)
	ctx := tenantCtx(tenantA)
	first := mustPublish(t, api, tenantA, create(t, api, tenantA, "first", spec{group: "quay-north", value: "40"}))
	seam.overlap("quay-north", "quay-south")

	second := create(t, api, tenantA, "second", spec{group: "quay-south", value: "41"})
	_, err := publish(t, api, tenantA, second)
	e := wantCode(t, err, CodeOverlappingIntent)
	require.Equal(t, first.Token, e.OtherIntentToken)
	require.Equal(t, first.Token, e.Extensions()["otherIntentToken"])

	// A SUSPENDED intent still holds its devices.
	_, err = api.Suspend(ctx, first.Token, nil, person)
	require.NoError(t, err)
	_, err = publish(t, api, tenantA, second)
	wantCode(t, err, CodeOverlappingIntent)

	// A different class is a different subject: no intersection is asked, and it publishes.
	third := create(t, api, tenantA, "third", spec{group: "quay-south", value: "41", class: string(intent.ClassOptimization)})
	calls := seam.calls
	mustPublish(t, api, tenantA, third)
	require.Equal(t, calls+1, seam.calls, "only the digest is asked across subjects")

	// A retired intent holds nothing.
	_, err = api.Retire(ctx, first.Token, person)
	require.NoError(t, err)
	mustPublish(t, api, tenantA, second)

	// Disjoint targets publish side by side.
	mustPublish(t, api, tenantA, create(t, api, tenantA, "fourth", spec{group: "quay-east", value: "41"}))
}

func intentsQuota(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	for i := 0; i < intent.MaxIntentsPerTenant; i++ {
		create(t, api, tenantA, fmt.Sprintf("q-%d", i), spec{})
	}
	_, err := api.Create(ctx, CreateRequest{Token: "q-over", Name: "n", Spec: string(doc(spec{}))}, person)
	e := wantCode(t, err, CodeQuotaExceeded)
	require.Equal(t, QuotaIntents, e.Quota)
	// Another tenant has its own budget.
	create(t, api, tenantB, "q-0", spec{})
	// A retired intent no longer counts.
	_, err = api.Retire(ctx, "q-0", person)
	require.NoError(t, err)
	create(t, api, tenantA, "q-over", spec{})
}

func observedQuota(t *testing.T, st storage) {
	seam := newStoreSeam()
	api := st.api(seam)
	ctx := tenantCtx(tenantA)
	big := func(i int) spec { return spec{key: fmt.Sprintf("big-%d", i), maxDevices: intent.MaxDevicesPerIntent} }
	per := int64(intent.MaxDevicesPerIntent)
	full := int(int64(intent.MaxObservedDevicesPerTenant) / per)
	var published []*Intent
	for i := 0; i < min(full, intent.MaxIntentsPerTenant); i++ {
		published = append(published, mustPublish(t, api, tenantA, create(t, api, tenantA, fmt.Sprintf("big-%d", i), big(i))))
	}
	if full >= intent.MaxIntentsPerTenant {
		// The intent count binds first: MaxIntentsPerTenant intents at the per-intent ceiling
		// observe no more than the tenant's budget (at the launch ceiling, exactly it), so the
		// observed-devices quota cannot be exceeded through the API; TestObservedDevices checks
		// its arithmetic. What the API can reach is checked: a full tenant publishes, a republish
		// is not counted twice (it would be over the budget if it were, whenever the tenant is
		// exactly at it), and one intent more is refused by the intent count.
		re, err := api.ReplaceDraft(ctx, published[0].Token, string(doc(spec{key: "big-0", value: "50", maxDevices: per})),
			published[0].DraftDigest.String, person)
		require.NoError(t, err)
		mustPublish(t, api, tenantA, re)
		_, err = api.Create(ctx, CreateRequest{Token: "big-over", Name: "n", Spec: string(doc(big(full)))}, person)
		e := wantCode(t, err, CodeQuotaExceeded)
		require.Equal(t, QuotaIntents, e.Quota)
		return
	}
	over := create(t, api, tenantA, "big-over", big(full))
	_, err := publish(t, api, tenantA, over)
	e := wantCode(t, err, CodeQuotaExceeded)
	require.Equal(t, QuotaObservedDevices, e.Quota)
	require.Empty(t, versionsOf(t, api, tenantA, over.Token))

	// A republish does not count the intent twice.
	re, err := api.ReplaceDraft(ctx, published[0].Token, string(doc(spec{key: "big-0", value: "50", maxDevices: per})),
		published[0].DraftDigest.String, person)
	require.NoError(t, err)
	mustPublish(t, api, tenantA, re)

	// A SUSPENDED intent still counts; a RETIRED one does not.
	_, err = api.Suspend(ctx, published[1].Token, nil, person)
	require.NoError(t, err)
	_, err = publish(t, api, tenantA, over)
	wantCode(t, err, CodeQuotaExceeded)
	_, err = api.Retire(ctx, published[1].Token, person)
	require.NoError(t, err)
	mustPublish(t, api, tenantA, over)
}

func phaseBRefusesMoves(t *testing.T, st storage) {
	seam := newStoreSeam()
	api := st.api(seam)
	other := st.api(seam) // a second pod
	ctx := tenantCtx(tenantA)

	// The intent itself moved: its draft was edited between the phases.
	in := create(t, api, tenantA, "moved", spec{})
	api.betweenPhases = func() {
		_, err := other.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "99"})), in.DraftDigest.String, person)
		require.NoError(t, err)
	}
	_, err := publish(t, api, tenantA, in)
	wantCode(t, err, CodeConflict)
	require.Empty(t, versionsOf(t, api, tenantA, in.Token))

	// A candidate on the same subject moved: it was retired between the phases.
	api.betweenPhases = nil
	rival := mustPublish(t, api, tenantA, create(t, api, tenantA, "rival", spec{group: "g-rival", value: "40"}))
	late := create(t, api, tenantA, "late", spec{group: "g-late", value: "41"})
	api.betweenPhases = func() {
		_, err := other.Retire(ctx, rival.Token, person)
		require.NoError(t, err)
	}
	_, err = publish(t, api, tenantA, late)
	wantCode(t, err, CodeConflict)
	cur := reread(t, api, tenantA, late.Token)
	require.Equal(t, int64(0), cur.Epoch)
	require.Empty(t, versionsOf(t, api, tenantA, late.Token))

	// A candidate appeared on the same subject between the phases.
	api.betweenPhases = nil
	newcomer := create(t, api, tenantA, "newcomer", spec{group: "g-new", value: "42"})
	api.betweenPhases = func() {
		api.betweenPhases = nil
		_, err := other.Publish(ctx, newcomer.Token, newcomer.DraftDigest.String, person)
		require.NoError(t, err)
	}
	_, err = publish(t, api, tenantA, late)
	wantCode(t, err, CodeConflict)

	// With nothing moving, it publishes.
	mustPublish(t, api, tenantA, late)
}

func isolation(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "mine", spec{}))
	b := tenantCtx(tenantB)
	_, err := api.IntentByToken(b, in.Token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.Suspend(b, in.Token, nil, person)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.Publish(b, in.Token, in.DraftDigest.String, person)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.IntentVersions(b, in.Token, rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	found, err := api.Intents(b, nil, rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.NoError(t, err)
	require.Empty(t, found.Results)
	// And B's own intent of the same token is B's, not A's.
	theirs := create(t, api, tenantB, "mine", spec{})
	require.NotEqual(t, in.ID, theirs.ID)
	require.Equal(t, int64(1), reread(t, api, tenantA, "mine").Epoch)
}

func fenced(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "fenced", spec{}))
	require.NoError(t, st.raw(`INSERT INTO purged_tenants (token, epoch, planted_at) VALUES (?, ?, ?)`,
		tenantA, time.Now().UTC(), time.Now().UTC()))
	_, err := api.Create(ctx, CreateRequest{Token: "after", Name: "n", Spec: string(doc(spec{}))}, person)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	_, err = api.Suspend(ctx, in.Token, nil, person)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	_, err = api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "50"})), in.DraftDigest.String, person)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	_, err = api.Retire(ctx, in.Token, person)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	// The bystander tenant is untouched by A's fence.
	create(t, api, tenantB, "after", spec{})
}

func storedSpecInvalid(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	other := mustPublish(t, api, tenantA, create(t, api, tenantA, "old", spec{group: "g1", value: "40"}))
	// A spec an earlier build accepted and this one refuses: a ceiling over the platform limit.
	require.NoError(t, st.raw(`UPDATE intent_versions SET spec = REPLACE(spec, '"maxDevices":2000', '"maxDevices":100000000') WHERE intent_id = ?`,
		int64(other.ID)))
	_, err := publish(t, api, tenantA, create(t, api, tenantA, "new", spec{group: "g2", value: "41"}))
	e := wantCode(t, err, CodeStoredSpecInvalid)
	require.Equal(t, other.Token, e.OtherIntentToken)
}

// casUpdate is the last line behind the tenant lock: a write against a row whose epoch,
// lifecycle or draft digest is not the one read is refused CONFLICT and changes nothing. Under
// the lock no writer reaches it with a stale row, so this drives it directly.
func casRefusesAMovedRow(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "cas", spec{}))
	db := api.RDB.DB(tenantCtx(tenantA))
	for name, stale := range map[string]func(*Intent){
		"epoch":     func(i *Intent) { i.Epoch-- },
		"lifecycle": func(i *Intent) { i.Lifecycle = string(intent.LifecycleDraft) },
		"draft":     func(i *Intent) { i.DraftDigest.String = "sha256:other" },
	} {
		row := *in
		stale(&row)
		err := casUpdate(db, &row, map[string]any{"lifecycle": string(intent.LifecycleRetired)})
		wantCode(t, err, CodeConflict)
		require.Equal(t, string(intent.LifecycleShadow), reread(t, api, tenantA, in.Token).Lifecycle, name)
	}
	row := *in
	require.NoError(t, casUpdate(db, &row, map[string]any{"name": "renamed"}), "control: the row as read")
}
