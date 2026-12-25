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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// 🔴 AN INSTANCE BUILT BEFORE THE CREDENTIALS MOVED MUST BE REFUSED, NOT UPGRADED.
//
// Its state still manages the resources that used to hold those credentials, and this
// configuration no longer declares them — so the apply would not fail, it would
// SUCCEED, having deleted the Secret the database authenticates its own services with
// and the certificate authority the broker's clients trust.
//
// The address here is a literal for the same reason the list is: it names a resource
// that no longer exists in this tree, so nothing would fail to compile if it moved.
func TestAnInstanceBuiltBeforeTheCutoverIsRefused(t *testing.T) {
	f := &fakeState{addresses: []string{"module.cnpg_rdb.kubernetes_secret_v1.app"}}

	err := checkNoRetiredInfrastructure(context.Background(), f, "prod")
	if err == nil {
		t.Fatal("an instance whose state still holds the retired credentials was accepted: " +
			"the apply would delete them")
	}
	for _, want := range []string{
		"module.cnpg_rdb.kubernetes_secret_v1.app", // which resource
		"dcctl destroy prod",                       // what to do about it
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
}

// ...and the counterweight, which is the half that makes the fence a guard rather
// than a ban: an instance with none of them must pass.
func TestAnInstanceBuiltAfterTheCutoverPasses(t *testing.T) {
	f := &fakeState{addresses: []string{
		"module.namespace.kubernetes_namespace_v1.this[0]",
		"module.cnpg_rdb.helm_release.cluster",
	}}
	if err := checkNoRetiredInfrastructure(context.Background(), f, "prod"); err != nil {
		t.Errorf("a current instance was refused: %v", err)
	}
}

// 🔴 EVERY RETIRED ADDRESS MUST BE FENCED, not just the first one anybody thought of.
// A missing entry is a silent hole: that one resource is destroyed on an apply that
// reports success. Each is exercised on its own, so a list that happens to catch an
// instance through a DIFFERENT entry does not hide a missing one.
func TestEveryRetiredResourceIsFenced(t *testing.T) {
	for _, address := range []string{
		"module.cnpg_rdb.kubernetes_secret_v1.app",
		"module.cnpg_tsdb.kubernetes_secret_v1.app",
		"module.object_store[0].kubernetes_secret_v1.credentials",
		"module.nats.tls_private_key.ca[0]",
		"module.nats.tls_self_signed_cert.ca[0]",
		"module.nats.tls_private_key.server[0]",
		"module.nats.tls_cert_request.server[0]",
		"module.nats.tls_locally_signed_cert.server[0]",
		"module.nats.kubernetes_secret_v1.nats_tls[0]",
	} {
		t.Run(address, func(t *testing.T) {
			f := &fakeState{addresses: []string{address}}
			if err := checkNoRetiredInfrastructure(context.Background(), f, "prod"); err == nil {
				t.Errorf("state holding %s was accepted, so an apply would destroy it silently",
					address)
			}
		})
	}
}

// 🔴 "CANNOT TELL" IS NOT "NOTHING RETIRED HERE". A state that will not read is
// exactly when guessing is worst: the guess that lets the run continue is the one
// that deletes the credentials.
func TestAnUnreadableStateStopsTheRunRatherThanPassingTheFence(t *testing.T) {
	boom := errors.New("state file is corrupt")
	err := checkNoRetiredInfrastructure(context.Background(), &fakeState{showErr: boom}, "prod")
	if err == nil {
		t.Fatal("an unreadable state passed the fence")
	}
	if !errors.Is(err, boom) {
		t.Errorf("the failure lost its cause: %v", err)
	}
}

// 🔴 THE QUESTION THIS FILE'S DESIGN HAS TO ANSWER: DOES ANYTHING STILL REACH THE
// TAKEOVER?
//
// adoptChartWrittenInstanceConfig exists so an operator whose CHART wrote the
// configuration Secret is not forced to rebuild. The fence refuses instances built
// before the credentials moved. If those were the same population, the takeover
// would be code that cannot run — constructed correctly, connected to nothing — and
// it should be deleted rather than explained.
//
// They are NOT the same population, and this is the check that says so. The fence
// keys on OpenTofu STATE holding resources this build no longer declares. An
// instance installed with plain Helm has no such state — it has no state at all —
// so it passes the fence and reaches the takeover with a chart-written Secret.
//
// 🔑 THE RELEASE NAME AND NAMESPACE ARE LITERALS HERE, NOT helmReleaseName. They
// are the historical release name and namespace used by a direct chart installation.
// Reading them from dcctl's constant would stop the test from representing a release
// installed directly with Helm.
func TestTheChartWrittenTakeoverIsStillReachablePastTheFence(t *testing.T) {
	// 1. An existing direct Helm installation has no infrastructure state, so the
	//    fence does not fire on it.
	plainHelm := &fakeState{}
	if err := checkNoRetiredInfrastructure(context.Background(), plainHelm, "dctest"); err != nil {
		t.Fatalf("the fence refused an instance installed with plain Helm, which has no "+
			"infrastructure state at all: %v", err)
	}

	// 2. Its Secret carries Helm ownership metadata that the takeover recognizes.
	c := fake.NewSimpleClientset(helmWrittenConfigSecret("dc", "default"))
	if err := adoptChartWrittenInstanceConfig(context.Background(), c, "dctest", testUID, "dc", "default"); err != nil {
		t.Fatalf("taking over a plain-Helm instance's Secret: %v", err)
	}
	s, err := c.CoreV1().Secrets(InstanceNamespace("dctest")).Get(context.Background(), "dci-dctest-config", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Annotations[annotationManagedBy] != managedByDcctl {
		t.Fatal("the takeover did not claim a plain-Helm instance's Secret, so nothing " +
			"reaches it and it should be deleted rather than kept")
	}

	// 3. The counterweight: the population the fence DOES refuse never gets here, so
	//    the takeover is not what serves them. If this ever stops failing, the fence
	//    has stopped covering pre-cutover instances and the takeover is being asked
	//    to do a job it cannot do.
	preCutover := &fakeState{addresses: []string{retiredStateAddresses[0]}}
	if err := checkNoRetiredInfrastructure(context.Background(), preCutover, "dctest"); err == nil {
		t.Error("an instance built before the cutover passed the fence, so it would reach " +
			"the takeover — which cannot help it: its credentials are still OpenTofu's")
	}
}

// The existing Helm upgrade procedure documents the population covered by
// TestTheChartWrittenTakeoverIsStillReachablePastTheFence.
func TestExistingHelmUpgradeProcedureIsDocumented(t *testing.T) {
	p := filepath.Join("..", "..", "..", "docs", "docs", "deployment", "releases-and-upgrades.md")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(b), "## Upgrading an existing Helm installation {#chart-only-upgrade}")
	if !found {
		t.Fatal("missing the upgrade section for existing Helm installations")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, want := range []string{
		"helm get values dc -n default -o yaml",
		"helm upgrade dc deploy/helm/devicechain",
		"-f dc-values.yaml",
		"instance.existingSecretChecksum",
		"instance.configMountSecret",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("existing Helm upgrade procedure is missing %q", want)
		}
	}
}
