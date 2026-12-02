// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// previewSeam is a fake of device-management's seam for the preview tests: each group answers
// the declarations planted for it (five LONG members when none are), a group in rejects is
// refused with that code, and two groups intersect when the pair is in overlaps. gate, when set,
// holds every digest call until it is closed, after announcing the call on entered.
type previewSeam struct {
	mu       sync.Mutex
	decls    map[string][]Declaration
	rejects  map[string]string
	overlaps map[[2]string]bool
	fail     error
	calls    int

	gate     chan struct{}
	entered  chan struct{}
	onDigest func(context.Context)
}

func newPreviewSeam() *previewSeam {
	return &previewSeam{decls: map[string][]Declaration{}, rejects: map[string]string{}, overlaps: map[[2]string]bool{}}
}

func (s *previewSeam) seen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *previewSeam) Digest(ctx context.Context, t Target, _ string) (DigestAnswer, error) {
	if s.onDigest != nil {
		s.onDigest(ctx)
	}
	s.mu.Lock()
	s.calls++
	gate, entered := s.gate, s.entered
	s.mu.Unlock()
	if gate != nil {
		entered <- struct{}{}
		<-gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return DigestAnswer{}, s.fail
	}
	if code, ok := s.rejects[t.GroupToken]; ok {
		return DigestAnswer{Rejected: true, Code: ptr(code), Reason: ptr("because"), ResolvedVersion: t.Version}, nil
	}
	decls, ok := s.decls[t.GroupToken]
	if !ok {
		decls = []Declaration{{DeclaredValueType: ptr(intent.ValueTypeLong), Count: 5}}
	}
	a := DigestAnswer{ResolvedVersion: t.Version, Digest: ptr("sha256:" + fmt.Sprintf("%064d", 0)), Declarations: decls}
	for _, d := range decls {
		a.MemberCount += d.Count
	}
	a.PresentCount = a.MemberCount / 2
	return a, nil
}

func (s *previewSeam) Intersect(_ context.Context, a, b Target) (IntersectAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.fail != nil {
		return IntersectAnswer{}, s.fail
	}
	return IntersectAnswer{Intersects: ptr(s.overlaps[[2]string{a.GroupToken, b.GroupToken}])}, nil
}

func preview(t *testing.T, api *Api, tenant string, s spec, token *string) (*Preview, error) {
	t.Helper()
	return api.Preview(tenantCtx(tenant), string(doc(s)), token)
}

func mustPreview(t *testing.T, api *Api, tenant string, s spec, token *string) *Preview {
	t.Helper()
	p, err := preview(t, api, tenant, s, token)
	require.NoError(t, err)
	return p
}

// counted is the declarations of an answer as type → count, with "" for the null type.
func counted(a *DigestAnswer) map[string]int64 {
	out := map[string]int64{}
	for _, d := range a.Declarations {
		key := ""
		if d.DeclaredValueType != nil {
			key = *d.DeclaredValueType
		}
		out[key] = d.Count
	}
	return out
}

// writeCounter counts every statement that can change a row, through the database's own
// callbacks: creates, updates, deletes and raw statements. Reads go through other callbacks.
// The callbacks stay registered: each test opens a database of its own.
func writeCounter(t *testing.T, db *gorm.DB) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	count := func(*gorm.DB) { n.Add(1) }
	name := "il6-preview:count-writes"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(name, count))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(name, count))
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register(name, count))
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register(name, count))
	return &n
}

// stored is every row of the tenant a preview could have touched, as comparable text.
func stored(t *testing.T, api *Api, tenant string) string {
	t.Helper()
	db := api.RDB.DB(tenantCtx(tenant))
	var intents []Intent
	require.NoError(t, db.Order("id").Find(&intents).Error)
	var versions []IntentVersion
	require.NoError(t, db.Order("id").Find(&versions).Error)
	var events []IntentEvent
	require.NoError(t, db.Order("id").Find(&events).Error)
	return fmt.Sprintf("%+v\n%+v\n%+v", intents, versions, events)
}

// A preview answers what device-management said about the target and decides as publish does,
// and it changes no row. The control at the end shows the write counter and the row comparison
// can both fail: a publish moves them.
func previews(t *testing.T, st storage) {
	seam := newPreviewSeam()
	api := st.api(seam)
	first := mustPublish(t, api, tenantA, create(t, api, tenantA, "first", spec{group: "quay-north", value: "40"}))
	draft := create(t, api, tenantA, "draft", spec{group: "quay-east", value: "41"})

	seam.decls["mixed"] = []Declaration{
		{DeclaredValueType: ptr(intent.ValueTypeString), Count: 2},
		{DeclaredValueType: nil, Count: 4},
		{DeclaredValueType: ptr(intent.ValueTypeLong), Count: 3},
	}
	seam.decls["empty"] = []Declaration{}
	seam.decls["undeclared"] = []Declaration{{DeclaredValueType: nil, Count: 6}}
	seam.decls["strings"] = []Declaration{{DeclaredValueType: ptr(intent.ValueTypeString), Count: 2}, {DeclaredValueType: nil, Count: 1}}
	seam.rejects["gone"] = TargetGroupVersionNotFound
	seam.overlaps[[2]string{"quay-south", "quay-north"}] = true
	seam.overlaps[[2]string{"quay-north", "quay-north"}] = true

	before := stored(t, api, tenantA)
	writes := writeCounter(t, api.RDB.Database)

	// Mixed declarations: every type is answered, and the members that do not declare the key
	// are counted under the null type.
	p := mustPreview(t, api, tenantA, spec{group: "mixed"}, nil)
	require.Equal(t, Eligible, p.Eligibility)
	require.Empty(t, p.Reason)
	require.NotNil(t, p.Observed)
	require.Equal(t, int64(9), p.Observed.MemberCount)
	require.Equal(t, int64(4), p.Observed.PresentCount)
	require.Equal(t, map[string]int64{intent.ValueTypeString: 2, intent.ValueTypeLong: 3, "": 4}, counted(p.Observed))

	// An empty target is eligible, as publish allows it, and is answered as zero members.
	p = mustPreview(t, api, tenantA, spec{group: "empty"}, nil)
	require.Equal(t, Eligible, p.Eligibility)
	require.NotNil(t, p.Observed)
	require.Zero(t, p.Observed.MemberCount)
	require.Empty(t, p.Observed.Declarations)

	// A rejected target is a verdict, with device-management's code and no counts.
	p = mustPreview(t, api, tenantA, spec{group: "gone"}, nil)
	require.Equal(t, CodeTargetRejected, p.Eligibility)
	require.Equal(t, TargetGroupVersionNotFound, p.TargetCode)
	require.NotEmpty(t, p.Reason)
	require.Nil(t, p.Observed, "a rejected target has no counts")

	// The declaration refusals are verdicts, and keep the counts they were decided from.
	p = mustPreview(t, api, tenantA, spec{group: "undeclared"}, nil)
	require.Equal(t, CodeKeyUndeclared, p.Eligibility)
	require.Equal(t, map[string]int64{"": 6}, counted(p.Observed))
	p = mustPreview(t, api, tenantA, spec{group: "strings"}, nil)
	require.Equal(t, CodeDeclaredTypeMismatch, p.Eligibility)
	require.Equal(t, map[string]int64{intent.ValueTypeString: 2, "": 1}, counted(p.Observed))
	p = mustPreview(t, api, tenantA, spec{group: "mixed", maxDevices: 8}, nil)
	require.Equal(t, CodeCeilingExceeded, p.Eligibility)
	require.Equal(t, int64(9), p.Observed.MemberCount)

	// Overlap with another live intent on the same key and class names it.
	p = mustPreview(t, api, tenantA, spec{group: "quay-south", value: "41"}, nil)
	require.Equal(t, CodeOverlappingIntent, p.Eligibility)
	require.Equal(t, first.Token, p.OtherIntentToken)
	require.NotNil(t, p.Observed)
	// Another class is another subject, and another tenant holds no such intent.
	require.Equal(t, Eligible, mustPreview(t, api, tenantA,
		spec{group: "quay-south", value: "41", class: string(intent.ClassOptimization)}, nil).Eligibility)
	require.Equal(t, Eligible, mustPreview(t, api, tenantB, spec{group: "quay-south", value: "41"}, nil).Eligibility)

	// A document that is a draft of an intent is not compared with that intent's own published
	// version; with no token it is.
	edit := spec{group: "quay-north", value: "55"}
	require.Equal(t, CodeOverlappingIntent, mustPreview(t, api, tenantA, edit, nil).Eligibility)
	require.Equal(t, Eligible, mustPreview(t, api, tenantA, edit, &first.Token).Eligibility)
	// Naming another intent does not hide the overlap, and a token the tenant does not hold is
	// NOT_FOUND, another tenant's included.
	require.Equal(t, CodeOverlappingIntent, mustPreview(t, api, tenantA, edit, &draft.Token).Eligibility)
	_, err := preview(t, api, tenantA, edit, ptr("no-such-intent"))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = preview(t, api, tenantB, edit, &first.Token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// What is not an answer about the target stays an error: a document that does not validate
	// (and device-management is not asked), and no usable answer.
	asked := seam.seen()
	_, err = api.Preview(tenantCtx(tenantA), `{"target":{}}`, nil)
	wantCode(t, err, CodeInvalidSpec)
	require.Equal(t, asked, seam.seen(), "an invalid document reached device-management")
	seam.fail = &SeamError{Code: SeamTimeout, Message: "slow"}
	_, err = preview(t, api, tenantA, spec{group: "mixed"}, nil)
	require.Equal(t, SeamTimeout, wantCode(t, err, CodeDependencyUnavailable).SeamCode)
	seam.fail = nil
	_, err = preview(t, st.api(nil), tenantA, spec{group: "mixed"}, nil)
	wantCode(t, err, CodeDependencyUnavailable)

	// 🔴 NOTHING WAS WRITTEN: no statement that can change a row ran, and every row is as it was.
	require.Zero(t, writes.Load(), "a preview ran a statement that can change a row")
	require.Equal(t, before, stored(t, api, tenantA))
	require.Equal(t, int64(0), reread(t, api, tenantA, draft.Token).Epoch)
	require.Empty(t, versionsOf(t, api, tenantA, draft.Token))

	// Control: the same two checks move for a publish.
	mustPublish(t, api, tenantA, draft)
	require.NotZero(t, writes.Load(), "control: the write counter did not see a publish")
	require.NotEqual(t, before, stored(t, api, tenantA), "control: the row comparison did not see a publish")
}

// One preview runs per tenant: a second is refused CONFLICT at once, while another tenant's
// preview and the same tenant's publish are not. The slot is freed when the preview ends,
// whatever it answered.
func TestOnePreviewRunsPerTenant(t *testing.T) {
	st := sqliteStorage(t)
	seam := newPreviewSeam()
	api := st.api(seam)
	in := create(t, api, tenantA, "publishable", spec{group: "quay-west"})

	gate, entered := make(chan struct{}), make(chan struct{}, 1)
	seam.mu.Lock()
	seam.gate, seam.entered = gate, entered
	seam.mu.Unlock()

	type result struct {
		p   *Preview
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, err := preview(t, api, tenantA, spec{group: "held"}, nil)
		done <- result{p, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first preview never reached device-management")
	}
	// The gate holds only the call that is already inside it.
	seam.mu.Lock()
	seam.gate, seam.entered = nil, nil
	seam.mu.Unlock()

	asked := seam.seen()
	_, err := preview(t, api, tenantA, spec{group: "second"}, nil)
	e := wantCode(t, err, CodeConflict)
	require.Contains(t, e.Message, "preview")
	require.Equal(t, asked, seam.seen(), "a refused preview reached device-management")

	// Another tenant has its own slot, and a publish in the same tenant is not a preview.
	require.Equal(t, Eligible, mustPreview(t, api, tenantB, spec{group: "second"}, nil).Eligibility)
	mustPublish(t, api, tenantA, in)

	close(gate)
	first := <-done
	require.NoError(t, first.err)
	require.Equal(t, Eligible, first.p.Eligibility)

	// The slot is free again, also after a preview that ended in an error.
	require.Equal(t, Eligible, mustPreview(t, api, tenantA, spec{group: "second"}, nil).Eligibility)
	_, err = api.Preview(tenantCtx(tenantA), `not json`, nil)
	wantCode(t, err, CodeInvalidSpec)
	seam.fail = &SeamError{Code: SeamTimeout, Message: "slow"}
	_, err = preview(t, api, tenantA, spec{group: "second"}, nil)
	wantCode(t, err, CodeDependencyUnavailable)
	seam.fail = nil
	require.Equal(t, Eligible, mustPreview(t, api, tenantA, spec{group: "second"}, nil).Eligibility)
}

func TestPreviewSetsItsOwnDeadline(t *testing.T) {
	seam := newPreviewSeam()
	api := sqliteStorage(t).api(seam)
	parent := tenantCtx(tenantA)
	_, bounded := parent.Deadline()
	require.False(t, bounded)

	start := time.Now()
	seam.onDigest = func(ctx context.Context) {
		deadline, ok := ctx.Deadline()
		require.True(t, ok, "Digest received a context without a deadline")
		require.False(t, deadline.Before(start.Add(PublishDeadline)), "preview shortened the deadline")
		require.LessOrEqual(t, time.Until(deadline), PublishDeadline, "preview exceeded its deadline budget")
	}
	p, err := api.Preview(parent, string(doc(spec{})), nil)
	require.NoError(t, err)
	require.Equal(t, Eligible, p.Eligibility)
	require.Equal(t, 1, seam.seen())
}

// A preview whose deadline passed answers nothing, whatever device-management said in time.
func TestAPreviewPastItsDeadlineIsNoAnswer(t *testing.T) {
	st := sqliteStorage(t)
	seam := newPreviewSeam()
	api := st.api(seam)
	ctx, cancel := context.WithCancel(tenantCtx(tenantA))
	gate, entered := make(chan struct{}), make(chan struct{}, 1)
	seam.gate, seam.entered = gate, entered
	done := make(chan error, 1)
	go func() {
		_, err := api.Preview(ctx, string(doc(spec{})), nil)
		done <- err
	}()
	<-entered
	cancel()
	close(gate)
	wantCode(t, <-done, CodeDependencyUnavailable)
}

func TestPreviewDiscardsStoredSpecVerdictAfterCancellation(t *testing.T) {
	st := sqliteStorage(t)
	api := st.api(newPreviewSeam())
	other := mustPublish(t, api, tenantA, create(t, api, tenantA, "old", spec{}))
	invalid := doc(spec{maxDevices: intent.MaxCompatibleDevicesPerIntent + 1})
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = ? WHERE intent_id = ?", string(invalid), other.ID))
	require.Equal(t, CodeStoredSpecInvalid, mustPreview(t, api, tenantA, spec{}, nil).Eligibility)

	// Cancel once the published specs have been read. The stored-spec verdict needs
	// no seam call, so only Preview's final check can discard it.
	ctx, cancel := context.WithCancel(tenantCtx(tenantA))
	defer cancel()
	queries := api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:after_query").Register("test:cancel-after-specs", func(db *gorm.DB) {
		if _, ok := db.Statement.Dest.(*[]IntentVersion); ok && db.Error == nil {
			cancel()
		}
	}))
	p, err := api.Preview(ctx, string(doc(spec{})), nil)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Nil(t, p)
	wantCode(t, err, CodeDependencyUnavailable)
}

// Every refusal code is either a verdict a preview serves or an error it returns, and the
// verdicts are exactly the answers about a target, its declarations and its overlap.
func TestEligibilityCodesAreTheTargetDeclarationAndOverlapRefusals(t *testing.T) {
	verdicts := []string{CodeTargetRejected, CodeCeilingExceeded, CodeKeyUndeclared, CodeDeclaredTypeMismatch,
		CodeOverlappingIntent, CodeCandidateTargetRejected, CodeStoredSpecInvalid}
	for _, c := range verdicts {
		require.True(t, eligibilityCode(c), c)
	}
	for _, c := range []string{CodeNotInState, CodeInvalidSpec, CodeConflict, CodeDependencyUnavailable, CodeQuotaExceeded, Eligible, ""} {
		require.False(t, eligibilityCode(c), c)
	}
}
