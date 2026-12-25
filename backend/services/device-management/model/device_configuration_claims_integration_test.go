// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

func TestPostgresConfigurationMintControlAdmission(t *testing.T) {
	for _, path := range []string{"sync", "repair"} {
		t.Run(path, func(t *testing.T) {
			api := NewApi(newPostgresRdbManager(t))
			tenant := fmt.Sprintf("cfgclaims%d", time.Now().UnixNano())
			ctx := attributeTestTenant(tenant)
			exerciseConfigurationMintControl(t, api, ctx, path, tenant, func() {
				activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
				installHoldFake(api)
			})
		})
	}
}

// The database refuses an unmarked revision in an enforced tenant, so a restore or a copy
// that changes no attribute must pass admission to mint at all.
func TestPostgresRestoreAndCopyAdmission(t *testing.T) {
	for _, tc := range restoreCopyCases {
		t.Run(tc.name, func(t *testing.T) {
			tenant := fmt.Sprintf("cfgrestore%d", time.Now().UnixNano())
			exerciseRestoreCopy(t, NewApi(newPostgresRdbManager(t)), attributeTestTenant(tenant), tenant, tc)
		})
	}
}

// The database sees only that a writer passed admission, not for which keys, so the check
// that a write sends no other held key is the writer's own.
func TestClaimsV20DMWriteDoesNotSendAnotherHeldKey(t *testing.T) {
	for _, path := range heldKeyPaths {
		t.Run(path, func(t *testing.T) {
			tenant := fmt.Sprintf("heldkey%d", time.Now().UnixNano())
			exerciseHeldKeyMint(t, NewApi(newPostgresRdbManager(t)), attributeTestTenant(tenant), tenant, path)
		})
	}
}
