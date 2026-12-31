// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Probe verifies conditional creation and immediate visibility.
package parquetstore

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/devicechain-io/dc-microservice/core"
)

type ProbeResult string

const (
	ProbeOK        ProbeResult = "OK"
	ProbeOverwrite ProbeResult = "OVERWRITE"
	ProbeMismatch  ProbeResult = "MISMATCH"
	ProbeMissing   ProbeResult = "MISSING"
	ProbeFailed    ProbeResult = "FAILED"
)

// Use a fresh reserved key per attempt. The second payload must differ
// so a store that overwrites and still reports a conflict is caught too.
func Probe(ctx context.Context, client *Client, prefix string) ProbeResult {
	key := prefix + "_probe/" + core.RandomHexToken() + core.RandomHexToken()
	data := []byte("probe")
	if outcome, err := client.PutNew(ctx, key, data, sha256.Sum256(data)); err != nil || outcome != Stored {
		return ProbeFailed
	}
	other := []byte("again")
	outcome, err := client.PutNew(ctx, key, other, sha256.Sum256(other))
	if outcome == Stored {
		return ProbeOverwrite
	}
	if outcome != Exists || err != ErrExists {
		return ProbeFailed
	}
	got, err := client.Get(ctx, key, int64(len(data)))
	if err != nil {
		return ProbeFailed
	}
	if !bytes.Equal(got, data) {
		return ProbeMismatch
	}
	keys, _, err := client.List(ctx, key, "", 1)
	if err != nil {
		return ProbeFailed
	}
	if len(keys) != 1 || keys[0] != key {
		return ProbeMissing
	}
	return ProbeOK
}
