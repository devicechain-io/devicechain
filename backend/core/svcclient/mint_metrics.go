// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"slices"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Count completed shared mint operations, not callers waiting on singleflight or
// cache hits. Fixed results avoid labels containing identities, tenants or URLs.
// Seed both so an increase can observe the first failure after an initial scrape.
var serviceTokenMints = newMintCounter(prometheus.DefaultRegisterer)

// New seeds both outcomes for each caller and literal grant set it constructs.
var serviceTokenGrantMints = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "devicechain", Subsystem: "svcclient",
	Name: "service_token_grant_mints_total",
	Help: "Completed service-token mint operations, by caller, requested grant set and result (ok or error).",
}, []string{"caller", "grant", "result"})

func mintGrantLabel(authorities []string) string {
	return strings.Join(slices.Sorted(slices.Values(authorities)), ",")
}

func newMintCounter(reg prometheus.Registerer) *prometheus.CounterVec {
	c := promauto.With(reg).NewCounterVec(prometheus.CounterOpts{
		Namespace: "devicechain", Subsystem: "svcclient",
		Name: "service_token_mints_total",
		Help: "Completed shared service-token mint operations, by result (ok or error); excludes cache hits and pre-mint refusals.",
	}, []string{"result"})
	for _, result := range []string{"ok", "error"} {
		c.WithLabelValues(result)
	}
	return c
}
