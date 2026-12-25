// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal registers control writer logins and raises an area's floor.
//
// Pattern: register control writer logins and raise an owner's control writer floor
// Use: WriterFloor.Ensure, WriterFloor.Register, WriterFloor.Raise, WriterFloor.Generation
// Replaces: raising the floor with a bare UPDATE, which the database accepts with a guard that never fires or a login nobody qualified
// Example: backend/services/device-management/schema/control_writer_floor.go ControlWriterFloor
// Not for: routine writes by a serving login, or lowering a floor (nothing can)
// Tags: PostgreSQL, writer admission, floor, registration, upgrade
package controljournal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

var (
	// ErrStaleWriterSnapshot: the registrations changed since the operator read them.
	ErrStaleWriterSnapshot = errors.New("the control writer registrations changed since they were read")
	// ErrWriterNotQualified: a registration is not a live, plain login at the protocol.
	ErrWriterNotQualified = errors.New("a registered control writer is not qualified")
	// ErrNoWriters: nobody is registered, so a raise would lock every writer out.
	ErrNoWriters = errors.New("no control writer is registered")
	// ErrNotOwnLogin: the session is not the area's own login, so other pods may share it.
	ErrNotOwnLogin = errors.New("this service is not signed in as its own login")
)

const writerFloorAttempts = 5

// WriterFloor is one area's pair of floor tables. Schema is the unquoted area
// schema. Check is the area's full catalog check; the database counts enabled
// guards but cannot tell a guard that never fires from one that does.
type WriterFloor struct {
	Schema string
	Check  func(*gorm.DB) error
}

// WriterRaise asks for a floor at Protocol. ExpectedGeneration is the value
// Generation returned when the registrations were reviewed.
type WriterRaise struct {
	Protocol, ExpectedGeneration int64
}

func (f WriterFloor) rel(table string) (string, error) {
	if f.Schema == "" || strings.ContainsAny(f.Schema, `"`) || f.Check == nil {
		return "", errors.New("writer floor needs a plain schema name and a catalog check")
	}
	return `"` + f.Schema + `".` + table, nil
}

// Generation reads the floor's current generation, which every registration
// change and raise advances.
func (f WriterFloor) Generation(ctx context.Context, db *gorm.DB) (int64, error) {
	floor, err := f.rel("control_writer_admission")
	if err != nil {
		return 0, err
	}
	var n int64
	err = db.WithContext(ctx).Raw("SELECT generation FROM " + floor + " WHERE singleton").Scan(&n).Error
	return n, err
}

// Register admits one login at protocol. The login must exist, be able to log
// in, and be neither a superuser nor the schema owner: the owner's login is
// shared with older pods, so registering it would admit them too.
func (f WriterFloor) Register(ctx context.Context, db *gorm.DB, role string, protocol int64) error {
	gens, err := f.rel("control_writer_generations")
	if err != nil {
		return err
	}
	res := db.WithContext(ctx).Exec(`INSERT INTO `+gens+` (role_name, principal, protocol)
 SELECT r.rolname, r.oid, ? FROM pg_catalog.pg_roles r
 WHERE r.rolname = ? AND r.rolcanlogin AND NOT r.rolsuper
  AND r.oid <> (SELECT nspowner FROM pg_catalog.pg_namespace WHERE nspname = ?)
 ON CONFLICT (role_name) DO UPDATE SET principal = excluded.principal, protocol = excluded.protocol`, protocol, role, f.Schema)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("%w: %q is not a plain login of its own", ErrWriterNotQualified, role)
	}
	return nil
}

// Raise lifts the floor in one transaction that holds the floor table
// exclusively: the generation is as expected, the full catalog check passes,
// somebody is registered, and every registration is qualified at the new
// protocol. A lock timeout is retried, since a backup or a tenant purge that
// touched the floor holds it back; any other refusal is final.
func (f WriterFloor) Raise(ctx context.Context, db *gorm.DB, req WriterRaise) error {
	return retryWriterFloor(ctx, db, func(tx *gorm.DB) error { return f.raiseIn(tx, req) })
}

func retryWriterFloor(ctx context.Context, db *gorm.DB, change func(*gorm.DB) error) error {
	var err error
	for attempt := 0; attempt < writerFloorAttempts; attempt++ {
		if err = db.WithContext(ctx).Transaction(change); !rdb.IsLockNotAvailable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
		}
	}
	return err
}

func (f WriterFloor) raiseIn(tx *gorm.DB, req WriterRaise) error {
	floor, err := f.rel("control_writer_admission")
	if err != nil {
		return err
	}
	gens, _ := f.rel("control_writer_generations")
	for _, q := range []string{"SET LOCAL lock_timeout = '2s'", "LOCK TABLE " + floor + " IN ACCESS EXCLUSIVE MODE"} {
		if err := tx.Exec(q).Error; err != nil {
			return err
		}
	}
	var cur struct{ Generation, MinimumProtocol int64 }
	if err := tx.Raw("SELECT generation, minimum_protocol FROM " + floor + " WHERE singleton").Scan(&cur).Error; err != nil {
		return err
	}
	if cur.Generation != req.ExpectedGeneration {
		return ErrStaleWriterSnapshot
	}
	if err := f.Check(tx); err != nil {
		return err
	}
	var total, bad int64
	if err := tx.Raw(`SELECT count(*), count(*) FILTER (WHERE r.oid IS NULL OR NOT r.rolcanlogin OR r.rolsuper
  OR w.protocol < ? OR r.oid = (SELECT nspowner FROM pg_catalog.pg_namespace WHERE nspname = ?))
 FROM `+gens+` w LEFT JOIN pg_catalog.pg_roles r ON r.oid = w.principal AND r.rolname = w.role_name`, req.Protocol, f.Schema).Row().Scan(&total, &bad); err != nil {
		return err
	}
	if total == 0 {
		return ErrNoWriters
	}
	if bad > 0 {
		return fmt.Errorf("%w: %d of %d registrations", ErrWriterNotQualified, bad, total)
	}
	return tx.Exec("UPDATE "+floor+" SET minimum_protocol = ? WHERE singleton", req.Protocol).Error
}

// Ensure brings the area to WriterFloorProtocol when the service starts, under the migration lock and
// after the chain, and changes nothing once it is there. One transaction registers the area's own
// login and the tenant deletion login, raises the floor and lets the second read what the guard reads
// as the login that writes. If any part is refused, nothing changes.
//
// Only the area's own login may do it. The instance's login loses the schema when dcctl gives the area
// its own, with every service stopped, so from then on no pod of a release before v2.0 can write here.
func (f WriterFloor) Ensure(ctx context.Context, db *gorm.DB, instance string) error {
	if _, err := f.rel("control_writer_admission"); err != nil {
		return err
	}
	own := config.LoginRoleName(instance, config.SchemaOwnerLoginKey(f.Schema))
	purge := config.LoginRoleName(instance, config.TenantPurgeLoginKey)
	return retryWriterFloor(ctx, db, func(tx *gorm.DB) error { return f.ensureIn(tx, own, purge) })
}

func (f WriterFloor) ensureIn(tx *gorm.DB, own, purge string) error {
	floor, _ := f.rel("control_writer_admission")
	gens, _ := f.rel("control_writer_generations")
	if err := tx.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
		return err
	}
	var session string
	if err := tx.Raw("SELECT session_user::text").Scan(&session).Error; err != nil {
		return err
	}
	if session != own {
		return fmt.Errorf("%w: it is %q, not %q", ErrNotOwnLogin, session, own)
	}
	var registered []string
	var have struct{ Raised, Reads bool }
	if err := tx.Raw("SELECT role_name::text FROM "+gens+` w JOIN pg_catalog.pg_roles r ON r.oid = w.principal AND r.rolname = w.role_name
 WHERE w.protocol >= ?`, WriterProtocol).Scan(&registered).Error; err != nil {
		return err
	}
	if err := tx.Raw(`SELECT minimum_protocol >= ? AS raised, coalesce((SELECT bool_and(has_table_privilege(r.oid, t.name, 'SELECT'))
  FROM pg_catalog.pg_roles r, unnest(ARRAY[?, ?]) t(name) WHERE r.rolname = ?), false) AS reads
 FROM `+floor+" WHERE singleton", WriterFloorProtocol, floor, gens, purge).Scan(&have).Error; err != nil {
		return err
	}
	changed := false
	for _, login := range []string{own, purge} {
		if slices.Contains(registered, login) {
			continue
		}
		if err := f.Register(tx.Statement.Context, tx, login, int64(WriterProtocol)); err != nil {
			return err
		}
		changed = true
	}
	if !have.Raised {
		generation, err := f.Generation(tx.Statement.Context, tx)
		if err != nil {
			return err
		}
		if err := f.raiseIn(tx, WriterRaise{Protocol: WriterFloorProtocol, ExpectedGeneration: generation}); err != nil {
			return err
		}
		changed = true
	}
	if !have.Reads {
		if err := tx.Exec("GRANT SELECT ON " + floor + ", " + gens + " TO " + rdb.QuoteIdentifier(purge)).Error; err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return f.Check(tx)
}

// AfterMigrations is Ensure for rdb.RdbManager.AfterMigrations. A refusal does not stop the service:
// the floor stays where it was, and readiness reports WRITER_FLOOR_NOT_RAISED, so no tenant can start
// to enforce claims.
func (f WriterFloor) AfterMigrations(instance string) func(context.Context, *gorm.DB) {
	return func(ctx context.Context, db *gorm.DB) {
		if db.Dialector.Name() != "postgres" {
			return
		}
		if err := f.Ensure(ctx, db, instance); err != nil {
			log.Error().Err(err).Str("area", f.Schema).Msg("The control writer floor was not raised. The service runs as before, and no tenant can start to enforce claims (WRITER_FLOOR_NOT_RAISED). The next start tries again.")
		}
	}
}
