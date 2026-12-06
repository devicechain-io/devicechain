// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

var (
	// ErrBucketHeld: another owner holds a live lease on the bucket, so a claim was refused.
	ErrBucketHeld = errors.New("affinity: bucket is held by another owner")
	// ErrFenceBusy: the bucket's fence lock is held by another transaction (a mutation, claim,
	// renewal or release). The caller leaves its work unsettled and stops pulling the bucket
	// until it has re-established ownership.
	ErrFenceBusy = errors.New("affinity: bucket fence is busy")
	// ErrStaleLease: the lease no longer matches the database (released, expired, or taken over
	// at a newer generation). Nothing was written under it.
	ErrStaleLease = errors.New("affinity: lease is stale")
	// ErrFenceHandle: the fence was handed the wrong kind of database handle. Check needs the
	// mutation's own open transaction; Claim, Renew, Release and Mutate need a handle that is NOT in
	// a transaction, because each must commit on its own.
	ErrFenceHandle = errors.New("affinity: wrong database handle for the fence")
	// ErrFenceIsolation: the transaction is not READ COMMITTED, so a lease read after the fence
	// lock could come from a snapshot older than the lock.
	ErrFenceIsolation = errors.New("affinity: the fence needs a READ COMMITTED transaction")
)

// Lease is one owner's claim on one bucket at one generation. It is a value the caller carries;
// PostgreSQL, not this struct, decides whether it still holds.
type Lease struct {
	RoutingVersion int
	Bucket         int
	Owner          string
	Generation     int64
	// ExpiresAt is the database clock's expiry when the lease was last claimed or renewed. It
	// is informational: the fence compares against the database clock, never this value.
	ExpiresAt time.Time
}

// Fence makes PostgreSQL the authority for bucket ownership.
//
// Every operation that changes or relies on ownership — claim, renew, release, and every
// mutation transaction — takes the same database-local, transaction-scoped advisory lock for
// (routing version, bucket). Claim, renew and release WAIT for it; a mutation only TRIES it. That
// asymmetry is the exclusion proof:
//
//   - A mutation passes the fence only while holding the lock, and holds it until its
//     transaction ends, so no claim can change the generation under it, however long it stalls
//     past its expiry: a successor's takeover waits OUTSIDE any device DML until the stalled
//     transaction commits or aborts.
//   - A takeover bumps the generation, so the stalled owner's next transaction fails the check
//     before its first device-row operation.
//   - A busy lock fails a mutation at once instead of queueing it behind a takeover.
//
// Worker-capacity leases and JetStream pull gating can help assign buckets and stop a stale
// consumer pulling; neither is what makes the writes exclusive. This is.
type Fence struct {
	// legacy, when set, is the role every Claim proves is limited to the purge routines.
	legacy string
}

// RequireExclusion makes every Claim verify, inside its own transaction and after taking the
// bucket's lock, that legacy — the instance login v1.12 and `off` pods use — is limited
// to the tenant purge routines in device-state (VerifyExclusion). Startup checks the same
// thing once; this repeats it at every moment a pod would take ownership, so a grant that
// reappears after startup stops ownership being acquired rather than going unnoticed.
func (f *Fence) RequireExclusion(legacy string) error {
	if legacy == "" {
		return errors.New("affinity: the exclusion needs the legacy role's name")
	}
	f.legacy = legacy
	return nil
}

// NewFence returns a fence for an instance's buckets. PostgreSQL scopes the
// lock to the database, so the caller's instance ID is never part of the key.
func NewFence(instance string) (*Fence, error) {
	if instance == "" {
		return nil, errors.New("affinity: a fence needs the instance id")
	}
	return &Fence{}, nil
}

// LockKey is the advisory lock key for a bucket. Exported for tests and diagnostics (pg_locks);
// no caller outside this package should take it, because every holder must also obey the fence.
func (f *Fence) LockKey(routingVersion, bucket int) int64 {
	return rdb.AdvisoryLockKey(fmt.Sprintf("device-state/projection-affinity/v%d/bucket/%d", routingVersion, bucket))
}

const leasesTable = `"device-state".projection_affinity_bucket_leases`

func requirePostgres(db *gorm.DB) error {
	if name := db.Dialector.Name(); name != "postgres" {
		return fmt.Errorf("affinity: the bucket fence needs PostgreSQL, not %q", name)
	}
	return nil
}

// inTransaction reports whether db is bound to an open transaction.
func inTransaction(db *gorm.DB) bool {
	_, ok := db.Statement.ConnPool.(gorm.TxCommitter)
	return ok
}

// ownTransaction refuses a handle already inside a transaction. Claim, Renew, Release and Mutate
// each commit their own transaction: given an outer one, GORM would run them as a savepoint and
// report success before anything committed — and an outer rollback would let a claimed
// generation be issued again, so two lease values with the same generation would both pass.
func ownTransaction(db *gorm.DB, op string) error {
	if inTransaction(db) {
		return fmt.Errorf("%w: %s must commit its own transaction; it was given one already open", ErrFenceHandle, op)
	}
	return nil
}

func validBucket(routingVersion, bucket int) error {
	if routingVersion != RoutingVersion || bucket < 0 || bucket >= BucketCount {
		return fmt.Errorf("affinity: bucket %d of routing v%d does not exist", bucket, routingVersion)
	}
	return nil
}

type leaseRow struct {
	Owner      *string
	Generation int64
	Live       bool
	ExpiresAt  *time.Time
}

// current reads the bucket's lease row under the caller's fence lock. Found is false for a
// bucket that has never been claimed.
//
// 🔴 THE READ MUST BE NEWER THAN THE LOCK. Under REPEATABLE READ or SERIALIZABLE a transaction
// reads from the snapshot its first statement took, which can predate the fence lock: a release
// and a successor's claim committed in between would be invisible, and the superseded lease would
// pass. So the transaction must be READ COMMITTED, where this statement takes a fresh snapshot
// after the lock is held; any other isolation is refused rather than trusted.
func current(tx *gorm.DB, routingVersion, bucket int) (leaseRow, bool, error) {
	var isolation string
	if err := tx.Raw(`SELECT current_setting('transaction_isolation')`).Scan(&isolation).Error; err != nil {
		return leaseRow{}, false, err
	}
	if isolation != "read committed" {
		return leaseRow{}, false, fmt.Errorf("%w (it is %s)", ErrFenceIsolation, isolation)
	}
	var rows []leaseRow
	err := tx.Raw(`SELECT owner_id AS owner, generation, COALESCE(expires_at > clock_timestamp(), false) AS live, `+
		`expires_at FROM `+leasesTable+` WHERE routing_version = ? AND bucket = ?`, routingVersion, bucket).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return leaseRow{}, false, err
	}
	return rows[0], true, nil
}

// holds reports whether the row is exactly this lease, live by the database clock.
func (r leaseRow) holds(l Lease) bool {
	return r.Owner != nil && *r.Owner == l.Owner && r.Generation == l.Generation && r.Live
}

func ttlMicros(ttl time.Duration) (int64, error) {
	if ttl < time.Millisecond {
		return 0, fmt.Errorf("affinity: lease ttl %s is below 1ms", ttl)
	}
	return ttl.Microseconds(), nil
}

// lock waits for the bucket's fence lock in tx. It is released when tx ends.
func (f *Fence) lock(tx *gorm.DB, routingVersion, bucket int) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", f.LockKey(routingVersion, bucket)).Error
}

// Claim takes the bucket for owner at a new generation. It succeeds when the bucket has never
// been claimed, is released, has expired by the database clock, or is already owner's; it
// returns ErrBucketHeld while another owner's lease is live. Every success bumps the generation,
// so any Lease value from before the claim — including owner's own — is stale afterwards.
//
// Claim waits for the fence lock, so a takeover from a stalled owner whose mutation is still
// open waits for that transaction to end; bound the wait with ctx.
func (f *Fence) Claim(ctx context.Context, db *gorm.DB, owner string, routingVersion, bucket int, ttl time.Duration) (Lease, error) {
	if err := requirePostgres(db); err != nil {
		return Lease{}, err
	}
	if err := validBucket(routingVersion, bucket); err != nil {
		return Lease{}, err
	}
	if owner == "" {
		return Lease{}, errors.New("affinity: a claim needs an owner id")
	}
	if err := ownTransaction(db, "Claim"); err != nil {
		return Lease{}, err
	}
	micros, err := ttlMicros(ttl)
	if err != nil {
		return Lease{}, err
	}
	var out Lease
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := f.lock(tx, routingVersion, bucket); err != nil {
			return err
		}
		if f.legacy != "" {
			if err := VerifyExclusion(ctx, tx, f.legacy); err != nil {
				return err
			}
		}
		row, found, err := current(tx, routingVersion, bucket)
		if err != nil {
			return err
		}
		if found && row.Owner != nil && *row.Owner != owner && row.Live {
			return fmt.Errorf("%w: bucket %d is owned by %s at generation %d", ErrBucketHeld, bucket, *row.Owner, row.Generation)
		}
		var claimed []struct {
			Generation int64
			ExpiresAt  time.Time
		}
		if err := tx.Raw(`INSERT INTO `+leasesTable+` (routing_version, bucket, owner_id, generation, expires_at, updated_at) `+
			`VALUES (?, ?, ?, 1, clock_timestamp() + ? * interval '1 microsecond', clock_timestamp()) `+
			`ON CONFLICT (routing_version, bucket) DO UPDATE SET owner_id = EXCLUDED.owner_id, `+
			`generation = `+leasesTable+`.generation + 1, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at `+
			`RETURNING generation, expires_at`, routingVersion, bucket, owner, micros).Scan(&claimed).Error; err != nil {
			return err
		}
		if len(claimed) != 1 {
			return fmt.Errorf("affinity: claim of bucket %d returned %d rows", bucket, len(claimed))
		}
		out = Lease{RoutingVersion: routingVersion, Bucket: bucket, Owner: owner,
			Generation: claimed[0].Generation, ExpiresAt: claimed[0].ExpiresAt}
		return nil
	})
	if err != nil {
		return Lease{}, err
	}
	return out, nil
}

// Renew extends a live lease, keeping its generation. A lease that was released, expired or
// taken over is not revived: Renew returns ErrStaleLease and the caller must stop pulling the
// bucket and Claim again. It waits for the fence lock, so it cannot overtake an open mutation.
func (f *Fence) Renew(ctx context.Context, db *gorm.DB, l Lease, ttl time.Duration) (Lease, error) {
	if err := requirePostgres(db); err != nil {
		return Lease{}, err
	}
	if err := validBucket(l.RoutingVersion, l.Bucket); err != nil {
		return Lease{}, err
	}
	micros, err := ttlMicros(ttl)
	if err != nil {
		return Lease{}, err
	}
	if err := ownTransaction(db, "Renew"); err != nil {
		return Lease{}, err
	}
	out := l
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := f.lock(tx, l.RoutingVersion, l.Bucket); err != nil {
			return err
		}
		row, found, err := current(tx, l.RoutingVersion, l.Bucket)
		if err != nil {
			return err
		}
		if !found || !row.holds(l) {
			return fmt.Errorf("%w: renewal of bucket %d generation %d by %s", ErrStaleLease, l.Bucket, l.Generation, l.Owner)
		}
		var renewed []time.Time
		if err := tx.Raw(`UPDATE `+leasesTable+` SET expires_at = clock_timestamp() + ? * interval '1 microsecond', `+
			`updated_at = clock_timestamp() WHERE routing_version = ? AND bucket = ? RETURNING expires_at`,
			micros, l.RoutingVersion, l.Bucket).Scan(&renewed).Error; err != nil {
			return err
		}
		if len(renewed) != 1 {
			return fmt.Errorf("affinity: renewal of bucket %d updated %d rows", l.Bucket, len(renewed))
		}
		out.ExpiresAt = renewed[0]
		return nil
	})
	if err != nil {
		return Lease{}, err
	}
	return out, nil
}

// Release gives the bucket up. The generation is kept, so the released lease (and every older
// one) stays stale for good. Releasing a lease that is already stale returns ErrStaleLease and
// changes nothing: it must not free a successor's bucket.
func (f *Fence) Release(ctx context.Context, db *gorm.DB, l Lease) error {
	if err := requirePostgres(db); err != nil {
		return err
	}
	if err := validBucket(l.RoutingVersion, l.Bucket); err != nil {
		return err
	}
	if err := ownTransaction(db, "Release"); err != nil {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := f.lock(tx, l.RoutingVersion, l.Bucket); err != nil {
			return err
		}
		row, found, err := current(tx, l.RoutingVersion, l.Bucket)
		if err != nil {
			return err
		}
		// An expired lease of this owner and generation may still be released: nobody took it
		// over, and clearing it lets a successor claim without waiting for nothing.
		if !found || row.Owner == nil || *row.Owner != l.Owner || row.Generation != l.Generation {
			return fmt.Errorf("%w: release of bucket %d generation %d by %s", ErrStaleLease, l.Bucket, l.Generation, l.Owner)
		}
		return tx.Exec(`UPDATE `+leasesTable+` SET owner_id = NULL, expires_at = NULL, updated_at = clock_timestamp() `+
			`WHERE routing_version = ? AND bucket = ?`, l.RoutingVersion, l.Bucket).Error
	})
}

// Check is the fence: call it first in a mutation transaction, before any device-row read for
// update or DML. tx must be a top-level READ COMMITTED transaction, before its first query
// (ErrFenceHandle, ErrFenceIsolation). It TRIES the bucket's lock (ErrFenceBusy if another transaction holds it), then
// requires the lease row to be exactly l and live by the database clock (ErrStaleLease
// otherwise). On success the lock is held until tx ends, so the lease cannot change under the
// transaction. Retries and single-member fallbacks must call it again in their own transaction.
func (f *Fence) Check(tx *gorm.DB, l Lease) error {
	if err := requirePostgres(tx); err != nil {
		return err
	}
	if err := validBucket(l.RoutingVersion, l.Bucket); err != nil {
		return err
	}
	// A transaction-scoped lock taken outside a transaction is released when its own statement
	// ends: a pass here would hold nothing.
	if !inTransaction(tx) {
		return fmt.Errorf("%w: Check needs the mutation's own open transaction", ErrFenceHandle)
	}
	// PostgreSQL permits this command only at top level and before the first
	// snapshot. A savepoint rollback could otherwise release the lock we take below.
	if err := tx.Exec("SET TRANSACTION NOT DEFERRABLE").Error; err != nil {
		return fmt.Errorf("%w: Check must run before the first query in a top-level transaction: %w", ErrFenceHandle, err)
	}
	var got []bool
	if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", f.LockKey(l.RoutingVersion, l.Bucket)).Scan(&got).Error; err != nil {
		return err
	}
	if len(got) != 1 || !got[0] {
		return fmt.Errorf("%w: bucket %d", ErrFenceBusy, l.Bucket)
	}
	row, found, err := current(tx, l.RoutingVersion, l.Bucket)
	if err != nil {
		return err
	}
	if !found || !row.holds(l) {
		return fmt.Errorf("%w: bucket %d generation %d by %s", ErrStaleLease, l.Bucket, l.Generation, l.Owner)
	}
	return nil
}

// Mutate runs fn in one transaction behind the fence: Check first, then fn, then commit. fn is
// not called when the fence refuses. The fence lock spans fn and the commit, so everything fn
// writes — parent, children, checkpoint, dedup — commits under the lease or not at all.
func (f *Fence) Mutate(ctx context.Context, db *gorm.DB, l Lease, fn func(tx *gorm.DB) error) error {
	if err := ownTransaction(db, "Mutate"); err != nil {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := f.Check(tx, l); err != nil {
			return err
		}
		return fn(tx)
	})
}

// MutateTenant takes the bucket fence first, then the shared lock that
// coordinates this tenant's writers with the erasure transaction.
func (f *Fence) MutateTenant(ctx context.Context, db *gorm.DB, l Lease, tenant string, fn func(*gorm.DB) error) error {
	return f.Mutate(ctx, db, l, func(tx *gorm.DB) error {
		if err := rdb.LockAffinityTenantWrite(tx, tenant); err != nil {
			return err
		}
		return fn(tx)
	})
}
