// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package cmd

import "testing"

func TestFreeBytesReadsARealVolume(t *testing.T) {
	if b, err := freeBytes(t.TempDir()); err != nil || b == 0 {
		t.Fatalf("freeBytes = %d, %v", b, err)
	}
}
