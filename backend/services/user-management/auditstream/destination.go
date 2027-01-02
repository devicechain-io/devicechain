// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func instanceScope(ctx context.Context) bool {
	_, tenant := core.TenantFromContext(ctx)
	return !tenant && core.IsSystemContext(ctx)
}

// Manager uses the instance pool and its existing envelope store.
type Manager struct {
	DB    *gorm.DB
	Store secrets.SecretStore
}

type Destination struct {
	URL           string
	Addresses     []string
	IncludeActors bool
}

var (
	ErrStale   = errors.New("audit destination revision unavailable")
	ErrBacklog = errors.New("pause and drain audit work before rebinding")
)

func (d Destination) guard() (*egress.Guard, error) {
	// Use the shared exclusion ranges even for operator-approved private networks.
	prefixes, err := egress.ParseDevPrefixes(d.Addresses)
	if err != nil || len(prefixes) == 0 {
		return nil, ErrDestination
	}
	host, err := destinationHost(d.URL)
	if err != nil {
		return nil, err
	}
	guard := egress.NewGuard(prefixes)
	// Listed normalizes mapped addresses. Reject that spelling before dialing.
	if addr, err := netip.ParseAddr(host); err == nil && (addr.Is4In6() || !guard.Listed(addr)) {
		return nil, ErrDestination
	}
	return guard, nil
}

// Bind replaces the entire approval and issues a fresh key. No signing key
// follows a change of receiver. Revision zero denotes first provisioning.
func (m Manager) Bind(ctx context.Context, revision int64, d Destination) (string, error) {
	if _, err := d.guard(); err != nil {
		return "", err
	}
	return m.install(ctx, revision, &d)
}

// Claim the expected revision before reading the queue or touching either
// slot. Pause drains journal writers before publishing stopped_at, so the
// following statement sees their pending IDs even after a lock wait.
func (m Manager) edit(ctx context.Context, revision int64, operation string, d *Destination, change func(secrets.SecretStore, bool) error) error {
	if !instanceScope(ctx) {
		return ErrDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return m.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize key changes with the probe's success stamp before clearing it.
		var tested bool
		if d == nil {
			err := tx.Model(&deliveryState{}).Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("COALESCE(tested_revision = revision, false)").
				Where("singleton AND revision = ?", revision).Row().Scan(&tested)
			if err != nil {
				return ErrStale
			}
		}
		claim := tx.Exec(`UPDATE audit_stream_state SET revision = revision + 1,
			tested_revision = NULL, generation = generation + 1
			WHERE singleton AND revision = ? AND (revision > 0 OR ?)`, revision, d != nil)
		if claim.Error != nil || claim.RowsAffected != 1 {
			return ErrStale
		}
		if d != nil {
			var busy bool
			err := tx.Raw(`SELECT (started_at IS NOT NULL AND stopped_at IS NULL)
				OR batch_ids IS NOT NULL OR EXISTS (SELECT 1 FROM audit_stream_pending)
				FROM audit_stream_state WHERE singleton`).Row().Scan(&busy)
			if err != nil || busy {
				return ErrBacklog
			}
			raw, err := json.Marshal(d)
			if err != nil || tx.Exec("UPDATE audit_stream_state SET destination = ? WHERE singleton", string(raw)).Error != nil {
				return ErrDestination
			}
		}
		store, err := secrets.BindTx(m.Store, tx)
		if err != nil || change(store, tested) != nil {
			return ErrSigning
		}
		return recordControl(tx, operation, 1)
	})
}

// Test sends no journal data. Release the snapshot before dialing and only
// record success if the entire binding (including both keys) is still current.
func (m Manager) Test(ctx context.Context, revision int64) error {
	return m.probe(ctx, revision, NewSender)
}

func (m Manager) probe(ctx context.Context, revision int64, sender func(*egress.Guard) *Sender) error {
	if !instanceScope(ctx) {
		return ErrDestination
	}
	var d Destination
	var keys []string
	err := rdb.ReadSnapshotDB(ctx, m.DB, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		var raw string
		err := tx.Raw("SELECT destination FROM audit_stream_state WHERE singleton AND revision = ? AND revision > 0", revision).Row().Scan(&raw)
		if err != nil || json.Unmarshal([]byte(raw), &d) != nil {
			return ErrStale
		}
		keys, err = m.readSlots(tx)
		return err
	})
	if err != nil {
		return err
	}
	guard, err := d.guard()
	if err != nil {
		return err
	}
	body, err := json.Marshal(newEnvelope("test"))
	if err != nil {
		return ErrBatch
	}
	// A receiver that still trusts only the previous key must refuse this test.
	if err := sender(guard).SendAttempt(ctx, d.URL, keys[:1], "test-"+uuid.NewString(), body); err != nil {
		return err
	}
	return m.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		save := tx.Exec("UPDATE audit_stream_state SET tested_revision = revision WHERE singleton AND revision = ?", revision)
		if save.Error != nil || save.RowsAffected != 1 {
			return ErrStale
		}
		return recordControl(tx, "audit_stream_test", 1)
	})
}

// Bind both slot reads to the snapshot's connection, including on the worker pool.
func (m Manager) readSlots(tx *gorm.DB) ([]string, error) {
	store, err := secrets.BindTx(m.Store, tx)
	if err != nil {
		return nil, ErrSigning
	}
	return signingSlots(tx.Statement.Context, store)
}
