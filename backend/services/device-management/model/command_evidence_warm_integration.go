// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import "context"

// OpenCommandEvidenceForTest opens the replica's dedicated evidence pools and connects each once,
// under the caller's context. The pools are otherwise opened by the first read, whose short deadline
// then also pays for dialing and authenticating. A test that asserts what a read answers calls this
// first, so that deadline covers the read alone.
func (api *Api) OpenCommandEvidenceForTest(ctx context.Context) error {
	for group, base := range api.RDB.EvidenceStores() {
		db, err := api.commandEvidence.store(group, base)
		if err != nil {
			return err
		}
		pool, err := db.DB()
		if err != nil {
			return err
		}
		if err := pool.PingContext(ctx); err != nil {
			return err
		}
	}
	return nil
}
