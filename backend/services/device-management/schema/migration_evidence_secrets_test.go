// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import "testing"

func TestEvidenceSecretsMigrationAppended(t *testing.T) {
	const previousTip = "20270123000000"
	if EvidenceSecretsID <= previousTip {
		t.Fatalf("secret store migration %s must be appended after %s", EvidenceSecretsID, previousTip)
	}
	for _, migration := range Migrations {
		if migration.ID == EvidenceSecretsID {
			return
		}
	}
	t.Fatal("secret store migration is missing")
}
