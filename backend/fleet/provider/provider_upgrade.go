// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// VerifyUpgradeAdoption runs the normal read-only isolation proof against
// the exact grant manifest of the qualified source before migration.
// Only dcctl supplies this build-time manifest, never a plan or Secret.
func (d InstallDatabases) VerifyUpgradeAdoption(ctx context.Context, project, key string, source []rdb.Grant) DatabaseReport {
	return d.run(ctx, Prepared, &adoptionCheck{project: project, key: key, grants: source})
}
