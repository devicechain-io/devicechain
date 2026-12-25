// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// The scan that main.go installs in an enforcing build takes a tenant from the request to
// COMPLETE without any listener's answer, and an instance that may run one never opens a round.
func TestActivationOfAnInstanceWithoutAnMQTT5Listener(t *testing.T) {
	for _, listener := range []bool{false, true} {
		c, in := placedCoordinatorFixture(t)
		// Read before the coordinator holds the fixture's one SQLite connection.
		row, err := c.store.TenantIncarnation(t.Context(), in.Tenant)
		require.NoError(t, err)
		require.NotZero(t, row)
		scan := c.scan
		c.scan = cr.WithMQTT5Absence(func(ctx context.Context, tenant, revision string) cr.Census {
			return scan(ctx, tenant, revision).ForIncarnation(0) // drops the fixture's own listener answer
		}, "instance",
			func(context.Context, string) (uint, error) { return row, nil },
			func(context.Context) (cr.MQTT5Absence, error) {
				if listener {
					return cr.MQTT5Absence{}, errors.New("a listener may be deployed")
				}
				return cr.MQTT5Absence{ValidUntil: time.Now().Add(time.Minute)}, nil
			})
		got, err := c.Request(t.Context(), in)
		require.NoError(t, err)
		if listener {
			require.Equal(t, "BLOCKED", got.Phase)
			require.Len(t, got.Blockers, 1)
			require.Equal(t, "MQTT5_EXCLUSION_UNPROVEN", got.Blockers[0].Code)
			require.Contains(t, got.Blockers[0].Subject, "a listener may be deployed")
			require.NoError(t, c.Resume(t.Context()))
			continue
		}
		for range 12 {
			if got.Phase == completeActivation {
				break
			}
			require.NoError(t, c.Resume(t.Context()))
			got, err = c.Status(t.Context(), in.Tenant)
			require.NoError(t, err)
		}
		require.Equal(t, completeActivation, got.Phase)
		require.Equal(t, control.ModeEnforce, got.Effective)
		require.True(t, got.Active)
	}
}
