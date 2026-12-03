// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

type pausedRenewalAdmission struct {
	model.DeviceManagementApi
	started chan *model.X509Connect
	release chan struct{}
}

func (p *pausedRenewalAdmission) CompleteX509Renewal(ctx context.Context, found *model.X509Connect,
	verified *x509trust.Verified, now time.Time, admission *model.X509Admission, confirm func(context.Context) error) error {
	select {
	case p.started <- found:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-p.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return p.DeviceManagementApi.CompleteX509Renewal(ctx, found, verified, now, admission, confirm)
}

func TestX509RenewalPostgresBrokerRefusesGrantAcrossWithdrawal(t *testing.T) {
	for _, action := range []string{"quarantine", "delete predecessor", "delete successor", "reset", "delete device"} {
		t.Run(action, func(t *testing.T) {
			pause := &pausedRenewalAdmission{started: make(chan *model.X509Connect, 1), release: make(chan struct{})}
			r := newPostgresJitRig(t, jitRigOpts{fixtureOpts: fixtureOpts{wrap: func(api *model.Api) model.DeviceManagementApi {
				pause.DeviceManagementApi = api
				return pause
			}}})
			_, err := r.api.UpdateProvisioningProfile(r.ctx, r.profile, &model.ProvisioningProfileUpdateRequest{
				X509RenewalEnabled: dcgraphql.OptionalBoolOf(true),
			})
			require.NoError(t, err)
			const cn = "withdrawal-race"
			first := r.ca.simDevice(t, cn, time.Hour)
			r.grants(x509ResultJitCreated, r.clientID(cn), first)
			before := r.counts()
			next := reissueBrokerLeaf(t, r.ca, first)
			result := make(chan error, 1)
			go func() {
				_, err := r.connect(r.clientID(cn), r.user(), "", *presenting(next))
				result <- err
			}()
			var found *model.X509Connect
			select {
			case found = <-pause.started:
			case <-time.After(3 * time.Second):
				t.Fatal("the callout never reached the renewal admission fence")
			}
			history, err := r.api.DeviceCertificateRenewals(r.ctx, found.Device.Token, nil, 1)
			require.NoError(t, err)
			require.Len(t, history, 1)
			switch action {
			case "quarantine":
				for _, enabled := range []bool{false, true} {
					_, err := r.api.UpdateDevice(r.ctx, found.Device.Token, &model.DeviceUpdateRequest{
						Enabled: dcgraphql.OptionalBoolOf(enabled),
					})
					require.NoError(t, err)
				}
			case "delete predecessor":
				_, err := r.api.DeleteDeviceCredential(r.ctx, history[0].PredecessorToken)
				require.NoError(t, err)
			case "delete successor":
				_, err := r.api.DeleteDeviceCredential(r.ctx, history[0].ReplacementToken)
				require.NoError(t, err)
				r.pin("restored", found.Device.Token, "maker", next)
			case "reset":
				_, err := r.api.ResetDeviceProvisioning(r.ctx, found.Device.Token)
				require.NoError(t, err)
				r.pin("restored", found.Device.Token, "maker", next)
			case "delete device":
				_, err := r.api.DeleteDevice(r.ctx, found.Device.Token)
				require.NoError(t, err)
			}
			close(pause.release)
			select {
			case err := <-result:
				require.Error(t, err, "the broker accepted a reply from the old generation")
			case <-time.After(6 * time.Second):
				t.Fatal("the broker did not finish processing the connect")
			}
			// The refusal is counted after the broker has dropped the connection (a withdrawal kicks
			// the pending session first), so the counter settles a moment after the CONNECT error.
			require.Eventually(t, func() bool { return r.count(x509ResultRevoked) == before[x509ResultRevoked]+1 },
				3*time.Second, 10*time.Millisecond)
			r.moved(before, x509ResultRevoked)
		})
	}
}
