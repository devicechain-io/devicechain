// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/core"
)

func wireConfigurationCountRefresh(ms *core.Microservice, store *model.Api, w *wiring) error {
	var observer model.ConfigurationCountObserver
	if w.device != nil {
		observer = seamclient.New(*w.device)
	}
	active := func(ctx context.Context, tenant string) bool {
		return ctx.Err() == nil && w.lifecycle != nil && w.lifecycle.Strict != nil && !w.lifecycle.Strict(tenant)
	}
	pass := func(ctx context.Context) error { return store.RefreshConfigurationCounts(ctx, observer, active) }
	// One observation at a time per pod. The store fences each intent across replicas,
	// and device-management applies its shared heavy-operation and total slot limits.
	configurationCountsRefresh = core.NewPeriodicTask(area, "intent-configuration-counts", 5*time.Second, pass,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("intent_configuration_counts"))
	return configurationCountsRefresh.Initialize(context.Background())
}
