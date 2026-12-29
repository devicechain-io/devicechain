// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// CodeAgentNotPermitted refuses a mutation to an agent-origin or a service token: an intent is
// changed by a person acting under their own access token.
const CodeAgentNotPermitted = "AGENT_NOT_PERMITTED"

// The authorities each mutation needs (ADR-086 §6.1). Publish and rollback read device-management
// under the area's own device:read token and answer with what they learned, so the caller must
// hold device:read too (ruling R1): otherwise the publish would be a confused deputy. Suspend is
// allowed with alarm:write as well, because stopping needs less than starting.
var (
	writeAuthorities   = []auth.Authority{auth.IntentWrite}
	suspendAuthorities = []auth.Authority{auth.IntentWrite, auth.AlarmWrite}
	publishAlsoNeeds   = []auth.Authority{auth.DeviceRead}
)

// boundaryRule says whether a mutation needs the broker boundary held.
type boundaryRule int

const (
	// boundaryRequired: the mutation creates, changes, publishes or restarts what an intent would
	// do, so it is refused BOUNDARY_NOT_HELD while the broker boundary is not held.
	boundaryRequired boundaryRule = iota
	// stopsOnly: the mutation can only stop an intent (suspend, retire). It stays available while
	// the boundary is not held, because that is exactly when a person must be able to stop one.
	stopsOnly
	// readsOnly: the operation writes nothing and can lead no intent to act (previewIntent). It
	// passes the same caller guard as the mutations and is served whatever the boundary.
	readsOnly
)

// intentWriter is the guard every mutation, and previewIntent, passes, in this order, before it
// reads anything:
//  1. an unauthenticated request is refused;
//  2. a member limited to part of the tenant is refused;
//  3. an agent-origin token, a service token and ineligible outcome sessions are refused AGENT_NOT_PERMITTED;
//  4. at least one of anyOf, and every one of alsoRequired, is checked;
//  5. when rule is boundaryRequired, the broker boundary must be held, else BOUNDARY_NOT_HELD;
//  6. the tenant's lifecycle must be confirmed active (Lifecycle, fail-closed);
//  7. the plane must hold its intent resource, else DEPENDENCY_UNAVAILABLE.
//
// The boundary is read after the authorities, so a caller who may not make the change learns
// nothing about the instance's broker, and before the lifecycle, so a refused change costs
// user-management nothing.
//
// It returns the tenant and the person's sign-in name, which is what the intent records as its
// owner, publisher or the actor of a transition.
func (r *SchemaResolver) intentWriter(ctx context.Context, rule boundaryRule, anyOf []auth.Authority, alsoRequired ...auth.Authority) (*model.Api, string, error) {
	return r.writeCaller(ctx, rule, false, anyOf, alsoRequired...)
}

func (r *SchemaResolver) writeCaller(ctx context.Context, rule boundaryRule, outcome bool, anyOf []auth.Authority, alsoRequired ...auth.Authority) (*model.Api, string, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims == nil {
		return nil, "", auth.ErrUnauthenticated
	}
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return nil, "", auth.ErrScopeUnsupported
	}
	if auth.IsAgentOrigin(claims) || claims.TokenType == auth.TokenTypeService {
		return nil, "", &RefusalError{Code: CodeAgentNotPermitted,
			Msg: "intents are changed by a person acting under their own access token"}
	}
	if outcome {
		tenant, _ := core.TenantFromContext(ctx)
		// A superuser may retire an outcome, so they must be able to find it too.
		superuser := rule == stopsOnly || slices.Contains(anyOf, auth.IntentRead)
		if claims.TokenType != auth.TokenTypeAccess || claims.SessionID == "" || claims.Tenant != tenant ||
			claims.ActingAsSuperuser && !superuser {
			return nil, "", &RefusalError{Code: CodeAgentNotPermitted, Msg: "outcomes require a personal session"}
		}
	}
	if err := auth.AuthorizeAny(ctx, anyOf...); err != nil {
		return nil, "", err
	}
	for _, a := range alsoRequired {
		if err := auth.Authorize(ctx, a); err != nil {
			return nil, "", err
		}
	}
	if rule == boundaryRequired && !r.boundaryHeld() {
		return nil, "", &RefusalError{Code: CodeBoundaryNotHeld,
			Msg: "the automation area cannot show that the message broker refuses an anonymous client, so intents cannot be changed until it can; suspending or retiring an intent is still allowed"}
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, "", auth.ErrUnauthenticated
	}
	if err := r.Lifecycle.admit(ctx, tenant); err != nil {
		return nil, "", err
	}
	api, err := r.api()
	if err != nil {
		return nil, "", err
	}
	return api, claims.Username, nil
}

// intentReader is intentCaller for the intent reads, returning the resource.
func (r *SchemaResolver) intentReader(ctx context.Context) (*model.Api, error) {
	if _, err := r.intentCaller(ctx, auth.IntentRead); err != nil {
		return nil, err
	}
	return r.api()
}

func (r *SchemaResolver) api() (*model.Api, error) {
	if r.IntentStore == nil {
		return nil, &RefusalError{Code: CodeDependencyUnavailable, Msg: "the intent store is not available on this pod"}
	}
	return r.IntentStore, nil
}

// ---- queries ----

func (r *SchemaResolver) Intent(ctx context.Context, args struct{ Token string }) (*IntentResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.IntentByToken(ctx, args.Token))
}

func (r *SchemaResolver) Intents(ctx context.Context, args struct {
	Criteria struct {
		PageNumber int32
		PageSize   int32
		Lifecycle  *string
	}
}) (*IntentSearchResultsResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	c := args.Criteria
	found, err := api.Intents(ctx, c.Lifecycle, rdb.Pagination{PageNumber: c.PageNumber, PageSize: c.PageSize})
	if err != nil {
		return nil, err
	}
	return &IntentSearchResultsResolver{m: found, statuses: newStatusBatch(api, found.Results)}, nil
}

func (r *SchemaResolver) IntentVersions(ctx context.Context, args struct {
	Token    string
	Criteria struct {
		PageNumber int32
		PageSize   int32
	}
}) (*IntentVersionSearchResultsResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	found, err := api.IntentVersions(ctx, args.Token,
		rdb.Pagination{PageNumber: args.Criteria.PageNumber, PageSize: args.Criteria.PageSize})
	if err != nil {
		return nil, err
	}
	return &IntentVersionSearchResultsResolver{m: found}, nil
}

// PreviewIntent observes a spec's target and answers its eligibility. It is a read, and it is
// guarded as publish is (intent:write and device:read, a person only): the area asks
// device-management under its own credential and answers with what it learned, so a caller
// without device:read would otherwise read devices through it. The guard runs before the store is
// reached, so a refused caller costs device-management nothing.
func (r *SchemaResolver) PreviewIntent(ctx context.Context, args struct {
	Spec  string
	Token *string
}) (*IntentPreviewResolver, error) {
	api, _, err := r.intentWriter(ctx, readsOnly, writeAuthorities, publishAlsoNeeds...)
	if err != nil {
		return nil, err
	}
	p, err := api.Preview(ctx, args.Spec, args.Token)
	if err != nil {
		return nil, err
	}
	return &IntentPreviewResolver{m: p}, nil
}

// ---- mutations ----

// answer resolves the one intent an operation returns, with its status read from api on demand.
func answer(api *model.Api) func(*model.Intent, error) (*IntentResolver, error) {
	return func(in *model.Intent, err error) (*IntentResolver, error) {
		if err != nil {
			return nil, err
		}
		return &IntentResolver{m: in, statuses: newStatusBatch(api, []model.Intent{*in})}, nil
	}
}

func (r *SchemaResolver) CreateIntent(ctx context.Context, args struct {
	Request struct {
		Token       string
		Name        string
		Description *string
		Spec        string
	}
}) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, boundaryRequired, writeAuthorities)
	if err != nil {
		return nil, err
	}
	q := args.Request
	return answer(api)(api.Create(ctx, model.CreateRequest{Token: q.Token, Name: q.Name, Description: q.Description, Spec: q.Spec}, actor))
}

func (r *SchemaResolver) ReplaceIntentDraft(ctx context.Context, args struct {
	Token               string
	Spec                string
	ExpectedDraftDigest string
}) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, boundaryRequired, writeAuthorities)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.ReplaceDraft(ctx, args.Token, args.Spec, args.ExpectedDraftDigest, actor))
}

func (r *SchemaResolver) PublishIntent(ctx context.Context, args struct {
	Token       string
	DraftDigest string
}) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, boundaryRequired, writeAuthorities, publishAlsoNeeds...)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.Publish(ctx, args.Token, args.DraftDigest, actor))
}

func (r *SchemaResolver) RollbackIntent(ctx context.Context, args struct {
	Token   string
	Version int32
}) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, boundaryRequired, writeAuthorities, publishAlsoNeeds...)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.Rollback(ctx, args.Token, args.Version, actor))
}

func (r *SchemaResolver) SuspendIntent(ctx context.Context, args struct {
	Token string
	Note  *string
}) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, stopsOnly, suspendAuthorities)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.Suspend(ctx, args.Token, args.Note, actor))
}

func (r *SchemaResolver) ResumeIntent(ctx context.Context, args struct{ Token string }) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, boundaryRequired, writeAuthorities)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.Resume(ctx, args.Token, actor))
}

func (r *SchemaResolver) RetireIntent(ctx context.Context, args struct{ Token string }) (*IntentResolver, error) {
	api, actor, err := r.intentWriter(ctx, stopsOnly, writeAuthorities)
	if err != nil {
		return nil, err
	}
	return answer(api)(api.Retire(ctx, args.Token, actor))
}

// ---- object resolvers ----

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// int32Of refuses a stored number GraphQL's Int cannot carry, rather than answering a truncated one.
func int32Of(what string, n int64) (int32, error) {
	if n < math.MinInt32 || n > math.MaxInt32 {
		return 0, fmt.Errorf("automation: %s = %d does not fit a GraphQL Int", what, n)
	}
	return int32(n), nil
}

// IntentResolver resolves Intent.
type IntentResolver struct {
	m *model.Intent
	// statuses reads the status of every intent resolved together, once, and only when asked.
	statuses *statusBatch
}

func (r *IntentResolver) Token() string { return r.m.Token }
func (r *IntentResolver) Name() string  { return r.m.Name }
func (r *IntentResolver) Description() *string {
	if !r.m.Description.Valid {
		return nil
	}
	return &r.m.Description.String
}
func (r *IntentResolver) Owner() string     { return r.m.Owner }
func (r *IntentResolver) Lifecycle() string { return r.m.Lifecycle }
func (r *IntentResolver) Epoch() (int32, error) {
	return int32Of("intent epoch", r.m.Epoch)
}
func (r *IntentResolver) DraftSpec() *string {
	if !r.m.DraftSpec.Valid {
		return nil
	}
	return &r.m.DraftSpec.String
}
func (r *IntentResolver) DraftDigest() *string {
	if !r.m.DraftDigest.Valid {
		return nil
	}
	return &r.m.DraftDigest.String
}
func (r *IntentResolver) PublishedVersion() *int32 {
	if !r.m.PublishedVersion.Valid {
		return nil
	}
	v := r.m.PublishedVersion.Int32
	return &v
}
func (r *IntentResolver) ShadowSince() *string {
	if !r.m.ShadowSince.Valid {
		return nil
	}
	s := rfc3339(r.m.ShadowSince.Time)
	return &s
}
func (r *IntentResolver) SuspendCode() *string {
	if r.m.SuspendCode == "" {
		return nil
	}
	return &r.m.SuspendCode
}
func (r *IntentResolver) CreatedAt() string { return rfc3339(r.m.CreatedAt) }
func (r *IntentResolver) UpdatedAt() string { return rfc3339(r.m.UpdatedAt) }
func (r *IntentResolver) StateChangedBy() *string {
	if !r.m.StateChangedBy.Valid {
		return nil
	}
	return &r.m.StateChangedBy.String
}
func (r *IntentResolver) StateChangedAt() *string {
	if !r.m.StateChangedAt.Valid {
		return nil
	}
	s := rfc3339(r.m.StateChangedAt.Time)
	return &s
}

// IntentVersionResolver resolves IntentVersion.
type IntentVersionResolver struct{ m *model.IntentVersion }

func (r *IntentVersionResolver) Version() int32        { return r.m.Version }
func (r *IntentVersionResolver) Spec() string          { return r.m.Spec }
func (r *IntentVersionResolver) SpecDigest() string    { return r.m.SpecDigest }
func (r *IntentVersionResolver) CompilerBuild() string { return r.m.CompilerBuild }
func (r *IntentVersionResolver) PublishedBy() string   { return r.m.PublishedBy }
func (r *IntentVersionResolver) CreatedAt() string     { return rfc3339(r.m.CreatedAt) }

// SearchResultsPaginationResolver resolves SearchResultsPagination.
type SearchResultsPaginationResolver struct{ m rdb.SearchResultsPagination }

func (r *SearchResultsPaginationResolver) PageStart() *int32    { v := r.m.PageStart; return &v }
func (r *SearchResultsPaginationResolver) PageEnd() *int32      { v := r.m.PageEnd; return &v }
func (r *SearchResultsPaginationResolver) TotalRecords() *int32 { v := r.m.TotalRecords; return &v }

// IntentSearchResultsResolver resolves IntentSearchResults.
type IntentSearchResultsResolver struct {
	m        *model.IntentSearchResults
	statuses *statusBatch
}

func (r *IntentSearchResultsResolver) Results() []*IntentResolver {
	out := make([]*IntentResolver, len(r.m.Results))
	for i := range r.m.Results {
		out[i] = &IntentResolver{m: &r.m.Results[i], statuses: r.statuses}
	}
	return out
}
func (r *IntentSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{m: r.m.Pagination}
}

// IntentVersionSearchResultsResolver resolves IntentVersionSearchResults.
type IntentVersionSearchResultsResolver struct {
	m *model.IntentVersionSearchResults
}

func (r *IntentVersionSearchResultsResolver) Results() []*IntentVersionResolver {
	out := make([]*IntentVersionResolver, len(r.m.Results))
	for i := range r.m.Results {
		out[i] = &IntentVersionResolver{m: &r.m.Results[i]}
	}
	return out
}
func (r *IntentVersionSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{m: r.m.Pagination}
}

// IntentPreviewResolver resolves IntentPreview.
type IntentPreviewResolver struct{ m *model.Preview }

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (r *IntentPreviewResolver) Eligibility() string       { return r.m.Eligibility }
func (r *IntentPreviewResolver) Reason() *string           { return optional(r.m.Reason) }
func (r *IntentPreviewResolver) TargetCode() *string       { return optional(r.m.TargetCode) }
func (r *IntentPreviewResolver) OtherIntentToken() *string { return optional(r.m.OtherIntentToken) }

// observed answers one count of the observed target, or null when the target was not observed:
// a count is never served as zero for a target nothing was learned about.
func (r *IntentPreviewResolver) observed(what string, pick func(*model.DigestAnswer) int64) (*int32, error) {
	if r.m.Observed == nil {
		return nil, nil
	}
	n, err := int32Of(what, pick(r.m.Observed))
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (r *IntentPreviewResolver) MemberCount() (*int32, error) {
	return r.observed("preview member count", func(a *model.DigestAnswer) int64 { return a.MemberCount })
}
func (r *IntentPreviewResolver) PresentCount() (*int32, error) {
	return r.observed("preview present count", func(a *model.DigestAnswer) int64 { return a.PresentCount })
}
func (r *IntentPreviewResolver) OversizeCount() (*int32, error) {
	return r.observed("preview oversize count", func(a *model.DigestAnswer) int64 { return a.OversizeCount })
}

// Declarations is one row per declared value type, by type, and last the row whose type is null:
// the members that do not declare the key. Every row device-management answered is served.
func (r *IntentPreviewResolver) Declarations() (*[]*IntentPreviewDeclarationResolver, error) {
	if r.m.Observed == nil {
		return nil, nil
	}
	out := make([]*IntentPreviewDeclarationResolver, 0, len(r.m.Observed.Declarations))
	for _, d := range r.m.Observed.Declarations {
		n, err := int32Of("preview declaration count", d.Count)
		if err != nil {
			return nil, err
		}
		out = append(out, &IntentPreviewDeclarationResolver{declaredValueType: d.DeclaredValueType, count: n})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].declaredValueType, out[j].declaredValueType
		if a == nil || b == nil {
			return a != nil && b == nil
		}
		return *a < *b
	})
	return &out, nil
}

// IntentPreviewDeclarationResolver resolves IntentPreviewDeclaration.
type IntentPreviewDeclarationResolver struct {
	declaredValueType *string
	count             int32
}

func (r *IntentPreviewDeclarationResolver) DeclaredValueType() *string { return r.declaredValueType }
func (r *IntentPreviewDeclarationResolver) Count() int32               { return r.count }

func (r *SchemaResolver) outcomeCaller(ctx context.Context, rule boundaryRule, required auth.Authority) (*model.Api, string, error) {
	also := publishAlsoNeeds
	if rule == stopsOnly {
		also = nil
	}
	return r.writeCaller(ctx, rule, true, []auth.Authority{required}, also...)
}

type OutcomeCheckResolver struct{ x model.OutcomeCheck }

func (r *OutcomeCheckResolver) CanonicalSpec() string  { return r.x.CanonicalSpec }
func (r *OutcomeCheckResolver) SpecDigest() string     { return r.x.SpecDigest }
func (r *OutcomeCheckResolver) NextVersion() int32     { return r.x.NextVersion }
func (r *OutcomeCheckResolver) TargetDigest() string   { return r.x.TargetDigest }
func (r *OutcomeCheckResolver) ProfileVersion() string { return r.x.Profile.ProfileVersion }
func (r *OutcomeCheckResolver) TrialAllowed() bool     { return r.x.TrialAllowed }
func (r *OutcomeCheckResolver) ActingAvailable() bool  { return r.x.ActingAvailable }
func (r *OutcomeCheckResolver) Reasons() []string      { return r.x.Reasons }

func (r *SchemaResolver) CheckOutcomeIntent(ctx context.Context, args struct{ Token, Spec string }) (*OutcomeCheckResolver, error) {
	api, _, err := r.outcomeCaller(ctx, readsOnly, auth.IntentWrite)
	if err != nil {
		return nil, err
	}
	x, err := api.CheckOutcome(ctx, args.Token, args.Spec)
	return &OutcomeCheckResolver{x}, err
}

func (r *SchemaResolver) PublishOutcomeIntent(ctx context.Context, args struct {
	Token, Spec, TargetDigest string
	ExpectedVersion           int32
}) (*IntentVersionResolver, error) {
	api, actor, err := r.outcomeCaller(ctx, boundaryRequired, auth.IntentWrite)
	if err != nil {
		return nil, err
	}
	v, err := api.PublishOutcome(ctx, args.Token, args.Spec, args.ExpectedVersion, args.TargetDigest, actor)
	if err != nil {
		return nil, err
	}
	return &IntentVersionResolver{&model.IntentVersion{Version: v.Version, Spec: v.Spec, SpecDigest: v.SpecDigest,
		CompilerBuild: v.CompilerBuild, PublishedBy: v.PublishedBy, CreatedAt: v.PublishedAt}}, nil
}

func (r *SchemaResolver) RetireOutcomeIntent(ctx context.Context, args struct {
	Token   string
	Version int32
}) (bool, error) {
	api, _, err := r.outcomeCaller(ctx, stopsOnly, auth.IntentWrite)
	if err == nil {
		err = api.RetireOutcome(ctx, args.Token, args.Version)
	}
	return err == nil, err
}
