// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	k8stesting "k8s.io/client-go/testing"
)

type readinessRun struct {
	recorded, override string
	positive, denyList bool
	skipped, infra     bool
	control            bool
}

type readinessOutcome struct {
	writes     []string
	annotation string
	controller string
	legacy     bool
	secret     string
	values     map[string]any
	refusal    string
}

func TestV118ReadinessSurvivesSuccessfulClaim(t *testing.T) {
	clean := runReadinessUpgrade(t, readinessRun{})
	require.Equal(t, clean, runReadinessUpgrade(t, readinessRun{positive: true}))
	require.Equal(t, clean, runReadinessUpgrade(t, readinessRun{denyList: true}))
}

func TestReadinessPreservesDeclarationAndRouting(t *testing.T) {
	for _, tc := range []readinessRun{
		{recorded: frontEndNginx},
		{recorded: frontEndGateway, override: frontEndNginx},
		{recorded: frontEndNginx, override: frontEndGateway},
	} {
		name := tc.recorded
		if tc.override != "" {
			name += "-to-" + tc.override
		}
		t.Run(name, func(t *testing.T) {
			// Hold the route and requested change fixed, varying only the CLI build.
			tc.control = true
			control := runReadinessUpgrade(t, tc)
			tc.control = false
			require.Equal(t, control, runReadinessUpgrade(t, tc))
		})
	}
}

func TestReadinessPreservesExistingRefusals(t *testing.T) {
	clean := runReadinessUpgrade(t, readinessRun{skipped: true})
	require.Equal(t, clean, runReadinessUpgrade(t, readinessRun{skipped: true, recorded: frontEndNginx, positive: true}))
}

func TestReadinessPrecedesClaimWithInfrastructure(t *testing.T) {
	// Exercise the real planner's first refusal without opening an OpenTofu root.
	// Check the successful path's wiring too, including the nested apply.
	runReadinessUpgrade(t, readinessRun{infra: true, recorded: frontEndNginx, positive: true})
	want := []string{"warnV2Readiness", "takeUpgradeClaim", "planUpgradeInfra", "applyUpgradeInfra"}
	require.Equal(t, want, callsWithin(t, "Upgrade", want...))
}

func runReadinessUpgrade(t *testing.T, run readinessRun) readinessOutcome {
	t.Helper()
	ns, err := operator.Namespace()
	require.NoError(t, err)
	build := DefaultImageVersion
	DefaultImageVersion = "dev"
	defer func() { DefaultImageVersion = build }()
	version := "v1.17.1"
	if run.skipped {
		version = "v1.16.0"
	}
	opts := UpgradeOptions{
		Options:      Options{Instance: "i", KubeContext: testKubeContext, ImageVersion: "v1.18.0", IngressController: run.override},
		DcctlVersion: "1.18.0", SkipInfrastructure: !run.infra,
	}
	if run.control {
		opts.DcctlVersion = "1.17.1"
	}
	before := atVersion(t, DefaultImageRegistry, version)
	before.Name, before.ResourceVersion = "i", "10"
	if run.recorded != "" {
		before.Annotations[AnnotationIngressController] = run.recorded
	}
	obj, err := instanceToUnstructured(before)
	require.NoError(t, err)
	crd := bridgeTestCRD()
	dyn := bridgeTestDynamic(t, crd, obj)
	typed := bridgeTestTyped(ns, readinessPod("a"), readinessPod("b"),
		skipAreaPod("old", "event-management", DefaultImageRegistry+"/event-management:"+version, corev1.PodRunning))
	addBridgeTestCheckpoint(t, typed, ns, crd)
	rec := aCompleteInstall()
	rec.Outputs.Rdb.MaxConnections = 1000
	require.NoError(t, writeInstalled(t.Context(), typed, rec, installClock))
	st := compactState(true)
	st.Instance, st.ClusterUID, st.SkipInfrastructure = "i", testClusterUID, opts.SkipInfrastructure
	st.LiveVolumes.JetStream = "100Gi"
	st.Install, err = readInstallRecord(t.Context(), typed, testClusterUID)
	require.NoError(t, err)
	require.NoError(t, applyUpgradeDeclaration(st, before, opts))
	require.NoError(t, applyIngressControllerChoice(st, before, opts))
	oldFacts := readFrontEndFacts
	defer func() { readFrontEndFacts = oldFacts }()
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		facts := bothControllers
		facts.InstanceHasIngress = run.recorded == frontEndNginx
		facts.InstanceHasGateway = !facts.InstanceHasIngress
		return facts, nil
	}
	require.NoError(t, settleFrontEndForRun(t.Context(), st, true))
	var want []string
	if run.override == frontEndNginx || (run.recorded == frontEndNginx && run.override == "") {
		want = append(want, nginxWarning)
	} else if run.recorded == frontEndNginx {
		want = append(want, cutoverWarning)
	}
	if run.infra {
		delete(st.Values, "natsCA")
	}
	runBridgeUpgradeToEntry(t, dyn, typed, st)
	cfg, _ := inMemoryHelm(t)
	oldHelm, oldOperator, oldLogin := helmActionConfigFor, requireOperatorFor, upgradeLoginSession
	oldClients, oldMetrics := claimClientsFor, userManagementMetrics
	defer func() {
		helmActionConfigFor, requireOperatorFor, upgradeLoginSession = oldHelm, oldOperator, oldLogin
		claimClientsFor, userManagementMetrics = oldClients, oldMetrics
	}()
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
	requireOperatorFor = func(context.Context, string, string, string) error { return nil }
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error { return nil }
	var log strings.Builder
	ctx := withRun(t.Context(), &installRun{con: console{out: &log}})
	var mu sync.Mutex
	var events []string
	scrapes := map[string]int{}
	userManagementMetrics = func(_ context.Context, _ kubernetes.Interface, _, pod string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, "scrape")
		scrapes[pod]++
		if run.positive && pod == "b" {
			return []byte(positiveBody), nil
		}
		return []byte(zeroBody), nil
	}
	if run.positive {
		want = append(want, oauthWarning)
	}
	if run.denyList {
		want = append(want, incompleteWarning)
		typed.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
			if a.(k8stesting.ListAction).GetListRestrictions().Labels.String() == areaLabel+"=user-management" {
				return true, nil, errors.New("cannot list replicas")
			}
			return false, nil, nil
		})
	}
	if run.control {
		want = nil
	}
	checkWarnings := func() {
		t.Helper()
		require.Equal(t, len(want), strings.Count(log.String(), readinessPrefix), "%s", log.String())
		for _, line := range want {
			require.Equal(t, 1, strings.Count(log.String(), readinessPrefix+line+"\n"), "%s", log.String())
		}
	}
	claimClientsFor = func(string) (string, kubernetes.Interface, error) {
		checkWarnings()
		events = append(events, "claim")
		return ns, typed, nil
	}
	stop := errors.New("injected certificate read failure")
	typed.PrependReactor("get", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.GetAction).GetName() == natsReleaseName+"-tls" {
			events = append(events, "certificate")
			return true, nil, stop
		}
		return false, nil, nil
	})
	typed.ClearActions()
	err = Upgrade(ctx, localProvider{}, opts)
	checkWarnings()
	var expected []string
	if run.control || run.denyList {
		require.Empty(t, scrapes)
	} else {
		require.Equal(t, map[string]int{"a": 1, "b": 1}, scrapes)
		expected = append(expected, "scrape", "scrape")
	}
	if run.skipped || run.infra {
		if run.skipped {
			require.ErrorContains(t, err, "skips a minor release")
		} else {
			require.ErrorContains(t, err, "no broker certificate authority")
		}
		if run.infra {
			// Planning now runs under the claim, after the readiness check:
			// the claim is taken, the planner refuses, the claim is given back.
			expected = append(expected, "claim")
		}
		require.Equal(t, expected, events)
		assertV2EntryReadOnly(t, dyn.Actions())
		typedActions := typed.Actions()
		if run.infra {
			// Only the claim's lease is written, and it is given back.
			var rest []k8stesting.Action
			for _, a := range typedActions {
				if a.GetResource().Resource != "leases" {
					rest = append(rest, a)
				}
			}
			typedActions = rest
		}
		assertV2EntryReadOnly(t, typedActions)
		return readinessOutcome{refusal: err.Error()}
	}
	require.ErrorIs(t, err, stop)
	require.Equal(t, append(expected, "claim", "certificate"), events)
	after, err := readInstanceCR(ctx, dyn, st.Instance)
	require.NoError(t, err)
	require.Equal(t, opts.ImageVersion, after.Spec.ImageVersion)
	var writes []string
	for _, a := range append(typed.Actions(), dyn.Actions()...) {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			writes = append(writes, a.GetVerb()+" "+a.GetResource().Resource)
		}
	}
	return readinessOutcome{
		writes: writes, annotation: after.Annotations[AnnotationIngressController],
		controller: st.IngressController, legacy: st.LegacyIngress, secret: st.GatewayTLSSecret, values: ingressValues(st),
	}
}
