// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// finishShard visits one page on a tick. After closing admission and draining,
// shutdown (nil cursor) repeats from the beginning until the inventory is empty.
// This includes RESERVED, which checkShadowDispatches does not yet count.
func (api *Api) finishShard(ctx context.Context, group int, db *gorm.DB, after *string) error {
	discovery := rdb.RdbManager{Database: db}
	boot := api.shadow.boot
	if boot.BootID == "" || boot.PodUID == "" {
		return errControlDeferred
	}
	for {
		tenants, err := discovery.TenantsWithMatching(ctx, &dispatchReservation{}, func(q *gorm.DB) *gorm.DB {
			q = unresolvedStates(q).Where("attempt::jsonb #>> '{Holder,BootID}' = ?", boot.BootID)
			if after != nil {
				q = q.Where("tenant_id > ?", *after)
			}
			return q.Limit(dispatchFloorPage)
		})
		if err != nil || len(tenants) == 0 {
			if after != nil {
				*after = ""
			}
			return err
		}
		_, err = core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
			if after != nil {
				*after = tenant
			}
			if placement := api.RDB.EvidencePlacementOf(ctx); !placement.Known || placement.Group != group {
				return errControlDeferred
			}
			return api.finishTenant(ctx, tenant)
		})
		if err != nil || after != nil {
			return err
		}
	}
}

func (api *Api) finishTenant(ctx context.Context, tenant string) error {
	s := api.shadow
	if api.Dispatch == nil {
		return errControlDeferred
	}
	// Capture immutable attempt addresses BEFORE checking the wire. No DB
	// connection or transaction spans a barrier flush.
	var rows []dispatchReservation
	err := unresolved(api.RDB.DB(ctx), tenant).Where("attempt::jsonb #>> '{Holder,BootID}' = ?", s.boot.BootID).
		Order("incarnation, command_id, request_id").Limit(h.MaxPerTenant).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return err
	}
	proof, err := s.ownDrain(ctx, rows)
	if err != nil {
		return err
	}
	_, err = api.Dispatch.endDispatches(ctx, rows[0].receiptBinding(), proof)
	return err
}

// ownDrain is a local audit digest, not a signed statement. It says nothing
// about another connection, another process or a later reservation.
func (s *shadowSender) ownDrain(ctx context.Context, rows []dispatchReservation) (stoppedBoot, error) {
	if len(rows) == 0 || s.boot.BootID == "" || s.boot.PodUID == "" {
		return stoppedBoot{}, errControlDeferred
	}
	first := rows[0]
	c, ok := s.tenants.Load(first.TenantId)
	if !ok {
		return stoppedBoot{}, unresolvedBoot(s.boot.BootID)
	}
	p := h.Producer{BootID: s.boot.BootID, PodUID: s.boot.PodUID, Workload: shadowBrokerWorkload}
	if first.Attempt.Holder.Workload != shadowBrokerWorkload {
		p.Workload, p.KeyID = siteWorkload(h.SiteMQTT), s.keyID
		if p.KeyID == "" {
			return stoppedBoot{}, errControlDeferred
		}
	}
	ids := make([][]any, 0, len(rows))
	for _, r := range rows {
		holder := r.Attempt.Holder
		if holder.Workload != p.Workload || holder.BootID != p.BootID || holder.PodUID != p.PodUID || holder.KeyID != p.KeyID ||
			r.Incarnation != first.Incarnation || r.TenantId != first.TenantId {
			continue
		}
		ids = append(ids, []any{r.RequestID, r.ReservationID})
	}
	if len(ids) == 0 {
		return stoppedBoot{}, errControlDeferred
	}
	if err := s.drained(ctx, c.(*shadowCount)); err != nil {
		return stoppedBoot{}, err
	}
	data, err := json.Marshal([]any{"own process, senders drained", p.Workload, p.BootID, p.PodUID, p.KeyID, first.TenantId, first.Incarnation, ids})
	digest := sha256.Sum256(data)
	if err != nil || digest == (h.Digest{}) {
		return stoppedBoot{}, errors.Join(errControlDeferred, err)
	}
	return stoppedBoot{holder: p, digest: digest, attempts: ids}, nil
}
