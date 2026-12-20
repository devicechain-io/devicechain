// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"testing"
)

func sampleCrlLiveHeap() uint64 {
	// Read a fresh mark result even when the upload is waiting for SQL and allocating nothing.
	runtime.GC()
	sample := [...]metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(sample[:])
	return sample[0].Value.Uint64()
}

func TestCrlHeapSampleMeasuresLiveBytes(t *testing.T) {
	const (
		liveBytes = 8 << 20
		deadBytes = 24 << 20
		tolerance = 1 << 20
	)
	// Leave the temporary allocation on the heap until the probe collects it.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	runtime.GC()
	base := sampleCrlLiveHeap()

	retained := make([]byte, liveBytes)
	runtime.KeepAlive(make([]byte, deadBytes))
	after := sampleCrlLiveHeap()
	runtime.KeepAlive(retained)

	growth := int64(after) - int64(base)
	if growth < liveBytes-tolerance || growth > liveBytes+tolerance {
		t.Fatalf("sampled %.1f MiB growth with 8 MiB reachable and 24 MiB discarded", float64(growth)/(1<<20))
	}
}
