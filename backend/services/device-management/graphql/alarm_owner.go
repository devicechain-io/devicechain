// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-device-management/alarmowners"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

type alarmSearchInput struct {
	model.AlarmSearchCriteria
	Owner *ownerCondition
}

type alarmCountInput struct {
	model.AlarmCountCriteria
	Owner *ownerCondition
}

type ownerCondition struct {
	Mine, Nobody *bool
	Member       *string
}

func (r *SchemaResolver) ownerSession(ctx context.Context) (alarmowners.Session, error) {
	if err := auth.Authorize(ctx, auth.AlarmRead); err != nil {
		return alarmowners.Session{}, err
	}
	if r.AlarmOwners == nil {
		return alarmowners.Session{}, model.ErrFeatureOff
	}
	return r.AlarmOwners.Session(ctx)
}

func (r *SchemaResolver) resolveOwner(ctx context.Context, in *ownerCondition, dst **model.AlarmOwnerFilter) error {
	if in == nil {
		return nil
	}
	s, err := r.ownerSession(ctx)
	if err != nil {
		return err
	}
	f := &model.AlarmOwnerFilter{}
	switch {
	case in.Mine != nil && *in.Mine && in.Nobody == nil && in.Member == nil:
		f.Mode = model.AlarmOwnerMine
		f.MembershipID, err = alarmowners.MembershipID(ctx, s.Reference)
	case in.Nobody != nil && *in.Nobody && in.Mine == nil && in.Member == nil:
		f.Mode = model.AlarmOwnerNobody
	case in.Member != nil && in.Mine == nil && in.Nobody == nil:
		if !s.CanReadMembers {
			return auth.ErrForbidden
		}
		m, lookupErr := r.AlarmOwners.Members(ctx, []string{*in.Member})
		if lookupErr != nil {
			return lookupErr
		}
		f.Mode = model.AlarmOwnerMember
		f.MembershipID, err = alarmowners.MembershipID(ctx, m[0].Reference)
	default:
		return errors.New("choose one owner condition")
	}
	*dst = f
	return err
}

type assignmentResolver struct {
	row          model.AlarmAssignment
	owner, name  *string
	mine         *bool
	availability string
}

func (a *assignmentResolver) CycleID() string      { return a.row.CycleID }
func (a *assignmentResolver) Revision() string     { return strconv.FormatInt(a.row.Revision, 10) }
func (a *assignmentResolver) Owner() *string       { return a.owner }
func (a *assignmentResolver) OwnerName() *string   { return a.name }
func (a *assignmentResolver) Mine() *bool          { return a.mine }
func (a *assignmentResolver) Availability() string { return a.availability }
func (a *assignmentResolver) State() string {
	if a.row.CycleID == "" {
		return "PREPARING"
	}
	if a.row.MembershipID == nil {
		return "NOBODY"
	}
	return "ASSIGNED"
}

func ownerReference(ctx context.Context, id int64) string {
	tenant, _ := core.TenantFromContext(ctx)
	return fmt.Sprintf("%s:%d", tenant, id)
}

func uniqueOwnerReferences(refs []string) []string {
	slices.Sort(refs)
	return slices.Compact(refs)
}

func (r *AlarmResolver) Assignment(ctx context.Context) (*assignmentResolver, error) {
	if _, err := alarmowners.CallerToken(ctx); r.S.AlarmOwners == nil || err != nil {
		return nil, nil
	}
	page := r.displayFields()
	page.assignmentOnce.Do(func() {
		ids := make([]uint, len(page.alarms))
		for i, alarm := range page.alarms {
			ids[i] = alarm.ID
		}
		rows := make(map[uint]model.AlarmAssignment, len(ids))
		err := rdb.ForEachKeyBatch(ids, func(batch []uint) error {
			part, err := r.S.GetApi(ctx).AlarmAssignmentsFor(ctx, batch)
			maps.Copy(rows, part)
			return err
		})
		if err != nil || len(rows) == 0 {
			page.assignmentErr = err
			return
		}
		refs := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.MembershipID != nil {
				refs = append(refs, ownerReference(ctx, *row.MembershipID))
			}
		}
		s, members, err := r.S.AlarmOwners.Directory(ctx, uniqueOwnerReferences(refs))
		if errors.Is(err, auth.ErrForbidden) {
			return
		}
		byRef := make(map[string]alarmowners.Member, len(members))
		for _, member := range members {
			byRef[member.Reference] = member
		}
		page.assignments = make(map[uint]*assignmentResolver, len(rows))
		for id, row := range rows {
			a := &assignmentResolver{row: row, availability: "UNKNOWN"}
			page.assignments[id] = a
			if err == nil {
				a.mine = new(false)
			}
			if row.MembershipID == nil {
				continue
			}
			ref := ownerReference(ctx, *row.MembershipID)
			if err == nil {
				a.mine = new(ref == s.Reference)
			}
			if s.CanReadMembers {
				a.owner = &ref
				if member, ok := byRef[ref]; ok {
					a.availability = "UNAVAILABLE"
					if member.Available {
						a.name = &member.DisplayName
						a.availability = "AVAILABLE"
					}
				}
			}
		}
	})
	return page.assignments[r.M.ID], page.assignmentErr
}
