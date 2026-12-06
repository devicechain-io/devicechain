// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/backup"
	"github.com/stretchr/testify/require"
)

func TestCheckpointWALRequiresEverySegmentThroughTheCut(t *testing.T) {
	const start = "0000000100000000000000FF"
	const end = "000000010000000100000001"
	objects := map[string]bool{
		start:                      true,
		"000000010000000100000000": true,
		end:                        true,
	}
	require.NoError(t, verifyWALCoverage(start, end, 16<<20, objects))
	delete(objects, "000000010000000100000000")
	require.ErrorContains(t, verifyWALCoverage(start, end, 16<<20, objects), "000000010000000100000000")
}

func TestPurgeDenyConflictsAreScopedToTenantIncarnation(t *testing.T) {
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cut := backup.CheckpointCut{ID: "cut-42", At: at}
	ledger := purgeDenyLedger{Version: 1, Instance: "sample", Since: at.Add(-time.Hour), Through: at.Add(time.Hour), Records: []purgeDenyRecord{
		{Instance: "sample", Tenant: "erased", Incarnation: "1", Epoch: at.Add(time.Minute), RecordedAt: at.Add(2 * time.Minute)},
	}}
	catalog := map[string]string{"erased": "1", "unrelated": "2"}
	err := checkPurgeDenials("sample", cut, ledger, catalog)
	require.ErrorContains(t, err, "purge after checkpoint cut-42")
	require.ErrorContains(t, err, "erased")
	require.NotContains(t, err.Error(), "unrelated")

	ledger.Records[0].Epoch = at.Add(-time.Minute)
	ledger.Records[0].RecordedAt = at.Add(-time.Second)
	require.NoError(t, checkPurgeDenials("sample", cut, ledger, map[string]string{"unrelated": "2"}))
	catalog["erased"] = "3"
	err = checkPurgeDenials("sample", cut, ledger, catalog)
	require.ErrorContains(t, err, "tenant incarnation conflicts with checkpoint cut-42")
	require.ErrorContains(t, err, "erased")
	require.NotContains(t, err.Error(), "unrelated")
	require.ErrorContains(t, checkPurgeDenials("sample", cut, purgeDenyLedger{}, catalog), "off-cluster purge evidence missing")
}
