// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Only reader activation consumes the fifth operator input. Use the same
// password floor and independence as providerPlan.connections.
func (r *providerRun) observerConnection() (*providerConnection, error) {
	pass := string(r.inputs["fleet-observer"])
	if len(pass) < 16 || pass == r.um.ownerPass || pass == r.um.runtimePass ||
		pass == r.fleet.ownerPass || pass == r.fleet.runtimePass {
		return nil, errCustody
	}
	d := *r.fleet
	d.db, d.app = nil, nil
	d.runtime, d.runtimePass = provider.ObserverRole(d.Database), pass
	return &d, nil
}

// provisionObserver is called under the settled install lease after custody
// and CA checks. Return the verified DSN only for the private reader Secret.
// A lost commit reply is safe to retry against the same DBA-created role.
func (r *providerRun) provisionObserver(ctx context.Context) (string, error) {
	d, err := r.observerConnection()
	if err != nil || r.s.install == nil || r.s.beforeWrite(ctx) != nil {
		return "", errCustody
	}
	defer d.close()
	if d.connect(ctx) != nil || d.preflight(false, false) != nil {
		return "", errProviderDB
	}
	owner := rdb.RdbManager{Database: d.db}
	key := rdb.AdvisoryLockKey(rdb.MigrationTableName(d.area))
	err = owner.WithAdvisoryLock(ctx, key, func(ctx context.Context) error {
		return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := r.s.beforeWrite(ctx); err != nil {
				return err
			}
			if err := provider.ApplyObserverGrants(ctx, tx, d.Database); err != nil {
				return err
			}
			return r.s.beforeWrite(ctx)
		})
	})
	if err != nil || provider.VerifyObserverDatabase(ctx, d.app) != nil {
		return "", errProviderDB
	}
	return d.dsn(true), nil
}
