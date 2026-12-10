// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

func TestWholeDeclarationWritePreservesRecoveryPolicy(t *testing.T) {
	backup := dcv1beta1.RecoveryPolicyReference{Name: "daily", Version: "v2"}
	escrow := dcv1beta1.RecoveryPolicyReference{Name: "offline", Version: "v1"}
	dyn := declarationClient(declaredInstance(t, "prod", func(inst *dcv1beta1.Instance) {
		inst.Spec.Recovery = &dcv1beta1.RecoverySpec{BackupPolicyRef: &backup, EscrowPolicyRef: &escrow}
	}))
	if err := writeInstanceDecl(t.Context(), dyn, "prod", desiredSpec(), "v", dcv1beta1.PhaseUpgrading, markCarried); err != nil {
		t.Fatal(err)
	}
	got := readBack(t, dyn, "prod").Spec.Recovery
	if got == nil || got.BackupPolicyRef == nil || got.EscrowPolicyRef == nil ||
		*got.BackupPolicyRef != backup || *got.EscrowPolicyRef != escrow {
		t.Fatalf("declaration write lost the live recovery policy: %+v", got)
	}
}
