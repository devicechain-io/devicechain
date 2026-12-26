// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/unitswap/unitclient"
	"gorm.io/gorm"
)

// replacementBrokers is the system-account connections, once the callout has opened them. That is
// after the servers that read the boundary have started.
var replacementBrokers atomic.Pointer[issuerPinRuntime]

// replacementBoundary refuses a swap that could not finish here before anything of it is prepared:
// a prepared swap keeps its device closed until it is resumed.
type replacementBoundary struct {
	model.ClaimsReplacement
	owner   *controljournal.OwnerProcess
	updates bool
}

func newReplacementBoundary(api *model.Api, owner *controljournal.OwnerProcess) replacementBoundary {
	var updates svcclient.Seam
	if peer, ok := api.OTAHandoff.(model.FleetOTAPeer); ok {
		updates = peer.Seam
	}
	return replacementBoundary{model.NewClaimsReplacement(api, unitclient.New(owner, updates)), owner, updates.Client != nil}
}

func (r replacementBoundary) Admit(tx *gorm.DB) (control.PolicyStamp, error) {
	if !r.updates {
		return control.PolicyStamp{}, fmt.Errorf("%w: update-management is not installed or its credential is not mounted. "+
			"Without it nothing can close the firmware updates of the old device", unitswap.ErrUnavailable)
	}
	b := replacementBrokers.Load()
	if b == nil {
		return control.PolicyStamp{}, fmt.Errorf("%w: device-management has no system connection to the broker, so it cannot prove that "+
			"the old device is disconnected. It needs the device auth callout, and callout.issuerPinDisabled must be off", unitswap.ErrUnavailable)
	}
	// The observer login exists only on an instance that runs the writer census.
	if b.observer == nil {
		return control.PolicyStamp{}, fmt.Errorf("%w: this instance does not run the writer census, which device replacement needs. "+
			"A platform operator turns it on with claimReadinessCensus.enabled: true in a --values file and dcctl upgrade, "+
			"on Kubernetes 1.30 or newer", unitswap.ErrUnavailable)
	}
	return r.ClaimsReplacement.Admit(tx)
}

func (r replacementBoundary) ClearMQTT(ctx context.Context, b unitswap.Binding, token string, check func(context.Context) error) error {
	brokers := replacementBrokers.Load()
	if brokers == nil {
		return unitswap.ErrUnavailable
	}
	return processor.WithUnitMQTTClearance(r, r.owner.LookBrokers, brokers.observer, brokers.conn, Microservice.InstanceId).
		ClearMQTT(ctx, b, token, check)
}

// ReplacementRecovery asks the owners again for every unacknowledged replacement request. In a build
// without the replacement boundary its first pass only reports a qualified replacement.
var ReplacementRecovery *core.PeriodicTask

const replacementRecoveryInterval = time.Minute

func initReplacementRecovery() error {
	ReplacementRecovery = core.NewPeriodicTask(Microservice.FunctionalArea, "replacement-recovery", replacementRecoveryInterval,
		func(ctx context.Context) error { return Api.RecoverAllReplacements(ctx) },
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("replacement_recovery"), core.WithImmediateFirstPass())
	return ReplacementRecovery.Initialize(context.Background())
}
