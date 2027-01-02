// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"
)

type MeasurementKey struct {
	OccurredTime time.Time
	PayloadID    []byte
}
