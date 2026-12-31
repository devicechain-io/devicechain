// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/scim"
)

// GroupService exposes the same store and keys used for admission.
type GroupService interface {
	Service
	GroupStore() (*iam.Store, secrets.SecretStore)
}

type groupSession struct {
	store     *iam.Store
	keys      secrets.SecretStore
	raw       string
	directory uint
}

// ErrScimNotFound aliases GORM's sentinel. Only a scoped resource lookup
// establishes absence. A failed admission or snapshot must never do so.
func groupError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, iam.ErrScimDenied):
		return ErrDenied
	case errors.Is(err, iam.ErrScimVersion):
		return ErrVersion
	case errors.Is(err, iam.ErrScimConflict):
		return ErrConflict
	case errors.Is(err, iam.ErrScimInvalid):
		return scim.ErrValue
	case errors.Is(err, iam.ErrScimTooManyMembers):
		return scim.ErrTooLarge
	default:
		return scim.ErrUnavailable
	}
}

func (s groupSession) read(ctx context.Context, id string, members bool) (*iam.ScimGroupView, error) {
	var view *iam.ScimGroupView
	err := s.store.WithScimRead(ctx, s.keys, s.raw, s.directory, func(ctx context.Context, d *iam.ScimDirectory) error {
		var err error
		view, err = s.store.ReadScimGroup(ctx, d, id, members)
		if errors.Is(err, iam.ErrScimNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, groupError(err)
	}
	if view == nil {
		return nil, scim.ErrNotFound
	}
	return view, nil
}

func (s groupSession) list(ctx context.Context, filter iam.ScimFilter, start, count int, members bool) ([]iam.ScimGroupView, int64, error) {
	var rows []iam.ScimGroupView
	var total int64
	err := s.store.WithScimRead(ctx, s.keys, s.raw, s.directory, func(ctx context.Context, d *iam.ScimDirectory) error {
		var err error
		rows, total, err = s.store.ReadScimGroups(ctx, d, filter, start, count, members)
		return err
	})
	return rows, total, groupError(err)
}

func (s groupSession) create(ctx context.Context, in scim.Group) (*iam.ScimGroup, error) {
	input := iam.ScimGroupInput{DisplayName: in.DisplayName, ExternalID: in.ExternalID}
	g, created, err := s.store.CreateScimGroup(ctx, s.keys, s.raw, input, in.Members)
	if errors.Is(err, iam.ErrScimConflict) || err == nil && !created {
		return nil, scim.ErrUniqueness
	}
	return g, groupError(err)
}

// Check filtered targets in operation order. The version passed to the
// locked edit fences this snapshot, including any concurrent edge changes.
func groupOperations(changes []scim.GroupChange, ids []string) ([]iam.ScimGroupOperation, error) {
	ops := make([]iam.ScimGroupOperation, 0, len(changes))
	var present map[string]bool
	if ids != nil {
		present = make(map[string]bool, len(ids))
		for _, id := range ids {
			present[id] = true
		}
	}
	for _, c := range changes {
		var op iam.ScimGroupOperation
		switch c.Op {
		case "rename":
			op.Rename = &c.DisplayName
		case "remove":
			if c.Filtered && !present[c.Members[0]] {
				return nil, scim.ErrNoTarget
			}
			op.Members.Remove = c.Members
			for _, id := range c.Members {
				delete(present, id)
			}
		case "add", "replace", "clear":
			op.Members.Replace = c.Op != "add"
			op.Members.Add = c.Members
			if present != nil {
				if op.Members.Replace {
					clear(present)
				}
				for _, id := range c.Members {
					present[id] = true
				}
			}
		default:
			return nil, scim.ErrPath
		}
		ops = append(ops, op)
	}
	return ops, nil
}

func (s groupSession) edit(ctx context.Context, current *iam.ScimGroupView, changes []scim.GroupChange) (*iam.ScimGroup, error) {
	ops, err := groupOperations(changes, current.MemberIDs)
	if err != nil {
		return nil, err
	}
	g, err := s.store.ApplyScimGroupEdit(ctx, s.keys, s.raw, current.ID, current.Version, ops)
	return g, groupError(err)
}
