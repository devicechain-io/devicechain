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
)

// The holder and transport of a SHADOW broker publish, which names no site.
const (
	shadowBrokerWorkload              = "shadow-command-publisher"
	shadowBrokerTransport h.Transport = "nats"
)

type shadowDispatchKey struct{}

type shadowDispatch struct {
	api  *Api
	boot controljournal.ShadowBoot
}

// Take the registry lock before the command lock. Clearance must see
// every committed begin, and a boot whose row is gone cannot begin again.
func (s shadowDispatch) lock(tx *gorm.DB) error {
	if err := checkUndecided(tx, s.boot.BootID); err != nil {
		return err
	}
	return tx.Select("boot_id").Where("boot_id = ?", s.boot.BootID).Take(&shadowBoot{}).Error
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
			Request:   h.ReserveRequest{CommandToken: cmd.Token, Transport: shadowBrokerTransport},
			Holder:    h.Producer{Workload: shadowBrokerWorkload, BootID: s.boot.BootID, PodUID: s.boot.PodUID},
			CommandID: cmd.ID, CreatedAt: cmd.CreatedAt, DeviceToken: cmd.DeviceToken, Point: cmd.Name,
			WinningNonce: nonce,
		},
	}
	return tx.Create(&row).Error
}

// SettleShadowPublish does nothing for the ordinary compiled-off send.
//
// A SHADOW publish with no definite answer closes its attempt as HANDED_OFF,
// "may have been sent", and the caller releases the claim as it does for any
// failed publish: the command is sent again, under a new nonce, within the
// publish-failure bound. SHADOW enforces nothing, so a second delivery is the
// lesser harm than a command that is never sent. This is not a confirmed
// delivery: a SHADOW attempt has no signed binding or site, so no status query
// or later reservation can read it. The publish barrier the caller records
// still keeps this process's boot row, and with it a switch to ENFORCE, until
// the first message can no longer arrive. Only a SHADOW attempt of this boot
// matches, as stored: an ENFORCE attempt stays unknown and is never re-sent.
func SettleShadowPublish(ctx context.Context, id uint, nonce string, publishErr error, definitive bool) (open bool, err error) {
	s, track := ctx.Value(shadowDispatchKey{}).(shadowDispatch)
	if !track {
		return false, nil
	}
	next := h.HandedOff
	if publishErr != nil && definitive {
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
			[]h.AttemptState{h.Reserved, h.InFlight, h.Unknown}).Count(&n).Error
	if err != nil {
		return errors.Join(errControlDeferred, err)
	}
	if n != 0 {
		return unresolvedBoot(boot)
	}
	return nil
}
