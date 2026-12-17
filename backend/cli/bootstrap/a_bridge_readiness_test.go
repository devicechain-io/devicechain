// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/fatih/color"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	k8stesting "k8s.io/client-go/testing"
)

const (
	readinessPrefix = "  warning: v2.0 readiness: "
	nginxWarning    = "ingress-nginx is DEPRECATED and this instance still depends on it. Before upgrading to v2.0, run " +
		"`dcctl upgrade --ingress-controller auto` (or `gateway`), move DNS to Traefik, then run `dcctl upgrade --drop-legacy-ingress`."
	oauthWarning = "user-management has observed client_credentials requests with a resource but no scope. " +
		"v2.0 will reject these requests by default with invalid_scope. Update affected clients to request an explicit scope, " +
		"or omit resource when an unbound token is required."
	incompleteWarning = "could not check all user-management replicas for unscoped client_credentials requests. " +
		"Check the OAuth counter in your monitoring system before upgrading to v2.0."
	oauthCounter = "devicechain_usermanagement_oauth_unscoped_client_credentials_total"
	positiveBody = "# TYPE " + oauthCounter + " counter\n" + oauthCounter + `{verdict="would_reject"} 1` + "\n"
	zeroBody     = oauthCounter + `{verdict="would_reject"} 0` + "\n"
)

func TestReadinessBuild(t *testing.T) {
	old := DefaultImageVersion
	t.Cleanup(func() { DefaultImageVersion = old })
	for _, tc := range []struct {
		embedded, build string
		want            bool
	}{
		{"dev", "1.18.0-rc.1", true},
		{"v1.18.2", "dev", true},
		{"v1.17.1", "1.17.1", false},
		{"dev", "dev", false},
		{"v2.0.0", "1.18.0", false},
		{"v1.18.0", "2.0.0-rc.1", false},
	} {
		DefaultImageVersion = tc.embedded
		opts := UpgradeOptions{Options: Options{ImageVersion: "v1.18.0"}, DcctlVersion: tc.build}
		if opts.checkV2Readiness() != tc.want {
			t.Errorf("build %s / %s: want readiness %v", tc.embedded, tc.build, tc.want)
		}
		opts.EnableAreas = []string{"automation"}
		if opts.checkV2Readiness() {
			t.Error("enable-area ran readiness")
		}
		opts.EnableAreas, opts.DisableArea = nil, "automation"
		if opts.checkV2Readiness() {
			t.Error("disable-area ran readiness")
		}
	}
}

// Run a real rehearsal. On the live path stop at the lock, proving that the
// same subsequent error survives and that every warning precedes the first write.
func TestReadinessUpgrade(t *testing.T) {
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	betaWarning := betaReadinessWarning(testKubeContext)
	for _, tc := range []struct {
		name               string
		nginx, oauth, beta bool
		denied             bool
		want               []string
	}{
		{"clean", false, false, false, false, nil},
		{"nginx", true, false, false, false, []string{nginxWarning}},
		{"oauth", false, true, false, false, []string{oauthWarning}},
		{"beta", false, false, true, false, []string{betaWarning}},
		{"all", true, true, true, false, []string{nginxWarning, oauthWarning, betaWarning}},
		{"denied", false, false, true, true, []string{betaWarning, incompleteWarning}},
		{"partial", false, true, false, true, []string{oauthWarning, incompleteWarning}},
	} {
		for _, dry := range []bool{true, false} {
			t.Run(tc.name+map[bool]string{true: "/dry", false: "/live"}[dry], func(t *testing.T) {
				crd := bridgeTestCRD()
				if tc.beta {
					crd = betaStorageCRD()
				}
				dyn := bridgeTestDynamic(t, crd)
				typed := bridgeTestTyped(ns, readinessPod("a"), readinessPod("b"))
				if !tc.beta {
					addBridgeTestCheckpoint(t, typed, ns, crd)
				}
				typed.ClearActions()
				st := compactState(true)
				st.Instance, st.FromImageVersion, st.ImageVersion = "i", "v1.17.1", "v1.18.0"
				st.SkipInfrastructure, st.LiveVolumes.JetStream = true, "100Gi"
				runBridgeUpgradeToEntry(t, dyn, typed, st)
				cfg, _ := inMemoryHelm(t)
				oldHelm, oldClaim, oldMetrics := helmActionConfigFor, claimClientsFor, userManagementMetrics
				t.Cleanup(func() {
					helmActionConfigFor, claimClientsFor, userManagementMetrics = oldHelm, oldClaim, oldMetrics
				})
				helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
				var log strings.Builder
				ctx := withRun(t.Context(), &installRun{con: console{out: &log}})
				stop := errors.New("reached upgrade lock")
				claimClientsFor = func(string) (string, kubernetes.Interface, error) {
					if strings.Count(log.String(), readinessPrefix) != len(tc.want) {
						t.Error("warnings missing before the lock")
					}
					return "", nil, stop
				}
				userManagementMetrics = func(_ context.Context, _ kubernetes.Interface, namespace, pod string) ([]byte, error) {
					if namespace != InstanceNamespace("i") {
						t.Errorf("metrics namespace = %s", namespace)
					}
					if pod == "a" && tc.denied {
						return nil, errors.New("proxy denied")
					}
					if pod == "b" && tc.oauth {
						return []byte(positiveBody), nil
					}
					return []byte(zeroBody), nil
				}
				st.IngressController = frontEndGateway
				if tc.nginx {
					st.IngressController, st.gatewayClassAvailable = frontEndNginx, true
				}
				err := Upgrade(ctx, localProvider{}, UpgradeOptions{
					Options:      Options{Instance: "i", KubeContext: testKubeContext, ImageVersion: st.ImageVersion, DryRun: dry},
					DcctlVersion: "1.18.0-rc.1", AllowSkippedMinor: true, SkipInfrastructure: true,
				})
				if (dry && err != nil) || (!dry && !errors.Is(err, stop)) {
					t.Fatalf("upgrade outcome changed: %v", err)
				}
				for _, want := range tc.want {
					if strings.Count(log.String(), readinessPrefix+want) != 1 {
						t.Errorf("want once %q, got %q", want, log.String())
					}
				}
				if strings.Count(log.String(), readinessPrefix) != len(tc.want) {
					t.Errorf("unexpected warnings: %s", log.String())
				}
				if len(dyn.Actions()) != 1 || !dyn.Actions()[0].Matches("get", "customresourcedefinitions") {
					t.Errorf("expected only the original CRD preflight: %v", dyn.Actions())
				}
				assertV2EntryReadOnly(t, typed.Actions())
			})
		}
	}
}

func readinessPod(name string) *corev1.Pod {
	return skipAreaPod(name, "user-management", DefaultImageRegistry+"/user-management:v1.17.1", corev1.PodRunning)
}

const withoutTraefikWarning = "ingress-nginx is DEPRECATED and this instance still depends on it. Run the v1.18 `dcctl install` to add Traefik, " +
	"then `dcctl upgrade --ingress-controller auto` to start the cutover (a recorded nginx choice survives a plain upgrade). " +
	"Verify through the Gateway, move DNS to Traefik, and run `dcctl upgrade --drop-legacy-ingress` before v2.0."

const cutoverWarning = "ingress-nginx is DEPRECATED and still serves this instance alongside the Gateway. " +
	"Move DNS to Traefik, then run `dcctl upgrade --drop-legacy-ingress` before v2.0."

func TestReadinessIngress(t *testing.T) {
	old := stdConsole
	t.Cleanup(func() { stdConsole = old })
	var log strings.Builder
	stdConsole = console{out: &log}
	nginxOnly := frontEndFacts{clusterFrontEnd: clusterFrontEnd{NginxClass: true}, InstanceHasIngress: true}
	gatewayOnly := frontEndFacts{clusterFrontEnd: bothControllers.clusterFrontEnd}
	for _, tc := range []struct {
		name, recorded, flag string
		facts                frontEndFacts
		drop                 bool
		override, want       string
	}{
		{"recorded", frontEndNginx, "", bothControllers, false, frontEndNginx, nginxWarning},
		{"recorded nginx without Traefik", frontEndNginx, "", nginxOnly, false, frontEndNginx, withoutTraefikWarning},
		{"without Traefik", "", "", nginxOnly, false, "", withoutTraefikWarning},
		{"cutover", "", "", bothControllers, false, "", cutoverWarning},
		{"Gateway alone", "", "", gatewayOnly, false, "", ""},
		{"recorded Gateway cutover", frontEndGateway, "", bothControllers, false, frontEndGateway, cutoverWarning},
		{"recorded Gateway alone", frontEndGateway, "", gatewayOnly, false, frontEndGateway, ""},
		{"clear nginx", frontEndNginx, frontEndAuto, bothControllers, false, "", cutoverWarning},
		{"replace nginx", frontEndNginx, frontEndGateway, bothControllers, false, frontEndGateway, cutoverWarning},
		{"replace Gateway", frontEndGateway, frontEndNginx, bothControllers, false, frontEndNginx, nginxWarning},
		{"select nginx", "", frontEndNginx, bothControllers, false, frontEndNginx, nginxWarning},
		{"drop legacy", frontEndGateway, "", bothControllers, true, frontEndGateway, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log.Reset()
			opts := UpgradeOptions{Options: Options{IngressController: tc.flag, DropLegacyIngress: tc.drop}, DcctlVersion: "1.18.0"}
			if tc.drop {
				stubGatewayCertificates(t, readyGatewayCert(InstanceNamespace("prod")), nil)
			}
			st := hydrateUpgrade(t, opts, map[string]string{AnnotationIngressController: tc.recorded}, tc.facts)
			require.NotContains(t, log.String(), "DEPRECATED")
			require.Equal(t, tc.override, st.IngressControllerOverride)
			require.Equal(t, tc.recorded != tc.override, st.IngressControllerChange)
			controller := frontEndGateway
			if tc.want == nginxWarning || tc.want == withoutTraefikWarning {
				controller = frontEndNginx
			}
			require.Equal(t, controller, st.IngressController)
			require.Equal(t, tc.want == cutoverWarning, st.LegacyIngress)
			if tc.drop {
				values := ingressValues(st)
				require.Equal(t, frontEndGateway, values["controller"])
				require.NotContains(t, values, "legacy")
				require.Equal(t, map[string]any{"tlsSecretName": gatewayCutoverSecret}, values["gateway"])
			}
			want := ""
			if tc.want != "" {
				want = readinessPrefix + tc.want + "\n"
			}
			checkReadinessTranscript(t, bridgeTestTyped(testClaimNS), betaStorageCRD(), st,
				want+readinessPrefix+betaReadinessWarning(st.KubeContext)+"\n"+readinessPrefix+incompleteWarning+"\n")
		})
	}
}

func betaReadinessWarning(kubeContext string) string {
	return "the Instance CRD still stores v1beta1. Run the v1.18 `dcctl install` to switch storage to v1, " +
		"then run `dcctl instances rewrite-storage --kube-context " + kubeContext + "` before upgrading to v2.0."
}

func checkReadinessTranscript(t *testing.T, typed kubernetes.Interface, crd *apiextensionsv1.CustomResourceDefinition, st *State, want string) {
	t.Helper()
	old := color.NoColor
	defer func() { color.NoColor = old }()
	color.NoColor = true
	var log strings.Builder
	ctx := withRun(t.Context(), &installRun{con: console{out: &log}})
	warnV2Readiness(ctx, typed, crd, st)
	require.Equal(t, want, log.String())
}

func checkReadinessWarnings(t *testing.T, want string, pods ...runtime.Object) {
	t.Helper()
	ns, err := operator.Namespace()
	require.NoError(t, err)
	typed := bridgeTestTyped(ns, pods...)
	crd := bridgeTestCRD()
	addBridgeTestCheckpoint(t, typed, ns, crd)
	checkReadinessTranscript(t, typed, crd, &State{Instance: "i", IngressController: frontEndGateway}, want)
}

type readinessFindings struct {
	nginx, beta, oauth, incomplete bool
}

func TestReadinessDoesNotMutateUpgradeState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		findings readinessFindings
		want     string
	}{
		{"nginx", readinessFindings{nginx: true}, nginxWarning},
		{"storage", readinessFindings{beta: true}, betaReadinessWarning("prod")},
		{"oauth", readinessFindings{oauth: true}, oauthWarning},
		{"incomplete", readinessFindings{incomplete: true}, incompleteWarning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkReadinessState(t, tc.findings, readinessPrefix+tc.want+"\n")
		})
	}
}

func TestReadinessExactOutput(t *testing.T) {
	all := readinessFindings{nginx: true, beta: true, oauth: true, incomplete: true}
	checkReadinessState(t, all, readinessPrefix+nginxWarning+"\n"+
		readinessPrefix+betaReadinessWarning("prod")+"\n"+
		readinessPrefix+oauthWarning+"\n"+
		readinessPrefix+incompleteWarning+"\n")
}

func checkReadinessState(t *testing.T, findings readinessFindings, want string) {
	t.Helper()
	ns, err := operator.Namespace()
	require.NoError(t, err)
	old := userManagementMetrics
	t.Cleanup(func() { userManagementMetrics = old })
	// Construct the snapshot separately so nested maps and slices cannot alias.
	state := func() *State {
		st := compactState(true)
		st.Instance, st.KubeContext = "i", "prod"
		st.TrustedProxies = []string{"10.0.0.0/8"}
		st.IngressController, st.gatewayClassAvailable = frontEndGateway, true
		if findings.nginx {
			st.IngressController, st.IngressControllerOverride = frontEndNginx, frontEndNginx
		}
		return st
	}
	st, before := state(), state()
	typed := bridgeTestTyped(ns, readinessPod("a"), readinessPod("b"))
	crd := bridgeTestCRD()
	userManagementMetrics = func(_ context.Context, _ kubernetes.Interface, _, pod string) ([]byte, error) {
		if pod == "a" && findings.oauth {
			return []byte(positiveBody), nil
		}
		if pod == "b" && findings.incomplete {
			return nil, errors.New("denied")
		}
		return []byte(zeroBody), nil
	}
	if findings.beta {
		crd = betaStorageCRD()
	} else {
		addBridgeTestCheckpoint(t, typed, ns, crd)
	}
	checkReadinessTranscript(t, typed, crd, st, want)
	if !reflect.DeepEqual(before, st) {
		t.Fatal("readiness changed the hydrated upgrade state")
	}
}

func TestReadinessStorage(t *testing.T) {
	ns, err := operator.Namespace()
	if err != nil {
		t.Fatal(err)
	}
	const proof = "Instance storage reports v1, but the completed rewrite or fresh-install record could not be verified. " +
		"Check the storage checkpoint and follow the recovery guidance from `dcctl instances rewrite-storage --kube-context prod` before upgrading to v2.0."
	for _, tc := range []struct{ name, want string }{
		{"complete", ""},
		{"fresh", ""},
		{"mixed", "Instance storage migration is incomplete. Run `dcctl instances rewrite-storage --kube-context prod` to finish the migration before upgrading to v2.0."},
		{"missing", proof},
		{"unfinished", proof},
		{"foreign", proof},
		{"denied", "could not verify Instance storage migration evidence. Check access to the operator namespace and the storage checkpoint before upgrading to v2.0."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			crd := bridgeTestCRD()
			typed := bridgeTestTyped(ns)
			switch tc.name {
			case "mixed":
				crd.Status.StoredVersions = []string{"v1beta1", "v1"}
			case "fresh":
				if err := recordFreshV1Storage(t.Context(), bridgeTestDynamic(t, crd), typed, ns, string(crd.UID)); err != nil {
					t.Fatal(err)
				}
			case "denied":
				typed.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, errors.New("denied")
				})
			case "complete", "foreign", "unfinished":
				addBridgeTestCheckpoint(t, typed, ns, crd)
				if tc.name == "foreign" {
					crd.UID = "replacement"
				}
				if tc.name == "unfinished" {
					cms := typed.CoreV1().ConfigMaps(ns)
					cm, err := cms.Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					cm.Data["state"] = "started"
					if _, err := cms.Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			typed.ClearActions()
			if got := storageReadiness(t.Context(), typed, crd, "prod"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			want := ""
			if tc.want != "" {
				want = readinessPrefix + tc.want + "\n"
			}
			checkReadinessTranscript(t, typed, crd, &State{Instance: "i", KubeContext: "prod"}, want+readinessPrefix+incompleteWarning+"\n")
			assertV2EntryReadOnly(t, typed.Actions())
		})
	}
}

func TestReadinessOAuthSamples(t *testing.T) {
	for _, tc := range []struct {
		body              string
		positive, checked bool
	}{
		{positiveBody, true, true},
		{oauthCounter + `{other="test",verdict="would_reject"} 2e+00` + "\n", true, true},
		{zeroBody, false, true},
		{oauthCounter + `{verdict="rejected"} 1` + "\n", false, true},
		{"other_" + positiveBody[strings.Index(positiveBody, "\n")+1:], false, true},
		{"up 1\n", false, true},
		{"broken{", false, false},
		{positiveBody + "broken{\n", true, false},
	} {
		if got, ok := unscopedSample([]byte(tc.body)); got != tc.positive || ok != tc.checked {
			t.Errorf("%q: got (%v, %v), want (%v, %v)", tc.body, got, ok, tc.positive, tc.checked)
		}
	}
}

func TestReadinessMalformedAfterPositiveWarnsBoth(t *testing.T) {
	old := userManagementMetrics
	t.Cleanup(func() { userManagementMetrics = old })
	userManagementMetrics = func(context.Context, kubernetes.Interface, string, string) ([]byte, error) {
		return []byte(positiveBody + "broken{\n"), nil
	}
	hit, ok := unscopedClientCredentials(t.Context(), bridgeTestTyped(testClaimNS, readinessPod("a")), "i")
	if !hit || ok {
		t.Errorf("got (%v, %v), want (true, false): both the finding and the incomplete note must surface", hit, ok)
	}
}

func TestReadinessMetricsSizeLimit(t *testing.T) {
	if raw, err := readMetricsLimited(strings.NewReader(positiveBody)); err != nil || string(raw) != positiveBody {
		t.Fatalf("small body: %q, %v", raw, err)
	}
	if _, err := readMetricsLimited(strings.NewReader(strings.Repeat("x", readinessLimit+1))); !errors.Is(err, errMetricsTooLarge) {
		t.Errorf("oversize body: got %v, want errMetricsTooLarge", err)
	}
	if raw, err := readMetricsLimited(strings.NewReader(strings.Repeat("x", readinessLimit))); err != nil || len(raw) != readinessLimit {
		t.Errorf("exact-limit body: %d, %v", len(raw), err)
	}
}

func TestReadinessReplicaSelectionAndDeadline(t *testing.T) {
	other, terminal, unrelated := readinessPod("other"), readinessPod("done"), readinessPod("elsewhere")
	other.Labels[areaLabel] = "event-management"
	terminal.Status.Phase = corev1.PodSucceeded
	unrelated.Namespace = InstanceNamespace("another")
	typed := bridgeTestTyped(testClaimNS, other, terminal, unrelated)
	old := userManagementMetrics
	t.Cleanup(func() { userManagementMetrics = old })
	userManagementMetrics = func(ctx context.Context, _ kubernetes.Interface, _, pod string) ([]byte, error) {
		switch pod {
		case "slow":
			<-ctx.Done()
			return nil, ctx.Err()
		case "hit":
			return []byte(positiveBody), nil
		case "lost":
			return nil, errors.New("node unreachable")
		default:
			t.Errorf("unexpected replica %s", pod)
			return nil, nil
		}
	}
	if hit, ok := unscopedClientCredentials(t.Context(), typed, "i"); hit || ok {
		t.Error("no live replica should give an incomplete observation")
	}
	// NodeLost can mark a still-serving replica Failed. Its counter remains unverified.
	lost := readinessPod("lost")
	lost.Status.Phase, lost.Status.Reason = corev1.PodFailed, "NodeLost"
	checkReadinessWarnings(t, readinessPrefix+oauthWarning+"\n"+readinessPrefix+incompleteWarning+"\n", readinessPod("hit"), lost)
	typed = bridgeTestTyped(testClaimNS, readinessPod("slow"), readinessPod("hit"))
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		hit, ok := unscopedClientCredentials(t.Context(), typed, "i")
		if !hit || ok || time.Since(start) != 5*time.Second {
			t.Errorf("partial observation = %v, %v after %v", hit, ok, time.Since(start))
		}
	})
}
