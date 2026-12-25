// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestActivationProofContract(t *testing.T) {
	r := ActivationReceipt{
		ActivationProof: ActivationProof{
			ActivationBinding: ActivationBinding{
				TenantId: "a", Incarnation: 7, Epoch: 1, Revision: 2, RequestID: "first", Target: "ENFORCE",
			},
			ProofRound: 1, CensusHash: make([]byte, sha256.Size),
		},
		Evidence: []byte("signed"), ObservedAt: time.Unix(1, 0),
	}
	kinds := []ReceiptKind{ReceiptCensus, ReceiptStaged, ReceiptWritersIdle, ReceiptGrantsClear, ReceiptHandoffsClear,
		ReceiptIssuerIdle, ReceiptAck, ReceiptRelease, ReceiptAbort, ReceiptReleased, ReceiptAborted, "UNKNOWN"}
	states := []OwnerState{OwnerPrepared, OwnerFenced, OwnerQuiesced, OwnerCommitted, OwnerReleased, "UNKNOWN"}
	require.Equal(t, []ReceiptKind{"CENSUS", "STAGED", "WRITERS_IDLE", "GRANTS_CLEAR", "HANDOFFS_CLEAR",
		"ISSUER_IDLE", "ACK", "RELEASE", "ABORT", "RELEASED", "ABORTED", "UNKNOWN"}, kinds)
	require.Equal(t, []OwnerState{"PREPARED", "FENCED", "QUIESCED", "COMMITTED", "RELEASED", "UNKNOWN"}, states)
	for _, tc := range []struct{ owner, kinds, states string }{
		{"user-management", "CENSUS RELEASE ABORT", ""},
		{"device-management", "STAGED WRITERS_IDLE ACK RELEASED ABORTED", "PREPARED COMMITTED RELEASED"},
		{"command-delivery", "STAGED WRITERS_IDLE GRANTS_CLEAR HANDOFFS_CLEAR ACK RELEASED ABORTED", "PREPARED COMMITTED RELEASED"},
		{"update-management", "STAGED ISSUER_IDLE GRANTS_CLEAR RELEASED", "FENCED QUIESCED COMMITTED RELEASED"},
		{"other", "", ""},
	} {
		for _, state := range states {
			require.Equal(t, slices.Contains(strings.Fields(tc.states), string(state)), state.ValidFor(tc.owner), "%s %s", tc.owner, state)
		}
		r.Owner = tc.owner
		for _, kind := range kinds {
			r.Kind = kind
			for _, subject := range []string{"store", "pod-uid", "", " store ", "pod-uid "} {
				r.Subject = subject
				for _, epoch := range []*int64{nil, new(int64)} {
					r.ErasureEpoch = epoch
					pod := kind == "HANDOFFS_CLEAR" || kind == "ISSUER_IDLE"
					want := slices.Contains(strings.Fields(tc.kinds), string(kind)) &&
						(tc.owner == "user-management") == (epoch == nil) && ((pod && subject == "pod-uid") || (!pod && subject == "store"))
					require.Equal(t, want, r.ValidShape(), "%s %s %s erasure %v", tc.owner, kind, subject, epoch)
				}
			}
		}
	}
	r.Owner, r.Kind, r.Subject, r.ErasureEpoch = UserManagement, ReceiptCensus, StoreSubject, nil
	require.True(t, r.ValidShape())
	r.ObservedAt = time.Unix(1, 123456000)
	until := r.ObservedAt.Add(time.Microsecond)
	r.ValidUntil = &until
	require.True(t, r.ValidShape())
	until = until.Add(time.Nanosecond)
	require.False(t, r.ValidShape(), "sub-microsecond expiry")
	r.ValidUntil = nil
	r.ObservedAt = r.ObservedAt.Add(time.Nanosecond)
	require.False(t, r.ValidShape(), "sub-microsecond observation")
	r.ObservedAt = time.Time{}
	require.False(t, r.ValidShape())
	r.ObservedAt = time.Unix(1, 0)
	r.CensusHash = r.CensusHash[:31]
	require.False(t, r.ValidShape())
}

// Hash the migration literals including boundary newlines. The normalized
// pg_dump goldens lose whitespace, so they cannot pin pg_proc.prosrc.
func TestActivationBridgeContract(t *testing.T) {
	type trigger struct {
		table, trigger, mode      string
		function, file, delimiter string
		mask                      int
	}
	for _, tc := range []struct {
		owner, dir string
		expected   []trigger
	}{
		{DeviceManagement, "schema", []trigger{
			{"entity_attributes", "dc_enforce_control_write", "A", "dc_require_control_write", "control_guard_arm_v118", "DeviceControlGuardArmSource", 31},
			{"entity_attributes", "dc_enforce_attr_protocol", "A", "dc_require_attr_protocol", "attribute_writer_protocol", "AttributeWriterProtocolFunctionSource", 31},
			{"entity_attributes", "dc_enforce_attr_protocol_origin", "A", "dc_require_attr_protocol_origin", "attribute_writer_origin", "AttributeWriterOriginFunctionSource", 31},
		}},
		{CommandDelivery, "model", []trigger{
			{"commands", "dc_enforce_dispatch_control_v2", "A", "dc_require_dispatch_control_v2", "control_guard_arm_v118", "dispatchArmSourceV118", 23},
			{"command_control_verdicts", "dc_lock_dispatch_coverage", "A", "dc_require_dispatch_control_v2", "control_guard_arm_v118", "dispatchArmSourceV118", 23},
			{"commands", "dc_enforce_dispatch_control", "D", "dc_require_dispatch_control", "control_guard", "dispatchGuardFunctionSource", 23},
			{"commands", "count_usage_commands", "O", "count_usage_commands", "usage_stripes", "$body$", 4},
		}},
		{UpdateManagement, "schema", nil},
	} {
		got, err := BridgeTriggersV20(tc.owner)
		require.NoError(t, err)
		require.Len(t, got, len(tc.expected))
		for i, e := range tc.expected {
			src, err := os.ReadFile("../../services/" + tc.owner + "/" + tc.dir + "/migration_" + e.file + ".go")
			require.NoError(t, err)
			begin, end := "const "+e.delimiter+" = `", "`"
			want := BridgeTrigger{GuardTrigger: GuardTrigger{e.table, e.trigger, e.mask}, Enabled: e.mode, Function: e.function}
			if e.delimiter == "$body$" {
				begin, end = e.delimiter, e.delimiter
				want.NewTable, want.SearchPath = "usage_admitted_commands", "pg_catalog"
			}
			_, tail, found := strings.Cut(strings.ReplaceAll(string(src), "\r\n", "\n"), begin)
			require.True(t, found)
			body, _, found := strings.Cut(tail, end)
			require.True(t, found)
			want.SourceSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			require.Equal(t, want, got[i])
		}
	}
	_, err := BridgeTriggersV20("unknown")
	require.ErrorIs(t, err, ErrInvalidEvidence)
}
