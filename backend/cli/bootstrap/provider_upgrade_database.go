// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Use the same owner manager, migration lock, transaction and commit
// fence as bootstrap. Never claim a pending marker or run a seed here.
func (r *providerRollout) upgradeDatabase(ctx context.Context, index int, migrate bool) error {
	run, _, _, err := r.custody(ctx)
	if err != nil {
		return err
	}
	d := []*providerConnection{run.um, run.fleet}[index]
	defer d.close()
	if d.connect(ctx) != nil || d.preflight(false, false) != nil {
		return errProviderDB
	}
	manager := d.migrationManager(providerSecrets{install: r.fence})
	ready, err := r.upgradeContract(ctx, d, manager, index)
	if err != nil {
		return err
	}
	// A committed owner transaction is authoritative even when its reply
	// and the following receipt update were both lost.
	if ready {
		return nil
	}
	if !migrate || r.guard(ctx) != nil || manager.RunMigrate(ctx) != nil {
		return errors.New("provider owner migration failed. Check database roles and retry with the same request")
	}
	if ready, err = r.upgradeContract(ctx, d, manager, index); err != nil || !ready {
		return errProviderDB
	}
	return nil
}

// Record precisely the target-only migration IDs (identity has a separate
// provider tail) and the old manifest when a qualification changes grants.
// Empty means the source and target have the same requirements.
type providerUpgradeSchema struct {
	added  []string
	grants []rdb.Grant
}

// providerSchemasFromV22 is what this release changed in the two databases since v2.2: identity,
// then fleet. The v2.2.0 to v2.3.0 entry of qualifiedProviderPairs uses it. Until v2.3.0 is
// released, a migration added to either database joins it, here and in hack/provider-upgrade-rig.py.
var providerSchemasFromV22 = [2]providerUpgradeSchema{{added: []string{
	"20270622000101",
	"20270622000102",
	"20270622000201",
	"20270622000202",
	"20270622000203",
	"20270622000204",
	"20270622000205",
}}, {}}

func (r *providerRollout) upgradePreflightDB(ctx context.Context, run *providerRun, key string) (provider.DatabaseReport, error) {
	grants, err := r.releaseContracts(ctx, run)
	if err != nil {
		return provider.DatabaseReport{}, err
	}
	return r.p.installDatabases(run.inputs).VerifyUpgradeAdoption(ctx, r.p.Project, key, grants), nil
}

// With no qualified source, both snapshots must match the target.
func (r *providerRollout) releaseContracts(ctx context.Context, run *providerRun) ([]rdb.Grant, error) {
	var grants []rdb.Grant
	for i, d := range []*providerConnection{run.um, run.fleet} {
		manager := d.migrationManager(run.s)
		ready, err := r.upgradeContract(ctx, d, manager, i)
		if err != nil {
			return nil, err
		}
		if i == 1 {
			grants = manager.RuntimeGrants
			if !ready && r.upgradeSchemas[i].grants != nil {
				grants = r.upgradeSchemas[i].grants
			}
		}
	}
	return grants, nil
}

// Each database is either exactly the target, or still exactly the
// qualified source. A hole in the old ledger never authorizes replay.
func (r *providerRollout) upgradeContract(ctx context.Context, d *providerConnection, m *rdb.RdbManager, index int) (bool, error) {
	ready := false
	err := rdb.ReadSnapshotDB(ctx, d.app, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		snap := tx.Statement.Context
		matches := func(m *rdb.RdbManager) bool {
			return provider.ExactRelease(snap, tx, d.area, m.Migrations, m.RuntimeGrants)
		}
		var err error
		ready, err = r.upgradeLedger(m, index, matches)
		return err
	})
	if errors.Is(err, errProviderDB) && r.source != nil {
		return false, fmt.Errorf("%w. Check that %s has exactly the migrations and runtime grants required by %s", err, d.area, r.source.img.operator.Tag)
	}
	if err != nil {
		return false, errProviderDB
	}
	return ready, nil
}

// upgradeLedger decides from one consistent snapshot, through matches, whether
// a database is exactly the target (ready), still exactly the qualified
// source (not ready, may migrate), or anything else (refused). The source is
// the target's ledger minus precisely the pair's added IDs, with the pair's
// grant manifest when qualification changed it.
func (r *providerRollout) upgradeLedger(m *rdb.RdbManager, index int, matches func(*rdb.RdbManager) bool) (bool, error) {
	if matches(m) {
		return true, nil
	}
	op := r.fence.lifecycle.state.Operation
	if !r.sourceRevision(r.last.Version) || r.source.img.operator.Tag == r.img.operator.Tag ||
		op.Phase != completedPhase && (op.Upgrade == nil || op.Upgrade.Migrated > index) {
		return false, errProviderDB
	}
	source := r.upgradeSchemas[index]
	if len(source.added) == 0 && source.grants == nil {
		return false, errProviderDB // The only eligible ledger already failed the exact check.
	}
	old := &rdb.RdbManager{RuntimeGrants: m.RuntimeGrants}
	for _, step := range m.Migrations {
		if !slices.Contains(source.added, step.ID) {
			old.Migrations = append(old.Migrations, step)
		}
	}
	if source.grants != nil {
		old.RuntimeGrants = source.grants
	}
	if len(old.Migrations)+len(source.added) != len(m.Migrations) || !matches(old) {
		return false, errProviderDB
	}
	return false, nil
}
