// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

// The fixture already holds its key in memory. Keep the expired-return
// fault at the same signing boundary as the durable issuer.
func fixtureContinuity(db *gorm.DB, k cr.Keys, issue func(continuitySignature) error) error {
	return issue(func(purpose cj.ActivationPurpose, b []byte) ([]byte, error) {
		return k.Sign(db.Statement.Context, purpose, b)
	})
}

func (k fixtureKeys) WithContinuitySigner(db *gorm.DB, issue func(continuitySignature) error) error {
	return fixtureContinuity(db, k, issue)
}

func (k expiredReturnKeys) WithContinuitySigner(db *gorm.DB, issue func(continuitySignature) error) error {
	return fixtureContinuity(db, k, issue)
}
