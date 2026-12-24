// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// BrokerBinding addresses a new local MQTT reservation. ReserveDispatch
// revalidates these coordinates under the gate lock before it permits a send.
func (s *DispatchStore) BrokerBinding(ctx context.Context) (h.Binding, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || !s.API.checksControl() {
		return h.Binding{}, errControlDeferred
	}
	var g dispatchGate
	if err := s.API.RDB.DB(ctx).Where("tenant_id = ?", tenant).Take(&g).Error; err != nil {
		return h.Binding{}, err
	}
	return g.binding(""), nil
}

// BrokerSettlementOutbox uses the local reservation store as its durable
// destination. The authenticated receipt and its effect commit together,
// before ReservationClient asks for a signed status. A lost status reply
// leaves the exact receipt available in the existing handoff history.
type BrokerSettlementOutbox struct{ Store *DispatchStore }

var _ cmddownlink.SettlementOutbox = BrokerSettlementOutbox{}

func (o BrokerSettlementOutbox) Save(ctx context.Context, in h.Envelope[h.Settlement]) error {
	req := in.Body.Attempt.Request
	if req.Site != h.SiteMQTT || req.Transport != h.MQTT || in.Body.Rejected {
		return errControlDeferred
	}
	// Retain the exact signed receipt across transient failures, including a
	// lost commit reply. The caller supplies the settlement deadline.
	var result error
	retryErr := core.RetryInfraConnect(ctx, "broker dispatch settlement", func(ctx context.Context) error {
		result = o.Store.settle(ctx, in, nil)
		if rdb.IsConnectionFailure(result) || rdb.IsLockContention(result) ||
			rdb.IsStatementCanceled(result) || rdb.IsStoreRefusingWrites(result) {
			return result
		}
		return nil
	})
	if retryErr != nil {
		return retryErr
	}
	return result
}

// Complete leaves the receipt in the owner's history for exact replay.
func (BrokerSettlementOutbox) Complete(context.Context, h.Envelope[h.Settlement]) error { return nil }
