// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

type recordedPass struct {
	mu       sync.Mutex
	sent     [][]byte
	answered map[string][]cr.Writer
}

func (p *recordedPass) Send(s []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, s)
}
func (p *recordedPass) Close() error                     { return nil }
func (p *recordedPass) Answered() map[string][]cr.Writer { return p.answered }

func renewOnce(t *testing.T, c *Coordinator, answered ...string) *recordedPass {
	t.Helper()
	c.capable = func(context.Context, string, ...string) cr.Census { return cleanCensus() }
	p := &recordedPass{answered: map[string][]cr.Writer{}}
	for _, area := range answered {
		p.answered[area] = cleanCensus().Writers[area]
	}
	require.NoError(t, c.RenewReleased(t.Context(), func(context.Context, map[string][]cr.Writer, int) ReleasePass { return p }))
	return p
}

// Two short outages are not lasting silence when the same pod renewed releases between them.
func TestARenewalAnswerEndsASilence(t *testing.T) {
	const cd = cj.CommandDelivery
	for name, tc := range map[string]struct {
		answered []string
		noPod    bool
		otherPod bool
		lost     bool
	}{
		"that writer answered":          {answered: []string{cd}},
		"only the other one did":        {answered: []string{cj.DeviceManagement}, lost: true},
		"another pod in its area did":   {answered: []string{cd}, otherPod: true, lost: true},
		"nobody did":                    {lost: true},
		"a listed pod in an empty area": {answered: []string{cd}, noPod: true},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, in := abortFixture(t, 6)
			now := time.Unix(1_800_000_000, 0)
			c.losses.clock = func() time.Time { return now }
			silent := cleanCensus()
			silent.Blockers = []cj.ReadinessBlocker{{Area: cd, Code: "WRITER_UNVERIFIED", Subject: "one"}}
			if tc.otherPod {
				silent.Writers = maps.Clone(silent.Writers)
				silent.Writers[cd] = slices.Clone(silent.Writers[cd])
				silent.Writers[cd][0].UID = "stuck"
			}
			if tc.noPod {
				silent.Writers = map[string][]cr.Writer{cj.UserManagement: silent.Writers[cj.UserManagement], cj.DeviceManagement: silent.Writers[cj.DeviceManagement]}
				silent.Blockers = nil
				delete(silent.Evidence, cd)
			}
			review := func() (string, error) {
				c.capable = func(context.Context, string, ...string) cr.Census { return silent }
				return c.backgroundDeliveryLoss(t.Context(), silent, journalRequest{TenantId: in.Tenant})
			}
			_, err := review()
			require.ErrorIs(t, err, errActivationFenced)
			now = now.Add(silenceLasts / 2)
			renewOnce(t, c, tc.answered...)
			now = now.Add(silenceLasts / 2)
			reason, err := review()
			if tc.lost {
				require.NoError(t, err)
				require.Equal(t, "PARTICIPATION_LOST", reason)
				return
			}
			require.ErrorIs(t, err, errActivationFenced)
			require.Empty(t, reason)
		})
	}
}
