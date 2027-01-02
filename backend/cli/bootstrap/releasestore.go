// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
)

// slimReleases is Helm's release storage for the instance chart, keeping each record under the
// API server's 1 MiB limit on a Secret.
//
// Helm stores the whole chart inside every release record. The instance chart carries its
// Grafana dashboards and README as chart files, and the rendered manifest carries the same
// dashboards again, so with monitoring on a record with the files in it is past the limit and
// the API server refuses the install. The files are an input to rendering and nothing reads
// them back: an upgrade renders the chart in the dcctl binary, a rollback applies the stored
// manifest, and the values readers use the chart's values, which stay. See
// TestEveryProfilesReleaseRecordFitsItsSecret.
type slimReleases struct{ driver.Driver }

func (s slimReleases) Create(key string, rls *release.Release) error {
	return s.Driver.Create(key, withoutChartFiles(rls))
}

func (s slimReleases) Update(key string, rls *release.Release) error {
	return s.Driver.Update(key, withoutChartFiles(rls))
}

// withoutChartFiles is rls as it is stored. The release and its chart are copied, because Helm
// goes on using the ones it handed over.
func withoutChartFiles(rls *release.Release) *release.Release {
	if rls == nil || rls.Chart == nil || rls.Chart.Metadata == nil || rls.Chart.Metadata.Name != helmChartName {
		return rls
	}
	stored, ch := *rls, *rls.Chart
	ch.Files = nil
	stored.Chart = &ch
	return &stored
}

// storeSlimReleases makes cfg, already initialised, write its records through slimReleases.
func storeSlimReleases(cfg *action.Configuration) {
	cfg.Releases.Driver = slimReleases{cfg.Releases.Driver}
}
