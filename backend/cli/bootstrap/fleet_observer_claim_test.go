// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestFleetObserverClaimRefusesOtherHolder(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		age  time.Duration
		want string
	}{
		{"live", 0, "wait for it to finish"},
		{"stale", 2 * claimLeaseDuration, "dcctl instances reclaim --kube-context mgmt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holder := "operator@another-host/123/nonce"
			renewed := metav1.NewMicroTime(time.Now().Add(-tc.age))
			typed := fake.NewClientset(&coordinationv1.Lease{
				ObjectMeta: metav1.ObjectMeta{Name: claimLeaseName, Namespace: ns},
				Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder, RenewTime: &renewed},
			})
			err := withFleetObserverClaim(t.Context(), typed, "mgmt", "fleet", false, io.Discard, func(context.Context, *fleetObserverClaim) error {
				t.Fatal("observer operation started while the cluster was claimed")
				return nil
			})
			var held *ClaimHeldError
			require.ErrorAs(t, err, &held)
			require.ErrorContains(t, err, holder)
			require.ErrorContains(t, err, tc.want)
			lease, err := PeekClaim(t.Context(), typed, ns)
			require.NoError(t, err)
			require.Equal(t, holder, *lease.Spec.HolderIdentity)
		})
	}
}

func TestFleetObserverClaimReleasedOnExit(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	for name, result := range map[string]error{"success": nil, "failure": errors.New("observer operation failed"), "cancelled": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			typed := fake.NewClientset(&v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
			typed.PrependReactor("*", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
				if a.GetVerb() == "get" && result == nil {
					return false, nil, nil
				}
				return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), ns, errors.New("denied"))
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := withFleetObserverClaim(ctx, typed, "mgmt", "fleet", false, io.Discard, func(work context.Context, claim *fleetObserverClaim) error {
				require.NotNil(t, claim)
				require.NoError(t, claim.ConfirmHeld(work))
				if result == context.Canceled {
					cancel()
				}
				return result
			})
			require.ErrorIs(t, err, result)
			lease, err := PeekClaim(t.Context(), typed, ns)
			require.NoError(t, err)
			require.Nil(t, lease)
		})
	}
}

func TestFleetObserverWriteRefusesLostClaim(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	ctx := t.Context()
	typed := fake.NewClientset()
	err = withFleetObserverClaim(ctx, typed, "mgmt", "fleet", false, io.Discard, func(work context.Context, claim *fleetObserverClaim) error {
		leases := typed.CoordinationV1().Leases(ns)
		lease, err := leases.Get(ctx, claimLeaseName, metav1.GetOptions{})
		require.NoError(t, err)
		holder := "another-operator"
		lease.Spec.HolderIdentity = &holder
		_, err = leases.Update(ctx, lease, metav1.UpdateOptions{})
		require.NoError(t, err)

		req, err := http.NewRequest(http.MethodDelete, "https://management.example", nil)
		require.NoError(t, err)
		transport := observerTransport{observerRoundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("Helm write reached the API after losing the cluster claim")
			return nil, nil
		}), work, claim}
		_, err = transport.RoundTrip(req)
		return err
	})
	require.ErrorIs(t, err, ErrClaimLost)
	lease, err := PeekClaim(ctx, typed, ns)
	require.NoError(t, err)
	require.Equal(t, "another-operator", *lease.Spec.HolderIdentity)
}

type observerRoundTripFunc func(*http.Request) (*http.Response, error)

func (f observerRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestFleetObserverAbandonedClaim(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	for _, conflict := range []bool{false, true} {
		holder := "abandoned"
		renewed := metav1.NewMicroTime(time.Now().Add(-2 * claimLeaseDuration))
		lease := &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: claimLeaseName, Namespace: ns, ResourceVersion: "17",
				Annotations: map[string]string{annotationClaimOperation: observerClaimOperation}},
			Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder, RenewTime: &renewed},
		}
		typed := fake.NewClientset(lease)
		typed.PrependReactor("*", "*", func(a ktesting.Action) (bool, runtime.Object, error) {
			if a.GetResource() != (schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1", Resource: "leases"}) {
				return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), "", errors.New("observer only"))
			}
			if a.GetVerb() == "update" {
				require.Equal(t, lease.ResourceVersion, a.(ktesting.UpdateAction).GetObject().(*coordinationv1.Lease).ResourceVersion)
				if conflict {
					return true, nil, apierrors.NewConflict(a.GetResource().GroupResource(), claimLeaseName, errors.New("renewed"))
				}
			}
			return false, nil, nil
		})
		claim, err := acquireClaim(t.Context(), typed, ns, "", "mgmt", nil, func(_ context.Context, d time.Duration) error {
			require.Equal(t, claimLeaseDuration, d)
			return nil
		})
		if conflict {
			require.True(t, apierrors.IsConflict(err), "%v", err)
			continue
		}
		require.NoError(t, err)
		require.NotEqual(t, holder, claim.Holder())
		require.NoError(t, claim.ConfirmHeld(t.Context()))
		require.NoError(t, claim.ReleaseChecked(t.Context()))
	}
}

func TestFleetObserverWriteCancellation(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	typed := fake.NewClientset()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	err = withFleetObserverClaim(ctx, typed, "mgmt", "fleet", false, &out, func(work context.Context, claim *fleetObserverClaim) error {
		transport := observerTransport{observerRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			_, limited := req.Context().Deadline()
			require.False(t, limited, "Helm write got a new deadline")
			require.NoError(t, claim.ConfirmHeld(work))
			cancel()
			return nil, context.Canceled
		}), work, claim}
		req, err := http.NewRequest(http.MethodPost, "https://management.example", nil)
		require.NoError(t, err)
		_, err = transport.RoundTrip(req)
		return err
	})
	require.ErrorIs(t, err, context.Canceled)
	lease, err := PeekClaim(t.Context(), typed, ns)
	require.NoError(t, err)
	require.NotNil(t, lease, "the cancelled write may still have taken effect")
	require.Equal(t, observerClaimOperation, lease.Annotations[annotationClaimOperation])
	require.Contains(t, out.String(), "helm history devicechain-fleet")
}
