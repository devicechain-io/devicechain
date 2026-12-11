// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"strconv"
	"testing"
)

type discardStore struct{}

func (discardStore) RecordDispatchReceipts(context.Context, []string) error { return nil }

// BenchmarkAdmit measures what a receipt adds to the dispatch path: the in-memory admission
// alone, since the write happens on the batcher's own goroutine.
func BenchmarkAdmit(b *testing.B) {
	r := NewDispatchReceipts(discardStore{}, nil)
	keys := make([]string, b.N)
	for i := range keys {
		keys[i] = "dispatch-" + strconv.Itoa(i)
	}
	b.ResetTimer()
	for i := range b.N {
		r.Admit("tenant-"+strconv.Itoa(i%8), keys[i])
	}
	b.StopTimer()
	r.Flush(context.Background())
}
