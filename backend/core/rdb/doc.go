// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package rdb is the relational data layer every service builds on: the gorm handle and its
// tenant scoping, migrations, pagination, bounded lookups and inserts, and the locking helpers.
//
// Pattern: key batching for a set the service built itself.
//
// Need: read or lock the rows named by a set of ids or tokens the service assembled itself (the
// devices a revocation reaches, the holders of a role, one level of a tree). Such a set has no
// ceiling, and one `IN ?` over it binds a parameter per key: past MaxBindParameters (65,535)
// the driver refuses the statement and the whole transaction rolls back.
//
// Use: ForEachKeyBatch(keys, fn) to run fn per batch, or LoadByKeyBatches(keys, load) to collect
// what each batch read. Keys are sorted and deduplicated, and handed over in batches of at most
// KeyBatchSize. fn closes over the caller's transaction, so every batch runs in it and a failure
// in any batch rolls back all of them; a batch that locks with ORDER BY the key takes its locks in
// one global ascending order.
//
// Replaces: `tx.Where("id IN ?", ids)` over a built set, and the hand-rolled
// `slices.Sort` + `slices.Chunk(ids, rdb.MaxLookupKeys)` loop.
//
// Example: deviceTokensOf in services/device-management/model/session_kick_pending.go.
//
// Not for: a key list that came in a request. That has a ceiling and is refused past it with
// FindByKeys (MaxLookupKeys), never batched. Not for inserts either: use CreateChunked.
package rdb
