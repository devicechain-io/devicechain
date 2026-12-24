// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// DispatchRecovery supplies the local owner authority and the reconciler's
// credential and evidence provider before dispatch workers start.
type DispatchRecovery struct {
	Authority DispatchAuthority
	Evidence  DispatchRecoveryEvidence
}

type DispatchRecoveryEvidence interface {
	SignQuery(context.Context, h.AttemptQuery) (h.Envelope[h.AttemptQuery], error)
	// Resolve verifies the signed answers and independently obtains delivery
	// and holder-stop evidence. Return nil until both proofs are available.
	// Both provider methods must respect the context's attempt budget.
	Resolve(context.Context, h.Envelope[h.Status], h.Envelope[h.BeginReview]) (*h.Envelope[h.Reconciliation], error)
}

func recoverableDispatches(db *gorm.DB) *gorm.DB {
	return db.Where("state IN ('IN_FLIGHT','UNKNOWN') AND start_before <= ?", rdb.WallNowExpr(db, time.Now))
}

func (s *DispatchStore) recoverDispatchTurn(ctx context.Context, discovery *rdb.RdbManager, evidence DispatchRecoveryEvidence, after *string) {
	read, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	tenants, err := discovery.TenantsWithMatching(read, &dispatchReservation{}, func(db *gorm.DB) *gorm.DB {
		return recoverableDispatches(db).Where("tenant_id > ?", *after).Limit(dispatchFloorPage)
	})
	cancel()
	if err == nil {
		// Each shard advances independently. One blocked tenant can occupy
		// only one of the two lanes, and a turn never pins a connection while
		// asking the evidence provider.
		_, err = core.ForEachTenantN(ctx, tenants, 2, func(ctx context.Context, tenant string) error {
			return s.recoverTenantDispatch(ctx, evidence, tenant)
		})
		if len(tenants) < dispatchFloorPage {
			*after = ""
		} else {
			*after = tenants[len(tenants)-1]
		}
	}
	if err != nil && ctx.Err() == nil {
		log.Warn().Err(err).Msg("Dispatch recovery turn incomplete")
	}
}

func (s *DispatchStore) recoverTenantDispatch(ctx context.Context, evidence DispatchRecoveryEvidence, tenant string) error {
	read, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	var rows []dispatchReservation
	err := recoverableDispatches(s.API.RDB.DB(read)).Select("attempt").
		Where("tenant_id = ?", tenant).Order("sequence, request_id").Limit(h.MaxUnresolvedAttempts).Find(&rows).Error
	cancel()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attempt, cancel := context.WithTimeout(ctx, min(s.API.evidenceCallTimeout(), dispatchFloorInterval))
		err = errors.Join(err, s.recoverDispatchAttempt(attempt, evidence, r.Attempt.Request.Binding))
		cancel()
	}
	return err
}

func (s *DispatchStore) recoverDispatchAttempt(ctx context.Context, evidence DispatchRecoveryEvidence, b h.Binding) error {
	q := h.AttemptQuery{Binding: b, Nonce: uuid.NewString()}
	signed, err := evidence.SignQuery(ctx, q)
	if err != nil || signed.Body != q {
		return errors.Join(errControlDeferred, err)
	}
	status, err := s.InspectAttempt(ctx, signed)
	if err != nil || !status.Body.Answers(q) {
		return errors.Join(errControlDeferred, err)
	}
	if status.Body.State != h.InFlight && status.Body.State != h.Unknown {
		return nil
	}
	begin, err := s.ReviewBegin(ctx, signed)
	if err != nil || !begin.Body.Answers(q) {
		return errors.Join(errControlDeferred, err)
	}
	report, err := evidence.Resolve(ctx, status, begin)
	if err != nil || report == nil {
		return err
	}
	if !sameAttempt(report.Body.Attempt, status.Body.Attempt) {
		return errControlDeferred
	}
	_, err = s.ReconcileAttempt(ctx, *report)
	return err
}
