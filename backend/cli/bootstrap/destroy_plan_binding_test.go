// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// replaceDeclarationOnLock swaps acme's declaration for a new incarnation the moment the
// destroy reaches for the cluster lock: after its plan was read and confirmed, before the lease.
func replaceDeclarationOnLock(t *testing.T, r *teardownRig, uid string) {
	t.Helper()
	dyn, _, err := teardownClients("")
	if err != nil {
		t.Fatal(err)
	}
	// The incarnation the plan is read from.
	ctx := context.Background()
	if err := dyn.Resource(instanceGVR).Delete(ctx, "acme", metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	first := declaredInstance(t, "acme", func(i *dcv1beta1.Instance) { i.UID = "original" })
	if _, err := dyn.Resource(instanceGVR).Create(ctx, first, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	previous := destroyClaimClients
	t.Cleanup(func() { destroyClaimClients = previous })
	destroyClaimClients = func(kubeContext string) (string, kubernetes.Interface, error) {
		ctx := context.Background()
		if err := dyn.Resource(instanceGVR).Delete(ctx, "acme", metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			t.Fatal(err)
		}
		if uid != "" {
			next := declaredInstance(t, "acme", func(i *dcv1beta1.Instance) { i.UID = types.UID(uid) })
			if _, err := dyn.Resource(instanceGVR).Create(ctx, next, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		return previous(kubeContext)
	}
}

// 🔴 THE PLAN AND THE PROMPT COME BEFORE THE LEASE. Another operator can destroy and rebuild
// the instance in between; the first destroy must then stop before its first change instead
// of tearing down the replacement on the old plan. Control: the same incarnation found under
// the lease destroys.
func TestADestroyRefusesADeclarationReplacedAfterItsPlan(t *testing.T) {
	for _, tc := range []struct{ name, uid string }{{"rebuilt", "replacement"}, {"removed", ""}, {"control", "original"}} {
		t.Run(tc.name, func(t *testing.T) {
			r := archiveRig(t, testArchivePath)
			replaceDeclarationOnLock(t, r, tc.uid)
			out, err := r.destroy(t, false)
			if tc.uid == "original" {
				// The same incarnation under the lease: the destroy goes ahead.
				if err != nil || !r.stateRemoved() {
					t.Fatalf("control: err = %v, state removed %v\n%s", err, r.stateRemoved(), out)
				}
				return
			}
			if !errors.Is(err, errDestroyPlanStale) {
				t.Fatalf("err = %v, want the stale plan refused\n%s", err, out)
			}
			for _, call := range r.calls {
				if strings.HasPrefix(call, "tofu destroy") || strings.HasPrefix(call, "delete namespace") {
					t.Fatalf("%q ran after the declaration changed: %v", call, r.calls)
				}
			}
			if len(r.releases(t)) != 1 || r.stateRemoved() {
				t.Fatalf("the refused destroy changed something: releases %v, state removed %v", r.releases(t), r.stateRemoved())
			}
			if markerExists(t, r.home, "acme") {
				t.Error("the refused destroy left a destroy marker, which bootstrap and upgrade would refuse over")
			}
			if _, err := os.Stat(filepath.Join(r.home, ".devicechain", "instances", "acme", recordedArchiveFile)); err == nil {
				t.Error("the refused destroy recorded an archive plan")
			}
			if strings.Contains(out, "did not finish") {
				t.Errorf("a refusal before the first change was reported as an unfinished destroy:\n%s", out)
			}
		})
	}
}

// A destroy that only met another operator's lock removed nothing, so it leaves no marker
// for bootstrap and upgrade to refuse over. A marker an earlier, unfinished destroy left stays.
func TestAContendedDestroyLeavesNoNewMarker(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "acme")}, nil, "acme")
		r.withInstallRecord(t, false)
		if earlier {
			if err := writeDestroyMarker("acme"); err != nil {
				t.Fatal(err)
			}
		}
		holder, err := AcquireClaim(t.Context(), r.typed, testClaimNS, "other", testKubeContext)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.destroy(t, false)
		holder.Release(t.Context())
		var held *ClaimHeldError
		if !errors.As(err, &held) {
			t.Fatalf("earlier=%v: err = %v, want the contention refused", earlier, err)
		}
		if got := markerExists(t, r.home, "acme"); got != earlier {
			t.Errorf("earlier=%v: marker present = %v after a contended destroy", earlier, got)
		}
	}
}

// The archive a destroy records names the incarnation it confirmed against, so a resumed
// run can tell its own record from an earlier incarnation's.
func TestTheRecordedArchiveCarriesItsIncarnation(t *testing.T) {
	fakeHome(t)
	plan := archivePlan{Action: archiveRemove, Bucket: testArchiveBucket, Prefix: testArchivePath + "/",
		Endpoint: inClusterEndpoint, declaration: declarationSeen{read: true, present: true, uid: "first"}}
	if err := recordArchivePlan("acme", plan); err != nil {
		t.Fatal(err)
	}
	got, err := readRecordedArchive("acme")
	if err != nil || got == nil || got.Declaration != "first" {
		t.Fatalf("recorded %+v, err %v: want the declaration UID kept with the archive", got, err)
	}
}
