// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"cmp"
	"slices"
)

// KeyBatchSize is how many keys ForEachKeyBatch hands one call. It is MaxLookupKeys, the
// ceiling a request may name in one lookup, so a statement built from one batch binds no more
// than a caller-supplied lookup already may, whatever else it binds beside the keys.
const KeyBatchSize = MaxLookupKeys

// ForEachKeyBatch calls fn with keys sorted ascending, without duplicates, in consecutive
// batches of at most KeyBatchSize, and stops at the first error, returning it.
//
// It is for the key sets a service builds itself (the devices a revocation reaches, the holders
// of a role, the level below an asset), which have no ceiling: one `IN ?` over all of them binds
// a parameter per key, and past MaxBindParameters the driver refuses the statement. A request's
// own key list is still refused at MaxLookupKeys by FindByKeys, not batched.
//
// The batches run on whatever handle fn closes over, so a caller in a transaction keeps it:
// every batch reads and locks in that transaction, and an error from any batch, the second
// as much as the first, rolls back everything the transaction did before it. Nothing is
// committed per batch.
//
// 🔴 THE ORDER IS GLOBAL. A caller that locks rows in its batches takes them in ascending key
// order across all of them, as one `ORDER BY key FOR UPDATE` over the whole set would, provided
// each batch's own statement locks in key order too (ORDER BY the key). Two such callers cannot
// wait on each other in a cycle however their sets overlap.
//
// keys is not modified.
func ForEachKeyBatch[K cmp.Ordered](keys []K, fn func(batch []K) error) error {
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	for batch := range slices.Chunk(sorted, KeyBatchSize) {
		if err := fn(batch); err != nil {
			return err
		}
	}
	return nil
}

// LoadByKeyBatches is ForEachKeyBatch for a read: it returns what load returned for every
// batch, in batch order. On an error it returns nil and the error.
func LoadByKeyBatches[T any, K cmp.Ordered](keys []K, load func(batch []K) ([]T, error)) ([]T, error) {
	var out []T
	err := ForEachKeyBatch(keys, func(batch []K) error {
		got, err := load(batch)
		out = append(out, got...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
