// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"path/filepath"
	"testing"
	"time"
)

// The render step records what it settled about the escrow artifact in
// State.EscrowOutcome, and the success receipt shows the operator exactly that: only a
// recorded "written" or "verified" lets it say the artifact was checked. So every arm
// of the step's escrow switch is driven here, through the step itself, and its record
// read back. A run that wrote nothing must record nothing — a receipt claiming a
// checked artifact for a dry run, or for a run with no escrow, is worse than none.
func TestTheRenderStepRecordsWhatItSettledAboutTheEscrow(t *testing.T) {
	const deployedKey = "ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8=" // 32 bytes, 0x20..0x3f
	for _, tc := range []struct {
		name string
		// deployed is the root key the cluster's instance already runs ("" = none).
		deployed string
		// written is the key an artifact already at the path holds ("" = no artifact).
		written string
		// credentials: the instance's credential Secret is in the cluster.
		credentials bool
		dryRun      bool
		noPlan      bool
		want        string
	}{
		{name: "a fresh install writes it", want: "written"},
		{name: "a re-run finds the running key's artifact", deployed: deployedKey, written: deployedKey, want: "verified"},
		{name: "a re-run of an instance with no artifact writes one", deployed: deployedKey, want: "written"},
		{name: "a re-run after a kill adopts its own artifact", written: testRootKey, credentials: true, want: "verified"},
		{name: "a dry run settles nothing", dryRun: true, want: ""},
		{name: "no escrow settles nothing", noPlan: true, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withExistingInstance(t, tc.deployed, nil)
			stubInstanceCredentials(t, tc.credentials, nil)
			path := filepath.Join(t.TempDir(), "prod.escrow")
			if tc.written != "" {
				if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: "pw"}, tc.written, "prod", time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			st := &State{Instance: "prod", BuildImages: true, DryRun: tc.dryRun, Values: map[string]string{}}
			if !tc.noPlan {
				st.Escrow = EscrowPlan{Path: path, Passphrase: "pw"}
			}
			captureStdout(t, func() {
				if err := stepRenderConfig(t.Context(), st); err != nil {
					t.Fatalf("stepRenderConfig: %v", err)
				}
			})
			if st.EscrowOutcome != tc.want {
				t.Fatalf("EscrowOutcome = %q, want %q", st.EscrowOutcome, tc.want)
			}
		})
	}
}
