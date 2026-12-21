// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// ExactRelease reports whether the database is exactly one release: its
// ledger records precisely that release's migration IDs, no fewer and no
// unknown ones, and the runtime login holds that release's stamped grant
// manifest with nothing extra. dcctl's upgrade ledger asks this of both the
// identity and the Fleet database, for the target and for the qualified
// source. The serving pods' own check is additive, so a later release's IDs
// pass there; they must never pass here.
func ExactRelease(ctx context.Context, db *gorm.DB, area string, migrations []*gormigrate.Migration, grants []rdb.Grant) bool {
	if rdb.VerifyMigrationChain(ctx, db, area, migrations, true) != nil {
		return false
	}
	report, err := rdb.VerifyRuntimePrivileges(ctx, db, area, grants)
	return err == nil && report.StampMatched && len(report.Extras) == 0
}

// VerifyUpgradeAdoption runs the normal read-only isolation proof against
// the exact grant manifest of the qualified source before migration.
// Only dcctl supplies this build-time manifest, never a plan or Secret.
func (d InstallDatabases) VerifyUpgradeAdoption(ctx context.Context, project, key string, source []rdb.Grant) DatabaseReport {
	return d.run(ctx, Prepared, &adoptionCheck{project: project, key: key, grants: source})
}
