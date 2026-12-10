// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// A self-service link is written only under the sign-in that began it, judged in the link's own
// transaction: the epoch it was begun under, an enabled identity, and for an invitation password
// the step-up.
func TestSelfServiceLinkIsWrittenOnlyUnderItsSignIn(t *testing.T) {
	cases := []struct {
		name      string
		edit      func(*Identity) map[string]any
		steppedUp bool
		want      error
	}{
		{"control", func(*Identity) map[string]any { return nil }, false, nil},
		{"reset since", func(*Identity) map[string]any { return map[string]any{"session_epoch": "rotated"} }, false, ErrLinkSessionEnded},
		{"disabled since", func(*Identity) map[string]any { return map[string]any{"enabled": false} }, false, ErrLinkSessionEnded},
		{"invitation password, no step-up", func(*Identity) map[string]any { return map[string]any{"password_from_invitation": true} }, false, ErrLinkStepUpMissing},
		{"invitation password, stepped up", func(*Identity) map[string]any { return map[string]any{"password_from_invitation": true} }, true, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSsoStore(t)
			ctx := context.Background()
			conn := ssoConnection(t, s, "okta", IdpKindTenant)
			id := ssoIdentity(t, s, "pat@acme.example")
			epoch := id.SessionEpoch
			require.NotEmpty(t, epoch)
			if cols := c.edit(id); cols != nil {
				require.NoError(t, s.sys(ctx).Model(&Identity{}).Where("id = ?", id.ID).Updates(cols).Error)
			}
			err := s.CreateSelfServiceLink(ctx, &IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "sub-1"}, epoch, c.steppedUp)
			linked, lerr := s.IdentityLinkedTo(ctx, id.ID, conn.ID)
			require.NoError(t, lerr)
			if c.want == nil {
				require.NoError(t, err)
				require.True(t, linked)
				return
			}
			require.ErrorIs(t, err, c.want)
			require.False(t, linked)
		})
	}
}
