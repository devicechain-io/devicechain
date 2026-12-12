// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package commitpoint

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"

	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

func TestBoundRequiresActionAuthority(t *testing.T) {
	for _, tc := range []struct {
		name      string
		action    stepapproval.Action
		authority string
		wantBound bool
	}{
		{"routine authority", stepapproval.ActionUpgrade, stepapproval.AuthorityApprove, true},
		{"bootstrap authority", stepapproval.ActionBootstrap, stepapproval.AuthorityApprove, true},
		{"area change authority", stepapproval.ActionAreaChange, stepapproval.AuthorityApprove, true},
		{"restore authority", stepapproval.ActionRestore, stepapproval.AuthorityApproveDestructive, true},
		{"destructive authority", stepapproval.ActionTeardown, stepapproval.AuthorityApproveDestructive, true},
		{"routine authority for destructive action", stepapproval.ActionTeardown, stepapproval.AuthorityApprove, false},
		{"destructive authority for routine action", stepapproval.ActionUpgrade, stepapproval.AuthorityApproveDestructive, false},
		{"unknown authority", stepapproval.ActionUpgrade, "operations:read", false},
		{"unknown action", "FutureAction", stepapproval.AuthorityApprove, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := opjournal.Operation{
				ID: "op-1", Project: "project-a", Instance: "i1", Action: string(tc.action),
				RequestDigest: "sha256:" + strings.Repeat("0", 64),
				Requester:     opjournal.Actor{Subject: "ada"},
				CreatedAt:     time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			}
			terms := approval.Terms{
				Token:     op.ID,
				Tenant:    op.Project,
				Subject:   approval.Subject{Ref: op.ID + "/1", Digest: op.RequestDigest},
				Scope:     approval.Scope{Target: approval.Target{Ref: op.Instance}},
				Bounds:    approval.Bounds{Kinds: []string{"instance." + op.Action}},
				Proposer:  approval.Proposer{Principal: op.Requester.Subject},
				Approvers: approval.Approvers{Authorities: []string{tc.authority}},
				Expiry:    approval.Expiry{RequestedAt: op.CreatedAt},
				Evidence:  approval.Evidence{ShownDigest: op.RequestDigest},
			}
			if detail := bound(op, terms); (detail == "") != tc.wantBound {
				t.Errorf("bound() returned %q for action %q with authority %q, want bound = %t", detail, tc.action, tc.authority, tc.wantBound)
			}
		})
	}
}
