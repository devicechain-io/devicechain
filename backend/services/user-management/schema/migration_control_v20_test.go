// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the frozen constraints in the untagged gate too. PostgreSQL alone
// judges timestamp finiteness, NULL ordering, locks and catalog equivalence.
func TestControlJournalV20Keys(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec("PRAGMA foreign_keys = ON").Error)
	portable := strings.NewReplacer("btrim(", "trim(", "octet_length(", "length(",
		"isfinite(", "length(", " NULLS FIRST", "")
	for _, ddl := range []string{requestTableV20, requestOpenV20, requestResumeV20, receiptTableV20, receiptDecisionV20, shadowReceiptTable} {
		require.NoError(t, db.Exec(portable.Replace(ddl)).Error)
	}
	const noop = "INSERT INTO iam_control_shadow_receipts VALUES (?, ?, 'noop', zeroblob(?), 2)"
	require.NoError(t, db.Exec(noop, "a", 1, 32).Error)
	require.NoError(t, db.Exec(noop, "b", 1, 32).Error)
	require.NoError(t, db.Exec(noop, "a", 2, 32).Error)
	require.ErrorContains(t, db.Exec(noop, "a", 1, 32).Error, "UNIQUE")
	require.ErrorContains(t, db.Exec(noop, "a", 3, 31).Error, "CHECK")
	const request = `INSERT INTO iam_control_activation_requests
		(tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
		 expected_revision,expected_effective_revision,request_hash,actor,reason,phase,proof_round,
		 lease_generation,created_at,updated_at)
		VALUES (?,1,0,0,?,2,?,'SHADOW',0,1,zeroblob(32),'a','r','PREPARE',1,0,1,1)`
	const proof = `INSERT INTO iam_control_activation_receipts
		(tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
		 proof_round,owner,subject,kind,census_hash,evidence_hash,evidence,observed_at,created_at)
		VALUES (?,1,0,0,?,2,?,'SHADOW',?,'user-management','store',?,zeroblob(32),zeroblob(32),x'01',1,1)`
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, db.Exec(request, tenant, 1, "first").Error)
		require.ErrorContains(t, db.Exec(request, tenant, 2, "second").Error, "UNIQUE")
		require.ErrorContains(t, db.Exec(proof, tenant, 1, "first", 1, "ACK").Error, "CHECK")
		require.NoError(t, db.Exec(proof, tenant, 1, "first", 1, "RELEASE").Error)
		require.ErrorContains(t, db.Exec(proof, tenant, 1, "first", 2, "ABORT").Error, "UNIQUE")
	}
	require.NoError(t, db.Exec("DELETE FROM iam_control_activation_requests WHERE tenant_id='a'").Error)
	var survivors []string
	require.NoError(t, db.Table("iam_control_activation_receipts").Pluck("tenant_id", &survivors).Error)
	require.Equal(t, []string{"b"}, survivors, "a release survived erasure")
	require.ErrorContains(t, db.Exec(proof, "b", 2, "first", 1, "CENSUS").Error, "FOREIGN KEY")
	require.ErrorContains(t, db.Exec(proof, "b", 1, "other", 1, "CENSUS").Error, "FOREIGN KEY")
}

func TestControlPolicyV20Scope(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TABLE modes (tenant_id text, requested text, CHECK ("+policyModeV20+"))").Error)
	for _, mode := range []string{"SHADOW", "INHERIT", "ENFORCE"} {
		require.NoError(t, db.Exec("INSERT INTO modes VALUES ('a',?)", mode).Error)
		err := db.Exec("INSERT INTO modes VALUES ('',?)", mode).Error
		if mode == "SHADOW" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "CHECK", mode)
		}
	}
	require.ErrorContains(t, db.Exec("INSERT INTO modes VALUES ('a','UNKNOWN')").Error, "CHECK")
}
