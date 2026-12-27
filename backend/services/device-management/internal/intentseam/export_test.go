// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam

import (
	"time"

	"gorm.io/gorm"
)

// Test access to the seam's budgets and builders. Production code cannot reach any of it.

// NewWithBudgets is New with the given wait, per-statement timeouts (missing ones keep the
// platform's) and page byte budget.
func NewWithBudgets(busyWait time.Duration, timeouts map[string]time.Duration, pageBytes int) *Seam {
	s := New()
	s.busyWait = busyWait
	for op, d := range timeouts {
		s.timeouts[op] = d
	}
	if pageBytes > 0 {
		s.pageBytes = pageBytes
	}
	return s
}

// SetHeldHook installs a function that runs while a statement holds its slot.
func SetHeldHook(s *Seam, f func(op string)) { s.heldHook = f }

// SetReleaseHook installs a function that runs when a statement that held its slot finishes,
// before the slot is released.
func SetReleaseHook(s *Seam, f func(op string)) { s.releaseHook = f }

// Unbound removes the per-process statement bound: both semaphores get room for far more
// statements than any test runs. It exists only for the cost acceptance's planted control, which
// must show that the bound is what keeps a pod's seam statements at MaxConcurrentStatements.
func Unbound(s *Seam) {
	s.all = make(chan struct{}, 1<<12)
	s.heavy = make(chan struct{}, 1<<12)
}

// LiftTotalLimit removes ONLY the shared statement bound, leaving the digest bound as it is. It
// exists for the total limiter's planted control: non-heavy statements are capped by the shared
// slots alone, so lifting them must show a peak above MaxConcurrentStatements.
func LiftTotalLimit(s *Seam) { s.all = make(chan struct{}, 1<<12) }

func lowered(tenant, source string) (*frozenTarget, error) {
	frag, args, err := lowerFrozen(tenant, source, true)
	if err != nil {
		return nil, err
	}
	return &frozenTarget{frag: frag, args: args}, nil
}

// DigestSQL is the digest statement for a selector source with the implicit observation bound.
func DigestSQL(tenant, key, source string) (string, []any, error) {
	return DigestSQLBounded(tenant, key, source, implicitDigestBound)
}

// OversizeSQL is the oversize digest's statement for a selector.
func OversizeSQL(tenant, key, source string) (string, []any, error) {
	t, err := lowered(tenant, source)
	if err != nil {
		return "", nil, err
	}
	q, args := digestSQL(tenant, key, t, implicitDigestBound, true)
	return q, args, nil
}

// DigestSQLBounded is the digest statement for a selector source, observing up to maxMembers
// members (the bound SetMaxMembers sets on a seam).
func DigestSQLBounded(tenant, key, source string, maxMembers int) (string, []any, error) {
	t, err := lowered(tenant, source)
	if err != nil {
		return "", nil, err
	}
	q, args := digestSQL(tenant, key, t, maxMembers, false)
	return q, args, nil
}

// PageSQL is the page statement for a selector source.
func PageSQL(tenant, key, source string, afterID int64, limit int) (string, []any, error) {
	t, err := lowered(tenant, source)
	if err != nil {
		return "", nil, err
	}
	q, args := pageSQL(tenant, key, t, afterID, limit)
	return q, args, nil
}

// IntersectSQL is the intersection statement for two selector sources.
func IntersectSQL(tenant, a, b string) (string, []any, error) {
	ta, err := lowered(tenant, a)
	if err != nil {
		return "", nil, err
	}
	tb, err := lowered(tenant, b)
	if err != nil {
		return "", nil, err
	}
	q, args := intersectSQL(tenant, ta, tb)
	return q, args, nil
}

// The group lookups resolveTarget runs, for the predicate check.
const GroupSQL, GroupVersionSQL = groupSQL, groupVersionSQL

// The stored vocabulary this package repeats from the model.
const DynamicMode, SharedScope, DeviceMemberType = dynamicMode, sharedScope, deviceMemberType

// SetMaxMembers overrides the implicit digest bound for a test fixture.
func SetMaxMembers(s *Seam, n int) { s.maxMembers = n }

// MaxMembers reports the bound.
func MaxMembers(s *Seam) int { return s.maxMembers }

// IntersectOnSnapshot exercises the production target resolution and count on
// portable fixtures; PostgreSQL integration tests own the transaction budgets.
func IntersectOnSnapshot(tx *gorm.DB, tenant string, a, b Target) (*IntersectAnswer, error) {
	return intersectTargets(tx, tenant, a, b)
}

// CountSQL is the bounded metadata statement used by the reported-count cost fixture.
func CountSQL(tenant, key, source string, bound int) (string, []any, error) {
	t, err := lowered(tenant, source)
	if err != nil {
		return "", nil, err
	}
	q, args := countSQL(tenant, key, t, bound)
	return q, args, nil
}

// CountEvidenceSQL returns the PostgreSQL size and document statements for EXPLAIN.
func CountEvidenceSQL() (string, string) { return countSizeSQL(true), countBodySQL }
