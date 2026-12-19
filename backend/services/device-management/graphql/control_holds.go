// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// The served control hold (Preview): place, renew, release and read. Every resolver here wraps
// the claim store and adds nothing to it: the bounds, the person-only rule, the scope kinds and
// the lock order are the store's, and a request is handed to it under the CALLER's own context,
// so the tenant predicate and the scope callback decide what a member with limited access may
// read or change.

// authorizeControlHold is the one gate of every control-hold resolver: control:hold, admitting a
// member with limited access (the claim's scope rule then confines it to its own part of the
// tenant).
func authorizeControlHold(ctx context.Context) error {
	_, err := auth.AuthorizeScoped(ctx, auth.ControlHold)
	return err
}

// ControlScopeInput names what a hold is placed on.
type ControlScopeInput struct {
	Kind    string
	Token   string
	Version *int32
}

func (in ControlScopeInput) scope() model.ControlScope {
	scope := model.ControlScope{Kind: model.ControlScopeKind(in.Kind), Token: in.Token}
	if in.Version != nil {
		scope.Version = *in.Version
	}
	return scope
}

// ControlPointInput is one point pattern of a hold.
type ControlPointInput struct {
	Kind string
	Key  *string
}

// ControlHoldPlaceInput is the placeControlHold request.
type ControlHoldPlaceInput struct {
	RequestId *string
	Scope     ControlScopeInput
	Points    []ControlPointInput
	Reason    string
	ExpiresAt string
}

// ControlClaimSearchInput is the controlClaims criteria.
type ControlClaimSearchInput struct {
	PageNumber int32
	PageSize   int32
	Scope      *ControlScopeInput
	LiveOnly   *bool
}

// controlHoldExpiry parses a requested expiry. A value that is no timestamp is the same
// refusal the store gives an expiry it cannot place.
func controlHoldExpiry(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: expiresAt %q is not an RFC 3339 timestamp", model.ErrInvalidControlHold, value)
	}
	return parsed, nil
}

// ---------------
// Claim resolver
// ---------------

// ControlClaimResolver serves one stored claim. deviceTokens maps a device row id to its
// token for the DEVICE-scoped claims it was built with, read under the caller's context.
type ControlClaimResolver struct {
	enforced     func() (bool, error)
	M            model.ControlClaim
	deviceTokens map[uint]string
	scopeStates  *controlScopeStates
}

func (r *ControlClaimResolver) Token() string      { return r.M.Token }
func (r *ControlClaimResolver) Purpose() string    { return r.M.Purpose }
func (r *ControlClaimResolver) Class() string      { return r.M.Class }
func (r *ControlClaimResolver) HolderKind() string { return r.M.HolderKind }
func (r *ControlClaimResolver) Holder() string     { return r.M.HolderRef }
func (r *ControlClaimResolver) Reason() string     { return r.M.Reason }
func (r *ControlClaimResolver) CreatedBy() string  { return r.M.CreatedBy }

func (r *ControlClaimResolver) Enforced() (bool, error) { return r.enforced() }

func (r *ControlClaimResolver) Scope() *ControlClaimScopeResolver {
	return &ControlClaimScopeResolver{claim: r.M, deviceTokens: r.deviceTokens}
}

func (r *ControlClaimResolver) Points() ([]*ControlPointResolver, error) {
	points, err := r.M.PointPatterns()
	if err != nil {
		return nil, err
	}
	out := make([]*ControlPointResolver, 0, len(points))
	for _, p := range points {
		out = append(out, &ControlPointResolver{p: p})
	}
	return out, nil
}

func controlTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func (r *ControlClaimResolver) AcquiredAt() string   { return controlTime(r.M.AcquiredAt) }
func (r *ControlClaimResolver) ExpiresAt() string    { return controlTime(r.M.LeaseUntil) }
func (r *ControlClaimResolver) LatestExpiry() string { return controlTime(r.M.MaxUntil) }

// AcquiredGeneration is served as a decimal string: the generation is a 64-bit counter and a
// GraphQL Int would lose it.
func (r *ControlClaimResolver) AcquiredGeneration() string {
	return strconv.FormatInt(r.M.AcquiredGeneration, 10)
}

func (r *ControlClaimResolver) ReleasedAt() *string {
	if !r.M.ReleasedAt.Valid {
		return nil
	}
	at := controlTime(r.M.ReleasedAt.Time)
	return &at
}

func controlNullString(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func (r *ControlClaimResolver) ReleasedBy() *string    { return controlNullString(r.M.ReleasedBy) }
func (r *ControlClaimResolver) ReleaseReason() *string { return controlNullString(r.M.ReleaseReason) }

func (r *ControlClaimResolver) ReleasedGeneration() *string {
	if !r.M.ReleasedGeneration.Valid {
		return nil
	}
	g := strconv.FormatInt(r.M.ReleasedGeneration.Int64, 10)
	return &g
}

// ControlClaimScopeResolver serves what a claim is placed on.
type ControlClaimScopeResolver struct {
	claim        model.ControlClaim
	deviceTokens map[uint]string
}

func (r *ControlClaimScopeResolver) Kind() string { return r.claim.ScopeKind }

// DeviceToken is the held device's token. Null for a claim on anything else, and for a device
// that no longer exists or that the caller cannot see.
func (r *ControlClaimScopeResolver) DeviceToken() *string {
	id, ok := controlClaimDeviceID(r.claim)
	if !ok {
		return nil
	}
	token, found := r.deviceTokens[id]
	if !found {
		return nil
	}
	return &token
}

// groupVersion splits a GROUP_VERSION scope reference, "<group token>@<version>".
func (r *ControlClaimScopeResolver) groupVersion() (string, int32, bool) {
	if r.claim.ScopeKind != string(model.ControlScopeGroupVersion) {
		return "", 0, false
	}
	i := strings.LastIndex(r.claim.ScopeRef, "@")
	if i <= 0 {
		return "", 0, false
	}
	version, err := strconv.ParseInt(r.claim.ScopeRef[i+1:], 10, 32)
	if err != nil {
		return "", 0, false
	}
	return r.claim.ScopeRef[:i], int32(version), true
}

func (r *ControlClaimScopeResolver) GroupToken() *string {
	token, _, ok := r.groupVersion()
	if !ok {
		return nil
	}
	return &token
}

func (r *ControlClaimScopeResolver) GroupVersion() *int32 {
	_, version, ok := r.groupVersion()
	if !ok {
		return nil
	}
	return &version
}

// ControlPointResolver serves one point pattern.
type ControlPointResolver struct{ p control.Point }

func (r *ControlPointResolver) Kind() string { return string(r.p.Kind) }

func (r *ControlPointResolver) Key() *string {
	if r.p.Kind != control.PointKey {
		return nil
	}
	return &r.p.Name
}

// controlClaimDeviceID reads the device row id a DEVICE-scoped claim is stored against.
func controlClaimDeviceID(claim model.ControlClaim) (uint, bool) {
	if claim.ScopeKind != string(model.ControlScopeDevice) {
		return 0, false
	}
	id, err := strconv.ParseUint(claim.ScopeRef, 10, strconv.IntSize)
	if err != nil {
		return 0, false
	}
	return uint(id), true
}

// controlClaimResolvers builds the resolvers for a set of claims, reading the tokens of the
// devices they name in ONE statement, under the caller's context: a member with limited access
// is told the token of a held device only while it can still see that device.
func (r *SchemaResolver) controlClaimResolvers(ctx context.Context, claims []model.ControlClaim) ([]*ControlClaimResolver, error) {
	var ids []uint
	seen := map[uint]bool{}
	for _, claim := range claims {
		if id, ok := controlClaimDeviceID(claim); ok && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	tokens := map[uint]string{}
	if len(ids) > 0 {
		devices, err := r.GetApi(ctx).DevicesById(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, d := range devices {
			tokens[d.ID] = d.Token
		}
	}
	api := r.GetApi(ctx)
	states := &controlScopeStates{load: func() (map[string]model.ControlScopeState, error) {
		return api.ControlClaimScopeStates(ctx, claims)
	}}
	enforced := sync.OnceValues(func() (bool, error) { return api.ControlEnforced(ctx) })
	out := make([]*ControlClaimResolver, 0, len(claims))
	for _, claim := range claims {
		out = append(out, &ControlClaimResolver{M: claim, enforced: enforced, deviceTokens: tokens, scopeStates: states})
	}
	return out, nil
}

func (r *SchemaResolver) controlClaimResolver(ctx context.Context, claim *model.ControlClaim) (*ControlClaimResolver, error) {
	resolvers, err := r.controlClaimResolvers(ctx, []model.ControlClaim{*claim})
	if err != nil {
		return nil, err
	}
	return resolvers[0], nil
}

// ControlClaimSearchResultsResolver serves one page of claims.
type ControlClaimSearchResultsResolver struct {
	results    []*ControlClaimResolver
	pagination rdb.SearchResultsPagination
	S          *SchemaResolver
	C          context.Context
}

func (r *ControlClaimSearchResultsResolver) Results() []*ControlClaimResolver { return r.results }

func (r *ControlClaimSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.pagination, S: r.S, C: r.C}
}

// ---------
// Queries
// ---------

// ControlClaim reads one claim by token, live or not. A token that names no claim the caller
// can see answers null, the same for a claim outside its scope as for one that does not exist.
func (r *SchemaResolver) ControlClaim(ctx context.Context, args struct{ Token string }) (*ControlClaimResolver, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return nil, err
	}
	claim, err := r.GetApi(ctx).ControlClaimByToken(ctx, args.Token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.controlClaimResolver(ctx, claim)
}

// ControlClaims lists claims, newest acquisition first.
func (r *SchemaResolver) ControlClaims(ctx context.Context, args struct {
	Criteria ControlClaimSearchInput
}) (*ControlClaimSearchResultsResolver, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return nil, err
	}
	criteria := model.ControlClaimSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: args.Criteria.PageNumber, PageSize: args.Criteria.PageSize},
		LiveOnly:   args.Criteria.LiveOnly != nil && *args.Criteria.LiveOnly,
	}
	if args.Criteria.Scope != nil {
		scope := args.Criteria.Scope.scope()
		criteria.Scope = &scope
	}
	found, err := r.GetApi(ctx).ControlClaims(ctx, criteria)
	if err != nil {
		return nil, err
	}
	results, err := r.controlClaimResolvers(ctx, found.Results)
	if err != nil {
		return nil, err
	}
	return &ControlClaimSearchResultsResolver{results: results, pagination: found.Pagination, S: r, C: ctx}, nil
}

// -----------
// PendingControlHoldResolver exposes only fields already filtered by the store.
type PendingControlHoldResolver struct{ status *model.PendingControlHold }

func (r *PendingControlHoldResolver) Reference() *string   { return r.status.Reference }
func (r *PendingControlHoldResolver) NextAction() *string  { return r.status.NextAction }
func (r *PendingControlHoldResolver) AgeSeconds() *float64 { return r.status.AgeSeconds }
func (r *PendingControlHoldResolver) BlockerCount() *int32 {
	if r.status.BlockerCount == nil {
		return nil
	}
	count := int32(min(*r.status.BlockerCount, 1<<31-1))
	return &count
}
func (r *SchemaResolver) PendingControlHold(ctx context.Context) (*PendingControlHoldResolver, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return nil, err
	}
	status, err := r.GetApi(ctx).PendingControlHold(ctx)
	if err != nil || status == nil {
		return nil, err
	}
	return &PendingControlHoldResolver{status}, nil
}

// Mutations
// -----------

// PlaceControlHold places a hold held by the caller. The store decides everything else.
func (r *SchemaResolver) PlaceControlHold(ctx context.Context, args struct {
	Request ControlHoldPlaceInput
}) (*ControlClaimResolver, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return nil, err
	}
	expiresAt, err := controlHoldExpiry(args.Request.ExpiresAt)
	if err != nil {
		return nil, err
	}
	points := make([]control.Point, 0, len(args.Request.Points))
	for _, p := range args.Request.Points {
		point := control.Point{Kind: control.PointPattern(p.Kind)}
		if p.Key != nil {
			point.Name = *p.Key
		}
		points = append(points, point)
	}
	var id string
	if args.Request.RequestId != nil {
		id = *args.Request.RequestId
		if id == "" {
			return nil, model.ErrInvalidControlHold
		}
	}
	claim, err := r.GetApi(ctx).PlaceControlHold(ctx, &model.ControlHoldPlaceRequest{
		RequestID: id, Scope: args.Request.Scope.scope(), Points: points, Reason: args.Request.Reason, ExpiresAt: expiresAt,
	})
	if err != nil {
		return nil, err
	}
	return r.controlClaimResolver(ctx, claim)
}

func (r *SchemaResolver) CancelPendingControlHold(ctx context.Context, args struct{ Reference string }) (bool, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return false, err
	}
	err := r.GetApi(ctx).CancelPendingControlHold(ctx, args.Reference)
	return err == nil, err
}

// RenewControlHold moves a live hold's expiry.
func (r *SchemaResolver) RenewControlHold(ctx context.Context, args struct {
	Token     string
	ExpiresAt string
}) (*ControlClaimResolver, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return nil, err
	}
	expiresAt, err := controlHoldExpiry(args.ExpiresAt)
	if err != nil {
		return nil, err
	}
	claim, err := r.GetApi(ctx).RenewControlHold(ctx, args.Token, expiresAt)
	if err != nil {
		return nil, err
	}
	return r.controlClaimResolver(ctx, claim)
}

// ReleaseControlHold ends a hold now. Whoever can see the hold and holds control:hold may
// release it; who placed it does not matter.
func (r *SchemaResolver) ReleaseControlHold(ctx context.Context, args struct{ Token string }) (*ControlClaimResolver, error) {
	if err := authorizeControlHold(ctx); err != nil {
		return nil, err
	}
	claim, err := r.GetApi(ctx).ReleaseControlHold(ctx, args.Token)
	if err != nil {
		return nil, err
	}
	return r.controlClaimResolver(ctx, claim)
}
