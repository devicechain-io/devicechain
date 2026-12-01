// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import "github.com/prometheus/client_golang/prometheus"

// CallsForTest is the call counter, for the external tests.
func CallsForTest() *prometheus.CounterVec { return calls }
