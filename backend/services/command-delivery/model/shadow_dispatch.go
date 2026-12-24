// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const shadowBrokerWorkload = "shadow-command-publisher"

type shadowDispatchKey struct{}

type shadowDispatch struct {
	api  *Api
	boot controljournal.ShadowBoot
}

// Take the registry lock before the command lock. Clearance must see
// every committed begin, and a boot whose row is gone cannot begin again.
func (s shadowDispatch) lock(tx *gorm.DB) error {
	var boot shadowBoot
	return tx.Select("boot_id").Clauses(clause.Locking{Strength: "SHARE"}).
		Where("boot_id = ?", s.boot.BootID).Take(&boot).Error
}

// Use the same unresolved state and database guards as a reserved dispatch.
// SHADOW has no signed activation or gate sequence. Its local address uses
// the dispatch nonce and the fence epoch, and deliberately has no signed
// Binding, so it cannot be spent or settled as a reservation.
func (s shadowDispatch) record(tx *gorm.DB, cmd *Command, nonce string) error {
	now, err := rdb.WallNow(tx, nil)
	if err != nil {
		return err
	}
	inc, err := controljournal.EvidenceIncarnation(tx, cmd.TenantId, now)
	if err != nil || !inc.Known {
		return errors.Join(errControlDeferred, err)
	}
	epoch := dispatchEpoch(cmd.TenantId, rdb.EvidencePlacement{}, inc).epoch
	row := dispatchReservation{
		TenantId: cmd.TenantId, Incarnation: uint(epoch + 1), Sequence: 1,
		RequestID: nonce, ReservationID: uuid.NewString(), WinningNonce: nonce,
		CommandID: cmd.ID, Device: cmd.DeviceToken, StartBefore: now, State: h.InFlight,
		Attempt: h.Attempt{
			Request:   h.ReserveRequest{CommandToken: cmd.Token, Transport: h.Transport("nats")},
			Holder:    h.Producer{Workload: shadowBrokerWorkload, BootID: s.boot.BootID, PodUID: s.boot.PodUID},
			CommandID: cmd.ID, CreatedAt: cmd.CreatedAt, DeviceToken: cmd.DeviceToken, Point: cmd.Name,
			WinningNonce: nonce,
		},
	}
	return tx.Create(&row).Error
}

// SettleShadowPublish does nothing for the ordinary compiled-off send.
// A PONG or an empty census cannot tell whether this write reached NATS.
// Skip ReleaseClaim. Recovery can spend the attempt once its holder has
// stopped, with delivery unknown and no resend.
func SettleShadowPublish(ctx context.Context, id uint, nonce string, publishErr error, definitive bool) (open bool, err error) {
	s, track := ctx.Value(shadowDispatchKey{}).(shadowDispatch)
	if !track {
		return false, nil
	}
	if publishErr != nil && !definitive {
		return true, nil
	}
	next := h.HandedOff
	if publishErr != nil {
		next = h.NotSent
	}
	res := s.api.RDB.DB(ctx).Model(&dispatchReservation{}).
		Where("command_id = ? AND request_id = ? AND winning_nonce = ? AND state = ?", id, nonce, nonce, h.InFlight).
		Where("attempt::jsonb #>> '{Holder,Workload}' = ? AND attempt::jsonb #>> '{Holder,BootID}' = ?", shadowBrokerWorkload, s.boot.BootID).
		Update("state", next)
	if res.Error != nil || res.RowsAffected != 1 {
		return true, errors.Join(errControlDeferred, res.Error)
	}
	return false, nil
}

func checkShadowDispatches(db *gorm.DB, boot string) error {
	// Like the boot registry, this inventory covers every tenant on its store.
	var n int64
	err := db.Model(&shadowBoot{}).Where("boot_id = ?", boot).
		Where("EXISTS (SELECT 1 FROM command_dispatch_reservations a WHERE a.state IN ? "+
			"AND a.attempt::jsonb #>> '{Holder,BootID}' = command_shadow_boots.boot_id)",
			[]h.AttemptState{h.InFlight, h.Unknown}).Count(&n).Error
	if err != nil {
		return errors.Join(errControlDeferred, err)
	}
	if n != 0 {
		return unresolvedBoot(boot)
	}
	return nil
}
