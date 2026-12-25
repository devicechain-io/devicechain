// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/hex"
	"math"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
)

const ContextPublisherDecisionsKey = gqlcore.ContextKey("publisher-decisions")

// PublisherDecider is claimreadiness.PublisherDecisions.
type PublisherDecider interface {
	Blocked(ctx context.Context, after string) ([]claimreadiness.PublisherBlock, string, error)
	Decide(ctx context.Context, d cj.PublisherDecision, standing func(context.Context) error) (cj.DecidedPublisher, error)
}

// publisherDecisions refuses in every build that does not enforce claims.
func publisherDecisions(ctx context.Context) (PublisherDecider, error) {
	p, _ := ctx.Value(ContextPublisherDecisionsKey).(PublisherDecider)
	if p == nil {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "this build does not enforce claims, so no command-delivery process can be blocked or decided about")
	}
	return p, nil
}

type blockedPublisherPage struct {
	blocks []claimreadiness.PublisherBlock
	next   string
}

func (r *blockedPublisherPage) NextCursor() *string { return optional(r.next) }
func (r *blockedPublisherPage) Publishers() []*blockedPublisher {
	out := make([]*blockedPublisher, len(r.blocks))
	for i, b := range r.blocks {
		out[i] = &blockedPublisher{b}
	}
	return out
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func count(n int64) int32 { return int32(min(n, math.MaxInt32)) }

type blockedPublisher struct{ b claimreadiness.PublisherBlock }

func (r *blockedPublisher) BootId() string    { return r.b.BootID }
func (r *blockedPublisher) PodName() string   { return r.b.PodName }
func (r *blockedPublisher) PodUid() string    { return r.b.PodUID }
func (r *blockedPublisher) NodeName() string  { return r.b.NodeName }
func (r *blockedPublisher) Cause() string     { return r.b.Cause }
func (r *blockedPublisher) ScopeHash() string { return hex.EncodeToString(r.b.ScopeHash[:]) }
func (r *blockedPublisher) OpenSends() int32  { return count(r.b.Sends) }
func (r *blockedPublisher) Tenants() []*blockedPublisherTenant {
	out := make([]*blockedPublisherTenant, len(r.b.Scopes))
	for i, s := range r.b.Scopes {
		out[i] = &blockedPublisherTenant{s}
	}
	return out
}

type blockedPublisherTenant struct{ s cj.PublisherScope }

func (r *blockedPublisherTenant) Tenant() string { return r.s.Tenant }
func (r *blockedPublisherTenant) Incarnation() string {
	return strconv.FormatUint(uint64(r.s.Incarnation), 10)
}
func (r *blockedPublisherTenant) Sender() string   { return r.s.Workload }
func (r *blockedPublisherTenant) OpenSends() int32 { return count(r.s.Sends) }

func (*AdminResolver) BlockedCommandPublishers(ctx context.Context, args struct{ After *string }) (*blockedPublisherPage, error) {
	if _, err := controlOperator(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	p, err := publisherDecisions(ctx)
	if err != nil {
		return nil, err
	}
	var after string
	if args.After != nil {
		after = *args.After
	}
	blocks, next, err := p.Blocked(ctx, after)
	if err != nil {
		return nil, err
	}
	return &blockedPublisherPage{blocks, next}, nil
}

type publisherDecisionResult struct{ d cj.DecidedPublisher }

func (r *publisherDecisionResult) State() string   { return string(r.d.State) }
func (r *publisherDecisionResult) Tenant() *string { return optional(r.d.Tenant) }
func (r *publisherDecisionResult) Reason() *string { return optional(r.d.Refusal) }

func (r *AdminResolver) AssumeCommandPublisherSends(ctx context.Context, args struct {
	Request struct {
		DecisionId, BootId, PodUid, ScopeHash string
		PodOrNodeStoppedOrIsolated            bool
		Reason, Incident, EvidenceChecked     string
	}
}) (*publisherDecisionResult, error) {
	operator, err := controlOperator(ctx, auth.TenantWrite)
	if err != nil {
		return nil, err
	}
	p, err := publisherDecisions(ctx)
	if err != nil {
		return nil, err
	}
	in := args.Request
	d := cj.PublisherDecision{DecisionID: in.DecisionId, Boot: cj.ShadowBoot{BootID: in.BootId, PodUID: in.PodUid},
		StoppedOrIsolated: in.PodOrNodeStoppedOrIsolated, Actor: operator.Username,
		Reason: in.Reason, Incident: in.Incident, EvidenceChecked: in.EvidenceChecked}
	hash, err := hex.DecodeString(in.ScopeHash)
	if err != nil || len(hash) != len(d.ScopeHash) {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid scope hash")
	}
	copy(d.ScopeHash[:], hash)
	result, err := p.Decide(ctx, d, func(ctx context.Context) error {
		// The token can outlive a sign-out or a disabled account.
		standing, err := r.sso(ctx).IdentitySessionStanding(ctx, []identity.IdentitySession{{Principal: operator.Username, Sid: string(operator.SessionID)}})
		if err != nil {
			return err
		}
		if len(standing) != 1 || !standing[0].Qualifies {
			return auth.ErrForbidden
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &publisherDecisionResult{result}, nil
}
