// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !claims_dormant

package main

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// Without the writer census its two tasks can only fail, for ever, so they are not made.
// With the census configured but unreadable they run, and each failure is counted.
func TestCensusTasksNeedTheCensus(t *testing.T) {
	const signer, recovery = "claims_signer_bootstrap", "claims_publisher_recovery"
	for _, secret := range []string{"", "instance-config"} {
		t.Run("secret="+secret, func(t *testing.T) {
			t.Setenv("DC_CLAIM_READINESS_CONFIG_SECRET", secret)
			t.Setenv("KUBERNETES_SERVICE_HOST", "")
			ms := newUserManagementForRoutes(t, "")
			t.Cleanup(func() {
				ClaimsResume, ClaimsRenewal, ClaimsReview, OwnerSignerBootstrap, ClaimsPublisherRecovery = nil, nil, nil, nil, nil
			})
			registry := prometheus.NewRegistry()
			ms.UseMetricsRegistry(registry)
			registerAdminHandler()
			made := func(task string) int {
				n, err := testutil.GatherAndCount(registry, "devicechain_usermanagement_"+task+"_pass_interval_seconds")
				require.NoError(t, err)
				return n
			}
			require.Equal(t, 1, made("claims_resume"))
			if secret == "" {
				require.Nil(t, OwnerSignerBootstrap)
				require.Nil(t, ClaimsPublisherRecovery)
				require.Zero(t, made(signer)+made(recovery))
				return
			}
			failed := func(task string) (n float64) {
				families, err := registry.Gather()
				require.NoError(t, err)
				for _, f := range families {
					if f.GetName() != "devicechain_usermanagement_"+task+"_passes_total" {
						continue
					}
					for _, m := range f.GetMetric() {
						if m.GetLabel()[0].GetValue() == core.PassFailed {
							n += m.GetCounter().GetValue()
						}
					}
				}
				return n
			}
			require.NotNil(t, OwnerSignerBootstrap)
			require.NotNil(t, ClaimsPublisherRecovery)
			// An empty key registry: only the first key needs the census.
			db := sqlitetest.OpenMemory(t, nil)
			require.NoError(t, db.Exec("CREATE TABLE iam_control_activation_signing_keys (kid text, active boolean)").Error)
			signerBefore := ControlActivationSigner
			t.Cleanup(func() { ControlActivationSigner = signerBefore })
			ControlActivationSigner = identity.NewActivationSigner(&rdb.RdbManager{Database: db}, nil)
			require.ErrorIs(t, ControlActivationSigner.Mint(t.Context(), claimreadiness.Census{}), claimreadiness.ErrOldIssuer)
			for _, task := range []*core.PeriodicTask{OwnerSignerBootstrap, ClaimsPublisherRecovery} {
				require.NoError(t, task.Initialize(t.Context()))
				require.NoError(t, task.Start(t.Context()))
				t.Cleanup(func() { require.NoError(t, task.Stop(t.Context())) })
			}
			require.Eventually(t, func() bool { return failed(signer) > 0 && failed(recovery) > 0 }, 10*time.Second, 10*time.Millisecond)
		})
	}
}
