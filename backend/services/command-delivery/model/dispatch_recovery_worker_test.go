// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type recoveryTurnEvidence struct {
	stalled chan context.Context
	healthy chan h.Attempt
}

func (e recoveryTurnEvidence) SignQuery(ctx context.Context, q h.AttemptQuery) (h.Envelope[h.AttemptQuery], error) {
	tenant, _ := core.TenantFromContext(ctx)
	if tenant != q.Binding.Activation.Tenant || core.IsSystemContext(ctx) {
		return h.Envelope[h.AttemptQuery]{}, errors.New("query escaped its tenant turn")
	}
	if tenant == "aaa" {
		e.stalled <- ctx
		<-ctx.Done()
		return h.Envelope[h.AttemptQuery]{}, ctx.Err()
	}
	return h.Envelope[h.AttemptQuery]{
		Body: q, Certificate: h.Certification{Producer: h.Producer{Workload: h.WorkloadReconciler, BootID: "successor"}},
	}, nil
}

func (e recoveryTurnEvidence) Resolve(ctx context.Context, status h.Envelope[h.Status], begin h.Envelope[h.BeginReview]) (*h.Envelope[h.Reconciliation], error) {
	select {
	case stalled := <-e.stalled:
		if stalled.Err() != nil || begin.Body.Attempts[0] != status.Body.Attempt {
			return nil, errors.New("healthy tenant waited for the stalled turn or reviewed another attempt")
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	e.healthy <- status.Body.Attempt
	report := reconciled(status.Body.Attempt, h.ConfirmedHandoff)
	return &report, nil
}

func TestDispatchRecoveryTurnSettlesWhileAnotherTenantStalls(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	wireCalls := 0
	require.NoError(t, right.Consume(func(time.Time) error { wireCalls++; return nil }))
	a := send.Body.Attempts[0]
	row, err := storedAttempt(f.db, a.Request.Binding)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&row).Update("start_before", time.Now().Add(-time.Second)).Error)
	row.TenantId, row.RequestID = "aaa", uuid.NewString()
	row.Attempt.Request.Binding.Activation.Tenant, row.Attempt.Request.Binding.RequestID = row.TenantId, row.RequestID
	row.StartBefore = time.Now().Add(-time.Second)
	require.NoError(t, f.API.RDB.DB(core.WithTenant(t.Context(), "aaa")).Create(&row).Error)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	evidence := recoveryTurnEvidence{stalled: make(chan context.Context, 1), healthy: make(chan h.Attempt, 1)}
	var after string
	f.recoverDispatchTurn(ctx, f.API.RDB, evidence, &after)
	require.Len(t, evidence.healthy, 1)
	require.Equal(t, a, <-evidence.healthy)
	row, err = storedAttempt(f.db, a.Request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.HandedOff, row.State)
	require.Equal(t, 1, wireCalls)
}
