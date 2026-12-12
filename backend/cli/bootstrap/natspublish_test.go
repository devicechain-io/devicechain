// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"go/ast"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// The expiry on the declaration is the expiry of the certificate in the Secret, for the
// bootstrap's placement and for an upgrade's renewal alike.
func TestPublishedExpiryIsTheCertificateInTheSecret(t *testing.T) {
	minted := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	c, st := anInstanceWithBrokerMaterialMintedAt(t, minted, 1)
	dyn := declarationClient(declaredInstance(t, testInstance, nil))

	if err := publishBrokerExpiryFromSecret(t.Context(), c, dyn, st, false); err != nil {
		t.Fatal(err)
	}
	got := readBack(t, dyn, testInstance)
	wantLeaf := minted.Add(natsLeafValidity).Format(time.RFC3339)
	wantCA := minted.Add(natsCAValidity).Format(time.RFC3339)
	if v := got.Annotations[dcv1beta1.AnnotationBrokerCertificateNotAfter]; v != wantLeaf {
		t.Errorf("leaf expiry = %q, want %q", v, wantLeaf)
	}
	if v := got.Annotations[dcv1beta1.AnnotationBrokerCANotAfter]; v != wantCA {
		t.Errorf("authority expiry = %q, want %q", v, wantCA)
	}
	if got.Annotations[dcv1beta1.AnnotationPhase] != dcv1beta1.PhaseReady {
		t.Errorf("publishing disturbed the phase: %v", got.Annotations)
	}
}

// 🔴 A RENEWAL MUST MOVE THE PUBLISHED DATE. The failure this guards is the quiet one: a
// renewal that re-issues the certificate and leaves the old date on the declaration
// reports an expiring instance for a certificate that was just replaced.
func TestARenewalMovesThePublishedExpiry(t *testing.T) {
	// Minted 340 days ago, so an upgrade now is inside the renewal window.
	minted := time.Now().UTC().Add(-340 * 24 * time.Hour).Truncate(time.Second)
	c, st := anInstanceWithBrokerMaterialMintedAt(t, minted, 1)
	dyn := declarationClient(declaredInstance(t, testInstance, nil))
	if err := publishBrokerCertificateExpiry(t.Context(), c, dyn, st); err != nil {
		t.Fatal(err)
	}
	before := readBack(t, dyn, testInstance).Annotations[dcv1beta1.AnnotationBrokerCertificateNotAfter]

	if _, err := renewBrokerCertificate(t.Context(), c, st); err != nil {
		t.Fatalf("renewing: %v", err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	if err := publishBrokerCertificateExpiry(t.Context(), c, dyn, st); err != nil {
		t.Fatal(err)
	}
	after := readBack(t, dyn, testInstance).Annotations[dcv1beta1.AnnotationBrokerCertificateNotAfter]
	b, _ := time.Parse(time.RFC3339, before)
	a, err := time.Parse(time.RFC3339, after)
	if err != nil {
		t.Fatalf("published expiry %q: %v", after, err)
	}
	if !a.After(b.Add(300 * 24 * time.Hour)) {
		t.Errorf("published expiry went %s -> %s; a renewal should move it about a year on", before, after)
	}
}

func TestRerunWithholdsBrokerExpiryAfterASkippedRestart(t *testing.T) {
	ctx := t.Context()
	c, st := anInstanceWithBrokerMaterialMintedAt(t, time.Now().UTC().Add(-340*24*time.Hour), 3)
	dyn := declarationClient(declaredInstance(t, testInstance, nil))
	oldExpiry := brokerLeaf(t, c).NotAfter
	if err := publishBrokerCertificateExpiry(ctx, c, dyn, st); err != nil {
		t.Fatal(err)
	}

	// The previous run wrote the new leaf while the StatefulSet was absent and skipped the restart.
	ns := InstanceNamespace(st.Instance)
	sets := c.AppsV1().StatefulSets(ns)
	sts, err := sets.Get(ctx, natsStatefulSetName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sets.Delete(ctx, sts.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if restarted, err := renewBrokerCertificate(ctx, c, st); err != nil || restarted || statefulSetPatched(c) {
		t.Fatalf("previous renewal restarted or failed: restarted=%t, err=%v", restarted, err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	newExpiry := brokerLeaf(t, c).NotAfter
	if !newExpiry.After(oldExpiry) {
		t.Fatal("previous renewal did not write a fresh leaf")
	}
	if _, err := sets.Create(ctx, sts, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	// One of the old pods still serves the old leaf even though the other two have switched.
	stalePod := sts.Name + "-2"
	brokerHotRenewTimeout = 20 * time.Millisecond
	brokerServedNotAfter = func(_ context.Context, _ kubernetes.Interface, _, pod string) (time.Time, error) {
		if pod == stalePod {
			return oldExpiry, nil
		}
		return newExpiry, nil
	}
	if restarted, err := renewBrokerCertificate(ctx, c, st); err != nil || restarted {
		t.Fatalf("rerun should skip reissuance for a fresh leaf: restarted=%t, err=%v", restarted, err)
	}
	err = publishBrokerCertificateExpiry(ctx, c, dyn, st)
	if got := readBack(t, dyn, testInstance).Annotations[dcv1beta1.AnnotationBrokerCertificateNotAfter]; got != oldExpiry.Format(time.RFC3339) {
		t.Fatalf("rerun published unverified expiry %q, want the previous expiry %s", got, oldExpiry.Format(time.RFC3339))
	}
	if err == nil || !strings.Contains(err.Error(), stalePod) {
		t.Fatalf("want an expiry verification error naming %s, got %v", stalePod, err)
	}
}

// With nothing to publish from, or nowhere to publish it, nothing is written and nothing
// fails: the operator reports that as Unknown.
func TestPublishingWithNoSecretOrNoDeclarationIsQuiet(t *testing.T) {
	c, st := anInstanceWithBrokerMaterialMintedAt(t, time.Now().UTC(), 1)

	// No declaration.
	if err := publishBrokerCertificateExpiry(t.Context(), c, declarationClient(), st); err != nil {
		t.Errorf("no declaration: %v", err)
	}

	// No Secret.
	empty, st2 := anInstanceWithBrokerMaterialMintedAt(t, time.Now().UTC(), 1)
	if err := empty.CoreV1().Secrets(InstanceNamespace(st2.Instance)).Delete(t.Context(), natsReleaseName+"-tls", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	dyn := declarationClient(declaredInstance(t, testInstance, nil))
	if err := publishBrokerCertificateExpiry(t.Context(), empty, dyn, st2); err != nil {
		t.Errorf("no Secret: %v", err)
	}
	if _, has := readBack(t, dyn, testInstance).Annotations[dcv1beta1.AnnotationBrokerCertificateNotAfter]; has {
		t.Error("an expiry was published with no certificate to read it from")
	}
}

// 🔴 A RESTART THAT DOES NOT FINISH MUST NOT PUBLISH THE NEW DATE. The pods still present the
// old leaf, so the older, more pessimistic date has to stay on the declaration. Upgrade needs a
// cluster, so this holds the order on the source: the publish comes after the restart wait,
// and outside its `if restarted` (an upgrade that renews nothing still publishes).
func TestTheExpiryIsPublishedOnlyAfterTheBrokerRestartIsWaitedOn(t *testing.T) {
	upgrade, fset := upgradeFuncDecl(t)
	var waitPos, pubPos int
	ast.Inspect(upgrade.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok {
				switch id.Name {
				case "waitForBrokerRollout":
					waitPos = fset.Position(call.Pos()).Offset
				case "publishBrokerCertificateExpiry":
					pubPos = fset.Position(call.Pos()).Offset
				}
			}
		}
		return true
	})
	if waitPos == 0 || pubPos == 0 {
		t.Fatalf("Upgrade must call both the restart wait (%d) and the publish (%d)", waitPos, pubPos)
	}
	if pubPos < waitPos {
		t.Error("Upgrade publishes the certificate's expiry before it waits for the restarted broker")
	}
	calls, guards := guardsOf(upgrade, "publishBrokerCertificateExpiry")
	if calls != 1 || len(guards[0]) != 0 {
		t.Errorf("the publish must run once, unconditionally on a restart; got %d call(s) under %v", calls, guards)
	}
}
