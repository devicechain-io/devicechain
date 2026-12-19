// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPauseMatrix(t *testing.T) {
	sites := []Site{MQTT, LwM2MLive, LwM2MWake, SparkplugLive, SparkplugWake, LPWAN, HTTPPull}
	points := []Point{BeforeReservation, AfterReservation, AfterBegin, AtWire, BeforeSettlement}
	for _, site := range sites {
		for _, point := range points {
			t.Run(string(site)+"/"+string(point), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				target := Mark{Site: site, Attempt: "try-2", Point: point}
				pause, err := Arm(target)
				require.NoError(t, err)
				require.Error(t, pause.Release())
				other := target
				other.Attempt = "try-1"
				require.NoError(t, pause.Hit(ctx, other))

				aborted, stop := context.WithCancel(ctx)
				defer stop()
				proceeded := make(chan error, 1)
				go func() { proceeded <- pause.Hit(aborted, target) }()
				require.NoError(t, pause.Wait(ctx))
				select {
				case err := <-proceeded:
					t.Fatalf("attempt proceeded before release: %v", err)
				default:
				}
				if point == BeforeSettlement {
					stop()
					require.ErrorIs(t, <-proceeded, context.Canceled)
				} else {
					require.NoError(t, pause.Release())
					require.NoError(t, <-proceeded)
				}
				require.ErrorContains(t, pause.Hit(ctx, target), "repeated pause arrival")
			})
		}
	}
}
