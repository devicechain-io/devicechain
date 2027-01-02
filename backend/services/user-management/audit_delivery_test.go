// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestAuditWorkerSurvivesFailedPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ms := &core.Microservice{FunctionalArea: "test-area"}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		passes := make(chan bool)
		task := auditTask(ms, func(ctx context.Context) error {
			passes <- core.IsSystemContext(ctx)
			return errors.New("fixture outage")
		})
		ctx := t.Context()
		require.NoError(t, task.Initialize(ctx))
		require.NoError(t, task.Start(ctx))
		require.True(t, <-passes)
		require.True(t, <-passes)
		require.NoError(t, task.Stop(ctx))
		require.NoError(t, task.Terminate(ctx))
	})
}
