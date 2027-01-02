// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-device-management/alarmowners"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"gorm.io/gorm"
)

type ownerTarget struct {
	Self, Release *bool
	Member        *string
}

func (r *SchemaResolver) SetAlarmOwner(ctx context.Context, args struct {
	Token, CycleID, ExpectedRevision string
	Target                           ownerTarget
}) (*AlarmResolver, error) {
	if err := auth.Authorize(ctx, auth.AlarmWrite); err != nil {
		return nil, err
	}
	s, err := r.ownerSession(ctx)
	if err != nil {
		return nil, err
	}
	if !s.CanWrite {
		return nil, auth.ErrForbidden
	}
	api := r.GetApi(ctx)
	rows, err := api.AlarmsByToken(ctx, []string{args.Token})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	req := model.AlarmAssignmentRequest{Token: args.Token, CycleID: args.CycleID}
	req.ExpectedRevision, err = strconv.ParseInt(args.ExpectedRevision, 10, 64)
	if err != nil || req.ExpectedRevision < 0 {
		return nil, errors.New("invalid assignment revision")
	}
	req.ActorMembershipID, err = alarmowners.MembershipID(ctx, s.Reference)
	if err != nil {
		return nil, err
	}
	t := args.Target
	switch {
	case t.Self != nil && *t.Self && t.Member == nil && t.Release == nil:
		req.TargetMembershipID = &req.ActorMembershipID
		req.RequireNonPosition = !s.LocationRead
	case t.Member != nil && t.Self == nil && t.Release == nil:
		if !s.CanReadMembers {
			return nil, auth.ErrForbidden
		}
		member, err := r.AlarmOwners.Target(ctx, *t.Member)
		if err != nil {
			return nil, err
		}
		id, err := alarmowners.MembershipID(ctx, member.Reference)
		if err != nil {
			return nil, err
		}
		req.TargetMembershipID = &id
		req.RequireNonPosition = !member.LocationRead
	case t.Release != nil && *t.Release && t.Self == nil && t.Member == nil:
		// A release has no recipient.
	default:
		return nil, errors.New("choose one assignment target")
	}
	if _, err := api.SetAlarmAssignment(ctx, req); err != nil {
		return nil, err
	}
	return &AlarmResolver{M: *rows[0], S: r, C: ctx}, nil
}

type assignmentHistory struct {
	page  *model.AlarmAssignmentHistoryPage
	ctx   context.Context
	names map[string]*string // nil unless the caller may read membership references
}

func (p *assignmentHistory) EndCursor() *string { return p.page.EndCursor }
func (p *assignmentHistory) HasMore() bool      { return p.page.HasMore }
func (p *assignmentHistory) Results() []assignmentChange {
	out := make([]assignmentChange, len(p.page.Results))
	for i, row := range p.page.Results {
		out[i] = assignmentChange{p, row}
	}
	return out
}

type assignmentChange struct {
	p *assignmentHistory
	m model.AlarmAssignmentChange
}

func (p *assignmentHistory) ref(id *int64) *string {
	if id == nil || p.names == nil {
		return nil
	}
	return new(ownerReference(p.ctx, *id))
}

func (p *assignmentHistory) name(ref *string) *string {
	if ref == nil {
		return nil
	}
	return p.names[*ref]
}

func (r assignmentChange) CycleID() string        { return r.m.CycleID }
func (r assignmentChange) Revision() string       { return strconv.FormatInt(r.m.Revision, 10) }
func (r assignmentChange) ChangedAt() string      { return *util.FormatTime(r.m.ChangedAt) }
func (r assignmentChange) Actor() *string         { return r.p.ref(&r.m.ActorMembershipID) }
func (r assignmentChange) PreviousOwner() *string { return r.p.ref(r.m.PreviousMembershipID) }
func (r assignmentChange) NewOwner() *string      { return r.p.ref(r.m.NewMembershipID) }
func (r assignmentChange) ActorName() *string     { return r.p.name(r.Actor()) }
func (r assignmentChange) PreviousOwnerName() *string {
	return r.p.name(r.PreviousOwner())
}
func (r assignmentChange) NewOwnerName() *string {
	return r.p.name(r.NewOwner())
}

func (r *SchemaResolver) AlarmAssignmentHistory(ctx context.Context, args struct {
	Token string
	After *string
	First *int32
}) (*assignmentHistory, error) {
	s, err := r.ownerSession(ctx)
	if err != nil {
		return nil, err
	}
	var first int32
	var after string
	if args.First != nil {
		first = *args.First
	}
	if args.After != nil {
		after = *args.After
	}
	page, err := r.GetApi(ctx).AlarmAssignmentHistory(ctx, args.Token, after, first)
	if err != nil {
		return nil, err
	}
	h := &assignmentHistory{page: page, ctx: ctx}
	if s.CanReadMembers {
		h.names = make(map[string]*string)
		var refs []string
		for _, c := range h.Results() {
			for _, ref := range []*string{c.Actor(), c.PreviousOwner(), c.NewOwner()} {
				if ref != nil {
					refs = append(refs, *ref)
				}
			}
		}
		members, _ := r.AlarmOwners.Members(ctx, uniqueOwnerReferences(refs))
		for _, m := range members {
			if m.Available {
				h.names[m.Reference] = &m.DisplayName
			}
		}
	}
	return h, nil
}
