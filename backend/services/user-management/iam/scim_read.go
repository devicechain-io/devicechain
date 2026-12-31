// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"strings"

	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
)

// WithScimRead admits the bearer and runs fn in one bounded snapshot. Pass the
// callback context to every read and finish before sending the response.
// LockScim needs FOR SHARE, which ReadSnapshot's read-only transaction forbids.
// Open a read-write repeatable read and publish it to nested store reads using
// the same snapshot key. An admitted read may finish while revocation waits.
func (s *Store) WithScimRead(ctx context.Context, keys secrets.SecretStore, raw string, directoryID uint,
	fn func(context.Context, *ScimDirectory) error) error {
	if _, nested := s.sys(ctx).Statement.ConnPool.(gorm.TxCommitter); nested {
		return ErrOutsideSnapshot
	}
	ctx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
	defer cancel()
	return s.InTransactionAt(ctx, sql.LevelRepeatableRead, func(tx *Store) error {
		d, err := tx.LockScim(ctx, keys, raw)
		if err != nil {
			return err
		}
		if d.ID != directoryID {
			return ErrScimDenied
		}
		return fn(context.WithValue(ctx, snapshotKey{}, tx.sys(ctx)), d)
	})
}

// ScimFilter is the conjunction of at most two equality predicates.
type ScimFilter []ScimPredicate

type ScimPredicate struct {
	Attribute string
	Value     string
}

func filterScim(q *gorm.DB, users bool, filter ScimFilter) (*gorm.DB, error) {
	if len(filter) > 2 {
		return nil, ErrScimInvalid
	}
	for _, p := range filter {
		switch strings.ToLower(p.Attribute) {
		case "id":
			q = q.Where("id = ?", p.Value)
		case "externalid":
			// A group without an external ID has no value to match.
			q = q.Where("external_id <> '' AND external_id = ?", p.Value)
		case "username":
			if !users {
				return nil, ErrScimInvalid
			}
			email, err := emailaddr.Canonical(p.Value)
			if err != nil {
				q = q.Where("1 = 0")
				continue
			}
			q = q.Where("user_name = ?", email)
		case "displayname":
			if users {
				return nil, ErrScimInvalid
			}
			q = q.Where("lower(display_name) = lower(?)", p.Value)
		default:
			return nil, ErrScimInvalid
		}
	}
	return q, nil
}

func (s *Store) ReadScimUsers(ctx context.Context, d *ScimDirectory, filter ScimFilter, startIndex, count int) ([]ScimUser, int64, error) {
	return pageScim[ScimUser](ctx, s, d, startIndex, count, filter...)
}

// ScimGroupView carries the edges at the group's Version. MemberIDs is nil
// when excluded and an empty slice for an expanded group with no members.
type ScimGroupView struct {
	ScimGroup
	MemberIDs []string
}

func (s *Store) ReadScimGroup(ctx context.Context, d *ScimDirectory, id string, members bool) (*ScimGroupView, error) {
	rows, _, err := s.ReadScimGroups(ctx, d, ScimFilter{{"id", id}}, 1, 1, members)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrScimNotFound
	}
	return &rows[0], nil
}

func (s *Store) ReadScimGroups(ctx context.Context, d *ScimDirectory, filter ScimFilter, startIndex, count int, members bool) ([]ScimGroupView, int64, error) {
	var rows []ScimGroupView
	var total int64
	err := s.readPageSnapshot(ctx, func(ctx context.Context) error {
		groups, n, err := pageScim[ScimGroup](ctx, s, d, startIndex, count, filter...)
		if err != nil {
			return err
		}
		total = n
		rows = make([]ScimGroupView, len(groups))
		for i, g := range groups {
			rows[i].ScimGroup = g
		}
		if !members {
			return nil
		}
		ids := make([]string, len(groups))
		byID := make(map[string]*ScimGroupView, len(groups))
		for i := range rows {
			ids[i] = rows[i].ID
			rows[i].MemberIDs = []string{}
			byID[ids[i]] = &rows[i]
		}
		return rdb.ForEachKeyBatch(ids, func(batch []string) error {
			var edges []scimGroupMember
			err := s.sys(ctx).Select("group_id", "user_id").
				Where("directory_id = ? AND tenant_id = ? AND group_id IN ?", d.ID, d.TenantId, batch).
				Order("group_id, user_id").Find(&edges).Error
			if err != nil {
				return err
			}
			for _, edge := range edges {
				row := byID[edge.GroupID]
				row.MemberIDs = append(row.MemberIDs, edge.UserID)
			}
			return nil
		})
	})
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}
