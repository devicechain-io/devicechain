// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal registers control writer logins and raises an area's floor.
//
// Pattern: register control writer logins and raise an owner's control writer floor
// Use: WriterFloor.Register, WriterFloor.Raise, WriterFloor.Generation
// Replaces: raising the floor with a bare UPDATE, which the database accepts with a guard that never fires or a login nobody qualified
// Example: backend/services/device-management/schema/control_writer_floor.go ControlWriterFloor
// Not for: routine writes by a serving login, or lowering a floor (nothing can)
// Tags: PostgreSQL, writer admission, floor, registration, upgrade
package controljournal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var (
	// ErrStaleWriterSnapshot: the registrations changed since the operator read them.
	ErrStaleWriterSnapshot = errors.New("the control writer registrations changed since they were read")
	// ErrWriterNotQualified: a registration is not a live, plain login at the protocol.
	ErrWriterNotQualified = errors.New("a registered control writer is not qualified")
	// ErrNoWriters: nobody is registered, so a raise would lock every writer out.
	ErrNoWriters = errors.New("no control writer is registered")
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
	var err error
	for attempt := 0; attempt < writerFloorAttempts; attempt++ {
		if err = f.raiseOnce(ctx, db, req); !rdb.IsLockNotAvailable(err) {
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

func (f WriterFloor) raiseOnce(ctx context.Context, db *gorm.DB, req WriterRaise) error {
	floor, err := f.rel("control_writer_admission")
	if err != nil {
		return err
	}
	gens, _ := f.rel("control_writer_generations")
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
	})
}
