// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

type admissionPolicy struct {
	maxDevices int64
	revision   uint64
}

func (p admissionPolicy) ceiling() int64 {
	if p.maxDevices == 0 {
		return intent.MaxDevicesPerIntent
	}
	// v1.12 can roll alongside v1.11. The stored-spec compatibility envelope
	// does not raise the write ceiling, even if a policy requests more. A
	// later release can lift it after every reader supports the larger specs.
	return min(p.maxDevices, intent.MaxDevicesPerIntent)
}

func (p admissionPolicy) parse(doc []byte) (intent.Spec, error) {
	s, err := intent.Parse(doc)
	if err != nil {
		return intent.Spec{}, err
	}
	if s.Ceiling.MaxDevices > p.ceiling() {
		return intent.Spec{}, fmt.Errorf("%w: ceiling.maxDevices must be between 1 and %d, got %d",
			intent.ErrInvalidSpec, p.ceiling(), s.Ceiling.MaxDevices)
	}
	return s, nil
}

func (api *Api) admissionSnapshot() admissionPolicy {
	api.policyMu.RLock()
	defer api.policyMu.RUnlock()
	return api.policy
}

// writeAdmitted rechecks the policy under the tenant lock and keeps it stable through commit.
func (api *Api) writeAdmitted(ctx context.Context, tenant string, seen admissionPolicy, fn func(*gorm.DB, time.Time) error) error {
	api.policyMu.RLock()
	defer api.policyMu.RUnlock()
	return api.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
		if api.policy != seen {
			return refuse(CodeConflict, "the intent admission policy changed during this request; retry")
		}
		return fn(tx, now)
	})
}

type storedSpecParser func([]byte) (intent.Spec, error)

func (parse storedSpecParser) read(doc []byte) (intent.Spec, error) {
	if parse != nil {
		return parse(doc)
	}
	return intent.Parse(doc)
}
