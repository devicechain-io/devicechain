// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/scim"
)

// StoreService repeats bearer admission in each IAM transaction.
type StoreService struct {
	Store *iam.Store
	Keys  secrets.SecretStore
}

func (s *StoreService) Authenticate(ctx context.Context, raw string) (uint, error) {
	d, err := s.Store.AuthenticateScim(ctx, s.Keys, raw)
	if err != nil {
		return 0, storeError(err)
	}
	return d.ID, nil
}

// A missing row can also mean a missing admission dependency. Translate
// ErrScimNotFound only where the lookup actually targets a resource.
func storeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, iam.ErrScimDenied):
		return ErrDenied
	case errors.Is(err, iam.ErrScimVersion):
		return ErrVersion
	case errors.Is(err, iam.ErrScimConflict), errors.Is(err, iam.ErrScimCollision), conflict.Is(err):
		return scim.ErrUniqueness
	case errors.Is(err, iam.ErrScimInvalid), errors.Is(err, iam.ErrScimDomain):
		return scim.ErrValue
	case errors.Is(err, iam.ErrScimUnsupported):
		return scim.ErrUnsupported
	case errors.Is(err, iam.ErrScimTooManyMembers):
		return scim.ErrTooLarge
	default:
		return outage{err}
	}
}

// outage answers "unavailable" and keeps the cause, so that the log can say what kind it was.
type outage struct{ error }

func (o outage) Unwrap() error { return o.error }

func (outage) As(target any) bool {
	kind, ok := target.(*scim.Error)
	if ok {
		*kind = scim.ErrUnavailable
	}
	return ok
}

type session struct {
	*StoreService
	raw       string
	directory uint
	base      string
}

func (s session) users(ctx context.Context, q query) ([]iam.ScimUser, int64, error) {
	var rows []iam.ScimUser
	var total int64
	err := s.Store.WithScimRead(ctx, s.Keys, s.raw, s.directory, func(ctx context.Context, d *iam.ScimDirectory) error {
		var err error
		rows, total, err = s.Store.ReadScimUsers(ctx, d, q.filter, q.start, q.count)
		return err
	})
	return rows, total, storeError(err)
}

func (s session) currentUser(ctx context.Context, id, match string) (*iam.ScimUser, error) {
	var u *iam.ScimUser
	err := s.Store.WithScimRead(ctx, s.Keys, s.raw, s.directory, func(ctx context.Context, d *iam.ScimDirectory) error {
		var err error
		u, err = s.Store.ScimUserByID(ctx, d, id)
		if errors.Is(err, iam.ErrScimNotFound) {
			return scim.ErrNotFound
		}
		return err
	})
	if errors.Is(err, scim.ErrNotFound) {
		return nil, scim.ErrNotFound
	}
	if err != nil {
		return nil, storeError(err)
	}
	if match != "" && match != "*" && match != strconv.FormatInt(u.Version, 10) {
		return nil, ErrVersion
	}
	return u, nil
}

func (s session) createUser(ctx context.Context, in iam.ScimUserInput) (*iam.ScimUser, error) {
	u, created, err := s.Store.CreateScimUser(ctx, s.Keys, s.raw, in)
	if err == nil && !created {
		return nil, scim.ErrUniqueness
	}
	return u, storeError(err)
}
