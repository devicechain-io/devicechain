// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/react"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
)

type crossingRecorder struct{ store *model.GateCrossingStore }

// NewCrossingRecorder records passages through gates in store.
func NewCrossingRecorder(store *model.GateCrossingStore) react.CrossingSink {
	return crossingRecorder{store}
}

func (r crossingRecorder) RecordCrossing(ctx context.Context, tenant, device string, c runtime.GateCrossing) error {
	return r.store.Record(ctx, model.GateCrossing{Tenant: tenant, GateToken: c.Gate, DeviceToken: device,
		CrossedAt: c.At.UTC(), Direction: string(c.Direction), Side: c.Side, Up: c.Up, Speed: c.Speed, GapMillis: c.GapMillis})
}

// NewGateCrossingSweep removes passages past model.GateCrossingRetention, hourly.
func NewGateCrossingSweep(ms *core.Microservice, store *model.GateCrossingStore) *core.PeriodicTask {
	return core.NewPeriodicTask(ms.FunctionalArea, "gate-crossing-sweep", time.Hour, store.SweepExpired,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("gate_crossing_sweep"))
}
