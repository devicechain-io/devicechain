// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import "errors"

// RequireReplayActivation is the shared startup decision for replay and its
// live reading quota control path. Activation requires per-tenant coverage of
// every ingest path. Unbound HTTP, integrations, unasserted capture, raw
// uplinks, and external MQTT block replay for the affected tenant.
func RequireReplayActivation() error {
	return errors.New("failed-event replay requires the shared live publisher rollout fence")
}
