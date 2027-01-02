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

// Admission matches Turn.Attempt. Reserve one request and both payload bounds,
// recheck the pinned destination generation and call send synchronously once
// with the admitted context. On refusal return an error without sending.
type Admission func(sendBytes, receiveBytes int64, send func(context.Context) error) error

// Probe checks immediate visibility and conditional creation on a fresh
// reserved key. Each operation needs its own admission, including both reads.
func Probe(client *Client, prefix string, admit Admission) ProbeResult {
	if admit == nil {
		return ProbeFailed
	}
	key := prefix + "_probe/" + core.RandomHexToken() + core.RandomHexToken()
	data := []byte("probe")
	put := func(body []byte) (Outcome, error) {
		var outcome Outcome
		err := admit(int64(len(body)), 0, func(ctx context.Context) error {
			var err error
			outcome, err = client.PutNew(ctx, key, body, sha256.Sum256(body))
			return err
		})
		return outcome, err
	}
	verify := func() ProbeResult {
		var got []byte
		size := int64(len(data))
		err := admit(0, size, func(ctx context.Context) error {
			var err error
			got, err = client.Get(ctx, key, size)
			return err
		})
		if err != nil {
			return ProbeFailed
		}
		if !bytes.Equal(got, data) {
			return ProbeMismatch
		}
		return ProbeOK
	}

	if outcome, err := put(data); err != nil || outcome != Stored {
		return ProbeFailed
	}
	if result := verify(); result != ProbeOK {
		return result
	}
	// A store may overwrite with the second payload yet report a conflict.
	outcome, err := put([]byte("again"))
	if outcome == Stored {
		return ProbeOverwrite
	}
	if outcome != Exists || err != ErrExists {
		return ProbeFailed
	}
	if result := verify(); result != ProbeOK {
		return result
	}
	// One key limits the count, but the XML page can fill the body cap.
	var keys []string
	err = admit(0, MaxBytes, func(ctx context.Context) error {
		var err error
		keys, _, err = client.List(ctx, key, "", 1)
		return err
	})
	if err != nil {
		return ProbeFailed
	}
	if len(keys) != 1 || keys[0] != key {
		return ProbeMissing
	}
	return ProbeOK
}
