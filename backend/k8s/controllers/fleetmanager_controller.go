// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"

	dcv1alpha1 "github.com/devicechain-io/dc-k8s/api/v1alpha1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type fleetManagerObserver struct {
	reader client.Reader
}

func (r fleetManagerObserver) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var fleet dcv1alpha1.FleetManager
	if err := r.reader.Get(ctx, req.NamespacedName, &fleet); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	ctrl.LoggerFrom(ctx).Info("observed Preview FleetManager", "namespace", fleet.Spec.Namespace, "generation", fleet.Generation)
	return ctrl.Result{}, nil
}

func SetupFleetManagerObserver(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&dcv1alpha1.FleetManager{}).
		Complete(fleetManagerObserver{reader: mgr.GetClient()})
}
