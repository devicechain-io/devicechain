// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/scim"
)

func (s session) currentGroup(ctx context.Context, id string, members bool) (*iam.ScimGroupView, error) {
	var view *iam.ScimGroupView
	err := s.Store.WithScimRead(ctx, s.Keys, s.raw, s.directory, func(ctx context.Context, d *iam.ScimDirectory) error {
		var err error
		view, err = s.Store.ReadScimGroup(ctx, d, id, members)
		if errors.Is(err, iam.ErrScimNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, storeError(err)
	}
	if view == nil {
		return nil, scim.ErrNotFound
	}
	return view, nil
}

func (s session) groups(ctx context.Context, q query, members bool) ([]iam.ScimGroupView, int64, error) {
	var rows []iam.ScimGroupView
	var total int64
	err := s.Store.WithScimRead(ctx, s.Keys, s.raw, s.directory, func(ctx context.Context, d *iam.ScimDirectory) error {
		var err error
		rows, total, err = s.Store.ReadScimGroups(ctx, d, q.filter, q.start, q.count, members)
		return err
	})
	return rows, total, storeError(err)
}

func (s session) createGroup(ctx context.Context, in scim.Group) (*iam.ScimGroup, error) {
	input := iam.ScimGroupInput{DisplayName: in.DisplayName, ExternalID: in.ExternalID}
	g, created, err := s.Store.CreateScimGroup(ctx, s.Keys, s.raw, input, in.Members)
	if err == nil && !created {
		return nil, scim.ErrUniqueness
	}
	return g, storeError(err)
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

func (s session) editGroup(ctx context.Context, current *iam.ScimGroupView, changes []scim.GroupChange) (*iam.ScimGroup, error) {
	ops, err := groupOperations(changes, current.MemberIDs)
	if err != nil {
		return nil, err
	}
	g, err := s.Store.ApplyScimGroupEdit(ctx, s.Keys, s.raw, current.ID, current.Version, ops)
	return g, storeError(err)
}
