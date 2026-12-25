// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/handoff"
	"gorm.io/gorm"
)

// ErrSendsOpen is returned while a tenant under deletion has a command send
// that has not ended.
var ErrSendsOpen = errors.New(handoff.PurgeHeldReason)

// CloseDeliveryForDeletion runs before a tenant's write fence is planted in
// command-delivery. It commits a delivery hold, so that no new send starts, and
// returns ErrSendsOpen until none is open: nothing settles under a fence.
//
// A running command-delivery process ends its own sends, with its own proof. An
// ordinary (SHADOW) send still in flight after 5 minutes is taken as abandoned,
// so it is ended here as "may have been sent". An operator decides every other send
// of a stopped process. Once the fence stands there is nothing to close, and the
// hold could not be written.
//
// owner runs inside the transaction, refuses a tenant that is not being deleted
// and returns its incarnation.
func CloseDeliveryForDeletion(db *gorm.DB, tenant string, owner func(*gorm.DB) (uint, error)) error {
	var open int64
	var sample []string
	err := db.Transaction(func(tx *gorm.DB) error {
		incarnation, err := owner(tx)
		if err != nil {
			return err
		}
		var fenced int64
		if err := tx.Raw(`SELECT count(*) FROM "command-delivery".purged_tenants
 WHERE token = ? AND completed_at IS NULL`, tenant).Scan(&fenced).Error; err != nil || fenced != 0 {
			return err
		}
		// Exclusive, in the lock queue: every send that read "no hold" commits
		// first, and a stream of new ones cannot overtake this request. The
		// wait is short, and the next pass asks again.
		if err := tx.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
			return err
		}
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error; err != nil {
			return err
		}
		// No activation is behind this hold. The hash says so, and no owner
		// release matches it. An open hold of an activation already closes
		// delivery and is left as it is.
		hash := sha256.Sum256(fmt.Appendf(nil, "tenant deletion\x00%s\x00%d", tenant, incarnation))
		if err := tx.Exec(`INSERT INTO "command-delivery".control_delivery_holds AS h
 (tenant_id, incarnation, epoch, binding_hash) VALUES (?, ?, 1, ?)
 ON CONFLICT (tenant_id) DO UPDATE SET incarnation = excluded.incarnation, epoch = excluded.epoch,
 binding_hash = excluded.binding_hash, returned_epoch = NULL WHERE h.returned_epoch IS NOT NULL`,
			tenant, incarnation, hash[:]).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE "command-delivery".command_dispatch_reservations SET state = ?
 WHERE tenant_id = ? AND state = ? AND attempt::jsonb #>> '{Holder,Workload}' = ?
 AND start_before < clock_timestamp() - interval '5 minutes'`,
			handoff.HandedOff, tenant, handoff.InFlight, handoff.ShadowBrokerWorkload).Error; err != nil {
			return err
		}
		var rows []struct {
			CommandID uint
			State     string
			Total     int64
		}
		if err := tx.Raw(`SELECT command_id, state, count(*) OVER () AS total
 FROM "command-delivery".command_dispatch_reservations
 WHERE tenant_id = ? AND state IN ? ORDER BY command_id LIMIT 3`,
			tenant, []handoff.AttemptState{handoff.Reserved, handoff.InFlight, handoff.Unknown}).Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			open = r.Total
			sample = append(sample, fmt.Sprintf("command %d %s", r.CommandID, r.State))
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil || open == 0 {
		return err
	}
	return fmt.Errorf("%w: %d command send(s) still open (%s); a running command-delivery ends its own. "+
		"After a stopped one, ordinary sends end 5 minutes after they began, and an operator decides those under enforcement", ErrSendsOpen, open, strings.Join(sample, ", "))
}
