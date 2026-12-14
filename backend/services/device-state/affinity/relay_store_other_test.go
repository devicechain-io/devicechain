// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package affinity

import (
	"testing"

	dctest "github.com/devicechain-io/dc-microservice/test"
)

func relayStoreDir(t *testing.T) string {
	return dctest.JetStreamStoreDir(t)
}
