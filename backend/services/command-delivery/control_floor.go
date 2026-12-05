// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

var controlFloorReader messaging.MessageReader

func startControlFloorFacts(ctx context.Context, reader messaging.MessageReader) func() {
	if reader == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		messaging.RunConsumer(ctx, reader, core.NewReadPacer(Microservice, "control-claim-heads"), func(msg messaging.Message) bool {
			tenantCtx, tenant, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
			var fact control.ClaimFloor
			if !ok || json.Unmarshal(msg.Value, &fact) != nil || !fact.Valid() || fact.Tenant != tenant {
				msg.Ack()
				return true
			}
			place := Api.RDB.EvidencePlacementOf(tenantCtx)
			if place.Group != fact.Group || place.Generation != fact.Placement {
				msg.Ack()
				return true
			}
			budget, stop := context.WithTimeout(tenantCtx, 250*time.Millisecond)
			defer stop()
			// The corrective pass owns recovery after a lost fact or a
			// bounded number of redeliveries.
			if err := Api.ObserveControlFloor(budget, fact); err == nil {
				msg.Ack()
			}
			return true
		})
	}()
	return func() {
		cancel()
		<-done
	}
}
