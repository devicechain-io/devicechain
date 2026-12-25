// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	coord "k8s.io/api/coordination/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
)

func TestObserverProviderGuards(t *testing.T) {
	for _, verb := range []string{"upgrade", "uninstall"} {
		t.Run(verb, func(t *testing.T) {
			for _, state := range []string{"provider", "providerIdentity", "failed", "manifest"} {
				t.Run(state, func(t *testing.T) {
					ctx := t.Context()
					cfg := fleetTestConfig()
					rel := &release.Release{Name: FleetManagerReleaseName, Namespace: "fleet", Version: 1, Info: &release.Info{Status: release.StatusDeployed}}
					c := providerInstallReady(t, false)
					fm, err := c.dyn.Resource(fleetManagerGVR).Get(ctx, fleetManagerObjectName, metav1.GetOptions{})
					require.NoError(t, err)
					dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), fm)
					c.dyn = dyn
					switch state {
					case "manifest":
						rel.Manifest = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: " + identityService
					default:
						area := state
						if area == "failed" {
							area = "provider"
						}
						rel.Config = map[string]any{area: map[string]any{"enabled": true, "private": providerDryRunCanary}}
					}
					require.NoError(t, cfg.Releases.Create(rel))
					if state == "failed" {
						require.NoError(t, cfg.Releases.Create(&release.Release{Name: rel.Name, Namespace: "fleet", Version: 2, Info: &release.Info{Status: release.StatusFailed}}))
					}
					cluster := dynamicFleetCluster{c.dyn}
					if verb == "upgrade" {
						img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
						err = installFleetManager(ctx, cfg, cluster, testFleetChart(t, img.Tag), img, FleetManagerInstallOptions{Namespace: "fleet"}, io.Discard)
					} else {
						err = uninstallFleetManager(ctx, cfg, cluster, "fleet", false, io.Discard)
					}
					if state != "manifest" {
						requireHelmProviderAdvice(t, err)
					} else {
						require.ErrorContains(t, err, "no provider "+verb+" command")
					}
					require.NotContains(t, err.Error(), providerDryRunCanary)
					original, e := cfg.Releases.Get(rel.Name, 1)
					require.NoError(t, e)
					require.Equal(t, release.StatusDeployed, original.Info.Status)
				})
			}
		})
	}
}

func TestProviderOwnershipReceipt(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	ctx := t.Context()
	api := f.k.CoreV1().ConfigMaps("fleet")
	cm, err := api.Get(ctx, lifecycleName, metav1.GetOptions{})
	require.NoError(t, err)
	raw := cm.Data[lifecycleKey]
	var s providerReceipt
	require.NoError(t, json.Unmarshal([]byte(raw), &s))
	require.Equal(t, completedPhase, s.Operation.Phase)
	require.Equal(t, h.p.digest(), s.Operation.Target)
	require.Equal(t, h.p.binding(), s.Realm)
	require.Equal(t, h.p.Identity, s.Identity)
	require.Equal(t, h.p.Fleet, s.Fleet)
	require.Equal(t, f.r.last.Version, s.Revision)
	require.Equal(t, FleetManagerReleaseName, s.Release)
	require.Equal(t, string(h.secret(t, "fleet-provider-intent").Data["fingerprint"]), s.EscrowFingerprint)
	for _, name := range providerOutputs {
		require.Equal(t, types.UID(name), s.Objects["Secret/"+name])
		for key, value := range h.secret(t, name).Data {
			if key != "fingerprint" && key != "target" && len(value) >= 16 {
				require.NotContains(t, raw, string(value))
			}
		}
	}
	for _, key := range []string{"TLSRoute/" + consoleRoute, "HTTPRoute/" + issuerRoute, "PersistentVolumeClaim/" + brokerClaim, "StatefulSet/" + brokerService, "Deployment/" + providerService, "NetworkPolicy/" + identityService, "Service/" + identityService, "ConfigMap/" + brokerService, "ServiceAccount/" + brokerService} {
		require.NotEmpty(t, s.Objects[key], key)
	}
	f.writes = nil
	f.judge("")
	require.Empty(t, f.writes)
	// A matching stamp is insufficient after a same-name recreation.
	for _, key := range []string{"Deployment/" + identityService, "TLSRoute/" + consoleRoute} {
		wanted := f.r.phases[providerPublishPhase].objects[key]
		gvr := providerResource(wanted)
		api := f.d.Resource(gvr).Namespace("fleet")
		original, e := api.Get(ctx, wanted.GetName(), metav1.GetOptions{})
		require.NoError(t, e)
		changed := original.DeepCopy()
		changed.SetUID("foreign")
		require.NoError(t, f.d.Tracker().Update(gvr, changed, "fleet"))
		require.ErrorContains(t, f.run(), key)
		require.Empty(t, f.writes)
		require.NoError(t, f.d.Tracker().Update(gvr, original, "fleet"))
	}
	require.NoError(t, api.Delete(ctx, lifecycleName, metav1.DeleteOptions{}))
	require.ErrorContains(t, f.run(), reservationName)
	require.NoError(t, api.Delete(ctx, reservationName, metav1.DeleteOptions{}))
	require.ErrorIs(t, f.run(), errReceipt)
	require.Empty(t, f.writes)
}

func TestProviderOperationFence(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.bad = "receipt"
	require.ErrorContains(t, f.run(), "finalization")
	f.writes = nil
	ctx := t.Context()
	second := providerInstallFence{k: f.k, uid: h.p.ClusterUID}
	for _, kind := range []string{"install", "restore"} {
		err := second.inspect(ctx, h.p, "operator-two", kind, f.r.img.operator.Tag)
		require.ErrorContains(t, err, "provider install --request "+h.o.Request)
	}
	require.NoError(t, second.inspect(ctx, h.p, h.o.Request, "install", f.r.img.operator.Tag))
	require.ErrorContains(t, second.acquire(ctx, h.o.Context), "lease")
	require.Empty(t, f.writes)
	// Change the operation under the holder, leaving its Lease intact.
	cm := f.r.fence.lifecycle.current.DeepCopy()
	cm.Data[lifecycleKey] = strings.ReplaceAll(cm.Data[lifecycleKey], h.o.Request, "operator-two")
	require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("configmaps"), cm, "fleet"))
	require.ErrorIs(t, f.r.fence.check(ctx), errReceipt)
	require.ErrorIs(t, f.r.begin(ctx, providerPublishPhase), errReceipt)
	require.Empty(t, f.writes)
}

func TestProviderLeaseLossDuringRollout(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.r.fence.claim.cancelWorkOnLoss(cancel)
	f.d.PrependReactor("create", "statefulsets", func(a kt.Action) (bool, runtime.Object, error) {
		f.r.fence.claim.setLost(ErrClaimLost)
		return false, nil, nil
	})
	require.Error(t, f.run())
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Equal(t, "create "+brokerService, f.writes[len(f.writes)-1])
}

// Every attempt persists just one more Secret, then loses its reply. Reopen
// from the cluster each time, retaining no holder or local progress.
// Preparation records a Secret's UID as created (Created) only from the
// create reply it received. A UID recovered from the cluster after a lost
// reply never proves creation, so no later rotation may retire it unasked.
func TestProviderLostSecretReplies(t *testing.T) {
	for _, lost := range []bool{true, false} {
		t.Run(fmt.Sprintf("lost=%v", lost), func(t *testing.T) { testProviderSecretReplies(t, lost) })
	}
}

func testProviderSecretReplies(t *testing.T, lost bool) {
	h := newInstallHarness(t)
	ctx := t.Context()
	img, issues := providerInstallImages(StampedReleaseManifest())
	require.Empty(t, issues)
	r, e := newProviderRollout(h.o, h.p, h.c, img)
	require.NoError(t, e)
	f := rolloutFixture{t: t, k: h.k, d: h.c.dyn.(*dynamicfake.FakeDynamicClient), r: r}
	for _, verb := range []string{"create", "update"} {
		h.k.PrependReactor(verb, "configmaps", f.record)
	}
	h.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		obj := a.(kt.CreateAction).GetObject().(*v1.Secret)
		obj.Namespace = h.p.Namespace
		obj.UID = types.UID(obj.Name)
		obj.ResourceVersion = "1"
		require.NoError(t, h.k.Tracker().Add(obj))
		if !lost || strings.HasPrefix(obj.Name, "sh.helm.release.") {
			return true, obj, nil
		}
		return true, nil, errors.New(providerDryRunCanary)
	})
	observer := r.phases[0]
	require.NoError(t, r.fence.acquire(ctx, h.o.Context))
	require.NoError(t, r.history(ctx, nil).Create(&release.Release{Name: FleetManagerReleaseName, Namespace: h.p.Namespace, Version: 1, Chart: r.chart, Config: observer.values, Manifest: observer.manifest, Info: &release.Info{Status: release.StatusDeployed}}))
	require.NoError(t, r.fence.claim.ReleaseChecked(ctx))
	_, _, e = providerEscrow(h.o.Escrow, h.o.PassphraseFile, h.p.binding(), true)
	require.NoError(t, e)
	first := 0
	if !lost {
		first = len(providerOutputs)
	}
	for i := first; i <= len(providerOutputs); i++ {
		r, e = newProviderRollout(h.o, h.p, h.c, img)
		require.NoError(t, e)
		require.NoError(t, r.inspect(ctx))
		steps := h.steps
		steps.rollout = r
		err := h.o.prepareProvider(ctx, h.p, h.c, io.Discard, steps)
		require.NotNil(t, r.fence.claim)
		require.NoError(t, r.fence.claim.ReleaseChecked(ctx))
		if i < len(providerOutputs) {
			require.Error(t, err)
			require.NotContains(t, err.Error(), providerDryRunCanary)
			require.Contains(t, r.fence.lifecycle.state.Operation.Pending, "create Secret/")
		} else {
			require.NoError(t, err)
			for _, name := range providerOutputs {
				require.Equal(t, types.UID(name), r.fence.lifecycle.state.Objects["Secret/"+name])
				if lost {
					require.NotContains(t, r.fence.lifecycle.state.Created, "Secret/"+name, "a recovered UID proves no creation")
				} else {
					require.Equal(t, types.UID(name), r.fence.lifecycle.state.Created["Secret/"+name])
				}
			}
		}
	}
}

func TestObserverRequiresPositiveChart(t *testing.T) {
	ctx := t.Context()
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{Namespace: "fleet"}
	for _, change := range []string{"chart", "manifest", "extra", "hook"} {
		for _, verb := range []string{"uninstall", "upgrade"} {
			t.Run(change+"-"+verb, func(t *testing.T) {
				cfg := fleetTestConfig()
				require.NoError(t, installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, io.Discard))
				rel, err := cfg.Releases.Last(FleetManagerReleaseName)
				require.NoError(t, err)
				require.True(t, observerRelease(rel, "fleet"))
				switch change {
				case "chart":
					rel.Chart.Metadata.Name = "unrelated"
				case "manifest":
					rel.Manifest = strings.ReplaceAll(rel.Manifest, "--fleet-manager", "--other")
				case "extra":
					rel.Manifest += "\n---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: other\n"
				case "hook":
					rel.Hooks = []*release.Hook{{Name: "other"}}
				}
				require.NoError(t, cfg.Releases.Update(rel))
				if verb == "uninstall" {
					err = uninstallFleetManager(ctx, cfg, fakeFleetCluster{}, "fleet", false, io.Discard)
				} else {
					err = installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, io.Discard)
				}
				require.ErrorContains(t, err, "observer chart")
				last, e := cfg.Releases.Last(FleetManagerReleaseName)
				require.NoError(t, e)
				require.Equal(t, 1, last.Version)
				require.Equal(t, release.StatusDeployed, last.Info.Status)
			})
		}
	}
}

func TestFleetNamespaceIsolation(t *testing.T) {
	ctx := t.Context()
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	require.Error(t, ValidateFleetManagerTarget("ctx", InstanceNamespace("foreign")))
	ns := &v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "fleet", Labels: map[string]string{instanceNamespaceLabel: "other"}}}
	scheme := runtime.NewScheme()
	require.NoError(t, v1.AddToScheme(scheme))
	dyn := dynamicfake.NewSimpleDynamicClient(scheme, ns)
	cfg := fleetTestConfig()
	err := installFleetManager(ctx, cfg, dynamicFleetCluster{dyn}, testFleetChart(t, img.Tag), img, FleetManagerInstallOptions{Namespace: "fleet"}, io.Discard)
	require.ErrorContains(t, err, "instance-owned")
	_, err = cfg.Releases.Last(FleetManagerReleaseName)
	require.Error(t, err)
	h := newInstallHarness(t)
	target, err := h.k.CoreV1().Namespaces().Get(ctx, "fleet", metav1.GetOptions{})
	require.NoError(t, err)
	target.Labels = ns.Labels
	require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("namespaces"), target, ""))
	require.ErrorContains(t, h.run(t), "management namespace")
	for _, a := range h.k.Actions() {
		require.Contains(t, []string{"get", "list"}, a.GetVerb())
	}
}

func TestObserverDryRunPermissions(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	require.NoError(t, installFleetManager(t.Context(), fleetTestConfig(), dynamicFleetCluster{dyn}, testFleetChart(t, img.Tag), img, FleetManagerInstallOptions{Namespace: "fleet", DryRun: true}, io.Discard))
	for _, a := range dyn.Actions() {
		require.Equal(t, "get", a.GetVerb())
		require.Contains(t, []string{"customresourcedefinitions", "fleetmanagers"}, a.GetResource().Resource)
	}
}

func TestProviderSuccessorRechecksLease(t *testing.T) {
	h := newInstallHarness(t)
	synctest.Test(t, func(t *testing.T) {
		f := providerInstallFence{k: h.k, uid: h.p.ClusterUID}
		start := time.Now()
		var reads []time.Duration
		f.observer = func(ctx context.Context) error {
			reads = append(reads, time.Since(start))
			if len(reads) == 2 {
				f.claim.setLost(ErrClaimLost)
			}
			return nil
		}
		err := f.acquireSettled(t.Context(), h.o.Context)
		if f.claim != nil {
			f.claim.Release(t.Context())
		}
		require.Error(t, err)
		require.Equal(t, []time.Duration{0, 5 * time.Second}, reads)
	})
}

type replacingObserverDriver struct {
	driver.Driver
	replace  func(*release.Release)
	skip     int
	queryErr error
	onCreate func() error
}

func (d *replacingObserverDriver) Create(name string, rel *release.Release) error {
	if err := d.Driver.Create(name, rel); err != nil || d.onCreate == nil {
		return err
	}
	return d.onCreate()
}

func (d *replacingObserverDriver) Query(labels map[string]string) ([]*release.Release, error) {
	history, err := d.Driver.Query(labels)
	if d.skip > 0 {
		d.skip--
		return history, err
	}
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	if err == nil && d.replace != nil {
		replacement := *history[0]
		d.replace(&replacement)
		d.replace = nil
	}
	return history, err
}

func TestObserverRetryPrunesHistory(t *testing.T) {
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{Namespace: "fleet"}
	cfg := fleetTestConfig()
	install := func(ctx context.Context) error {
		return installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, io.Discard)
	}
	require.NoError(t, install(t.Context()))
	first, err := cfg.Releases.Last(FleetManagerReleaseName)
	require.NoError(t, err)
	for version := 2; version <= helmMaxHistory; version++ {
		failed := *first
		failed.Version, failed.Info = version, &release.Info{Status: release.StatusFailed}
		require.NoError(t, cfg.Releases.Create(&failed))
	}
	queryErr := errors.New("API server refused the history read")
	original := cfg.Releases.Driver
	cfg.Releases.Driver = &replacingObserverDriver{Driver: original, skip: 4, queryErr: queryErr}
	require.ErrorIs(t, install(t.Context()), queryErr) // The fifth query is Helm's prune read.
	var out bytes.Buffer
	err = withFleetObserverClaim(t.Context(), fake.NewClientset(), "mgmt", opts.Namespace, false, &out,
		func(work context.Context, claim *fleetObserverClaim) error {
			cfg.Releases.Driver = &replacingObserverDriver{Driver: original, onCreate: func() error {
				claim.setLost(ErrClaimLost) // Helm has just created the pending revision.
				return work.Err()
			}}
			return install(work)
		})
	require.ErrorIs(t, err, ErrClaimLost)
	require.Contains(t, out.String(), "helm history devicechain-fleet")
	history, err := cfg.Releases.History(FleetManagerReleaseName)
	require.NoError(t, err)
	require.Len(t, history, helmMaxHistory)
	_, err = cfg.Releases.Get(FleetManagerReleaseName, 2)
	require.ErrorIs(t, err, driver.ErrReleaseNotFound)
	last, err := cfg.Releases.Last(FleetManagerReleaseName)
	require.NoError(t, err)
	require.Equal(t, helmMaxHistory+1, last.Version)
	require.Equal(t, release.StatusDeployed, last.Info.Status)
}

func denyObserverAction(a kt.Action) (bool, runtime.Object, error) {
	return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), "", errors.New("denied"))
}

func TestObserverRenewalForbiddenBeforeHelm(t *testing.T) {
	typed := fake.NewClientset()
	typed.PrependReactor("update", "leases", denyObserverAction)
	err := withFleetObserverClaim(t.Context(), typed, "mgmt", "fleet", false, io.Discard, func(context.Context, *fleetObserverClaim) error {
		return errors.New("Helm was called before a successful renewal")
	})
	require.True(t, apierrors.IsForbidden(err), "%v", err)
}

func TestObserverWithoutOperatorNamespace(t *testing.T) {
	ctx, cfg, typed := t.Context(), fleetTestConfig(), fake.NewClientset()
	typed.PrependReactor("create", "namespaces", denyObserverAction)
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	install := func(work context.Context, _ *fleetObserverClaim) error {
		return installFleetManager(work, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, FleetManagerInstallOptions{Namespace: DefaultFleetManagerNamespace}, io.Discard)
	}
	require.NoError(t, install(ctx, nil))
	var out bytes.Buffer
	require.NoError(t, withFleetObserverClaim(ctx, typed, "mgmt", DefaultFleetManagerNamespace, false, &out, install))
	last, err := cfg.Releases.Last(FleetManagerReleaseName)
	require.NoError(t, err)
	require.Equal(t, 2, last.Version)
	for range 2 {
		require.NoError(t, withFleetObserverClaim(ctx, typed, "mgmt", DefaultFleetManagerNamespace, false, &out, func(work context.Context, _ *fleetObserverClaim) error {
			return uninstallFleetManager(work, cfg, fakeFleetCluster{}, DefaultFleetManagerNamespace, false, &out)
		}))
	}
	require.Contains(t, out.String(), "Proceeding without a dcctl claim")
	require.Contains(t, out.String(), "nothing to uninstall")
}

func TestObserverDispatchRechecksRevisionAndChart(t *testing.T) {
	ctx := t.Context()
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{Namespace: "fleet"}
	for _, verb := range []string{"upgrade", "uninstall"} {
		for _, change := range []string{"revision", "chart", "deployed"} {
			t.Run(verb+"-"+change, func(t *testing.T) {
				cfg := fleetTestConfig()
				install := func() error {
					return installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, io.Discard)
				}
				require.NoError(t, install())
				if change == "deployed" {
					rel, err := cfg.Releases.Last(FleetManagerReleaseName)
					require.NoError(t, err)
					failed := *rel
					failed.Version = 2
					failed.Info = &release.Info{Status: release.StatusFailed}
					require.NoError(t, cfg.Releases.Create(&failed))
				}
				d := &replacingObserverDriver{Driver: cfg.Releases.Driver}
				d.replace = func(rel *release.Release) {
					if change == "deployed" {
						deployed, err := cfg.Releases.Get(FleetManagerReleaseName, 1)
						require.NoError(t, err)
						replacement := *deployed
						replacement.Manifest += "\n# changed"
						require.NoError(t, cfg.Releases.Update(&replacement))
					} else if change == "revision" {
						rel.Version++
						require.NoError(t, cfg.Releases.Create(rel))
					} else {
						rel.Chart = testFleetChart(t, img.Tag)
						rel.Chart.Metadata.Name = "foreign"
						require.NoError(t, cfg.Releases.Update(rel))
					}
				}
				if change == "chart" {
					d.skip = 1 // Replace after the final recheck read, before Helm reads history.
				}
				cfg.Releases.Driver = d
				if verb == "upgrade" {
					require.ErrorContains(t, install(), "changed before Helm")
				} else {
					require.ErrorContains(t, uninstallFleetManager(ctx, cfg, fakeFleetCluster{}, "fleet", false, io.Discard), "changed before Helm")
				}
				last, err := cfg.Releases.Last(FleetManagerReleaseName)
				require.NoError(t, err)
				if change == "deployed" {
					require.Equal(t, 2, last.Version)
					require.Equal(t, release.StatusFailed, last.Info.Status)
					return
				}
				require.Equal(t, release.StatusDeployed, last.Info.Status)
				if change == "revision" {
					require.Equal(t, 2, last.Version)
				} else {
					require.Equal(t, "foreign", last.Chart.Metadata.Name)
				}
			})
		}
	}
}

func requireHelmProviderAdvice(t *testing.T, err error) {
	t.Helper()
	for _, want := range []string{"Helm-managed provider", "helm upgrade", "values file", "https://docs.devicechain.io/deployment/fleet-manager"} {
		require.ErrorContains(t, err, want)
	}
	require.NotContains(t, err.Error(), "provider-identity.md")
}

func TestObserverRefusesOpenProviderReceipt(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	ctx := t.Context()
	require.NoError(t, f.r.fence.claim.ReleaseChecked(ctx))
	for _, verb := range []string{"install", "uninstall"} {
		t.Run(verb, func(t *testing.T) {
			cfg := fleetTestConfig()
			img := f.r.img.operator
			opts := FleetManagerInstallOptions{Namespace: h.p.Namespace}
			require.NoError(t, installFleetManager(ctx, cfg, fakeFleetCluster{}, f.r.chart, img, opts, io.Discard))
			scheme := runtime.NewScheme()
			require.NoError(t, v1.AddToScheme(scheme))
			l := f.r.fence.lifecycle
			require.Equal(t, "preparing", l.state.Operation.Phase)
			reservation, err := f.k.CoreV1().ConfigMaps(h.p.Namespace).Get(ctx, reservationName, metav1.GetOptions{})
			require.NoError(t, err)
			cluster := dynamicFleetCluster{dynamicfake.NewSimpleDynamicClient(scheme, l.current, reservation)}
			if verb == "install" {
				err = installFleetManager(ctx, cfg, cluster, f.r.chart, img, opts, io.Discard)
			} else {
				err = uninstallFleetManager(ctx, cfg, cluster, h.p.Namespace, false, io.Discard)
			}
			require.ErrorContains(t, err, "dcctl fleet-manager provider install --request "+h.o.Request)
			last, e := cfg.Releases.Last(FleetManagerReleaseName)
			require.NoError(t, e)
			require.Equal(t, 1, last.Version)
			require.Equal(t, release.StatusDeployed, last.Info.Status)
		})
	}
}

func TestHelmManagedProviderRefusal(t *testing.T) {
	h := newInstallHarness(t)
	ctx := t.Context()
	img, issues := providerInstallImages(StampedReleaseManifest())
	require.Empty(t, issues)
	r, err := newProviderRollout(h.o, h.p, h.c, img)
	require.NoError(t, err)
	require.NoError(t, r.fence.acquire(ctx, h.o.Context))
	rel := &release.Release{Name: FleetManagerReleaseName, Namespace: h.p.Namespace, Version: 1, Chart: testFleetChart(t, "v1.18.0"),
		Config: map[string]any{"provider": map[string]any{"enabled": true}}, Info: &release.Info{Status: release.StatusDeployed}}
	require.NoError(t, r.history(ctx, nil).Create(rel))
	require.NoError(t, r.fence.claim.ReleaseChecked(ctx))
	h.k.ClearActions()
	t.Run("install", func(t *testing.T) {
		requireHelmProviderAdvice(t, installProvider(ctx, h.o, io.Discard, func(string) (providerInstallCluster, error) { return h.c, nil }))
	})
	for _, op := range []string{"bootstrap", "resume", "restore"} {
		t.Run(op, func(t *testing.T) {
			run := providerRun{o: h.o.ProviderOptions, p: h.p, k: h.k, s: providerSecrets{api: h.k.CoreV1().Secrets(h.p.Namespace)}}
			run.o.Operation = op
			requireHelmProviderAdvice(t, run.offlineLifecycle(ctx, h.c, io.Discard))
		})
	}
	for _, a := range h.k.Actions() {
		require.Contains(t, []string{"get", "list"}, a.GetVerb())
	}
}

func TestProviderRolloutWaitsForPredecessor(t *testing.T) {
	for _, stage := range []string{"prepared", "private"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newInstallHarness(t)
				require.NoError(t, h.run(t))
				f := newRolloutFixture(t, h)
				if stage == "private" {
					f.bad = "receipt"
					require.ErrorContains(t, f.run(), "finalization")
				}
				require.NoError(t, f.r.fence.claim.ReleaseChecked(t.Context()))
				r, err := newProviderRollout(h.o, h.p, f.r.c, f.r.img)
				require.NoError(t, err)
				var acquired, verified time.Time
				f.k.PrependReactor("create", "leases", func(kt.Action) (bool, runtime.Object, error) {
					if acquired.IsZero() {
						acquired = time.Now()
					}
					return false, nil, nil
				})
				stop := errors.New("verified under lease")
				r.verify = func(context.Context, bool) error {
					if r.fence.claim == nil {
						return nil
					}
					verified = time.Now()
					return stop
				}
				require.ErrorIs(t, r.deploy(t.Context(), io.Discard, liveProviderSteps()), stop)
				require.False(t, acquired.IsZero())
				require.Equal(t, acquired.Add(providerRequestLimit), verified)
			})
		})
	}
}

// The renewal loop looks only now and then, so a lease can be gone at release with no loss noticed.
// The run was not exclusive to its end, and the planned stop must not be reported as if it was.
func TestProviderUnnoticedLeaseLossAtRelease(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	gvr := coord.SchemeGroupVersion.WithResource("leases")
	for _, loss := range []string{"none", "gone", "foreign"} {
		t.Run(loss, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newInstallHarness(t)
				require.NoError(t, h.run(t))
				f := newRolloutFixture(t, h)
				f.bad = "receipt"
				require.ErrorContains(t, f.run(), "finalization")
				require.NoError(t, f.r.fence.claim.ReleaseChecked(t.Context()))
				r, err := newProviderRollout(h.o, h.p, f.r.c, f.r.img)
				require.NoError(t, err)
				r.verify = func(context.Context, bool) error {
					if r.fence.claim == nil {
						return nil
					}
					switch loss {
					case "gone":
						require.NoError(t, f.k.Tracker().Delete(gvr, ns, claimLeaseName))
					case "foreign":
						obj, err := f.k.Tracker().Get(gvr, ns, claimLeaseName)
						require.NoError(t, err)
						lease := obj.(*coord.Lease).DeepCopy()
						other := "another run"
						lease.Spec.HolderIdentity = &other
						require.NoError(t, f.k.Tracker().Update(gvr, lease, ns))
					}
					return ErrAwaitingEnrollment
				}
				err = r.deploy(t.Context(), io.Discard, liveProviderSteps())
				require.ErrorIs(t, err, ErrAwaitingEnrollment)
				require.Equal(t, loss == "none", err == ErrAwaitingEnrollment, "%v", err)
				if loss != "none" {
					require.ErrorContains(t, err, "lease lost")
				}
				if loss == "foreign" {
					_, err := f.k.Tracker().Get(gvr, ns, claimLeaseName)
					require.NoError(t, err, "deleted another run's lease")
				}
			})
		})
	}
}

// Bootstrap and resume reach the databases only through connect, so the full verification, large
// objects and unanswered questions included, comes before either can consume a marker.
func TestProviderConnectVerifiesDatabases(t *testing.T) {
	for operation, want := range map[string][]provider.MarkerStage{
		"bootstrap": {provider.Pending}, "resume": {provider.Resuming}, "restore": nil, "finalize": nil,
	} {
		t.Run(operation, func(t *testing.T) {
			p := validProviderPlan()
			p.Identity.Host, p.Fleet.Host = "127.0.0.1", "127.0.0.1"
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			var dialed atomic.Int32
			go func() {
				for {
					c, err := listener.Accept()
					if err != nil {
						return
					}
					dialed.Add(1)
					c.Close()
				}
			}()
			p.Identity.Port = uint16(listener.Addr().(*net.TCPAddr).Port)
			p.Fleet.Port = p.Identity.Port
			inputs := providerTestInputs()
			um, fleet, err := p.connections(inputs)
			require.NoError(t, err)
			var got []provider.MarkerStage
			r := &providerRun{o: ProviderOptions{Operation: operation}, p: p, um: um, fleet: fleet, inputs: inputs,
				databaseCheck: func(_ context.Context, stage provider.MarkerStage) provider.DatabaseReport {
					require.Zero(t, dialed.Load(), "opened a session before verifying")
					got = append(got, stage)
					return provider.DatabaseReport{Problems: []string{"fleet owner pending database emptiness not determined"}}
				}}
			defer r.close()
			require.ErrorIs(t, r.connect(t.Context()), errProviderDB)
			require.Equal(t, want, got)
			require.Equal(t, want == nil, dialed.Load() > 0, "opened a session on a refused database, or the control opened none")
		})
	}
}

// The chart README documents installing the observer from a source checkout, whose chart is not
// stamped. That installation exists on v1.18 and must stay upgradable and removable.
func TestSourceChartObserver(t *testing.T) {
	ctx := t.Context()
	img := fleetImage{Registry: "registry.example.org:5000/mirror", Tag: "v2.0.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{Namespace: "fleet"}
	source, err := loadChartFS(assets.FleetHelmChart())
	require.NoError(t, err)
	require.Equal(t, sourceChartVersion, source.Metadata.Version)
	require.Equal(t, sourceChartAppVersion, source.Metadata.AppVersion)
	for _, tc := range []struct{ name, tag, change, want string }{
		{"same release", "v2.0.0", "", ""},
		{"older", "v1.18.0", "", ""},
		{"newer", "v2.1.0", "", "refusing to downgrade"},
		{"other arguments", "v1.18.0", "manifest", "observer chart"},
		{"other metadata", "v1.18.0", "metadata", "observer chart"},
	} {
		for _, verb := range []string{"uninstall", "upgrade"} {
			t.Run(tc.name+" "+verb, func(t *testing.T) {
				cfg := fleetTestConfig()
				ch, err := loadChartFS(assets.FleetHelmChart())
				require.NoError(t, err)
				installed := img
				installed.Tag = tc.tag
				require.NoError(t, installFleetManager(ctx, cfg, fakeFleetCluster{}, ch, installed, opts, io.Discard))
				rel, err := cfg.Releases.Last(FleetManagerReleaseName)
				require.NoError(t, err)
				require.Contains(t, rel.Manifest, "devicechain-fleet-"+sourceChartVersion)
				switch tc.change {
				case "manifest":
					rel.Manifest = strings.ReplaceAll(rel.Manifest, "--fleet-manager", "--other")
				case "metadata":
					rel.Chart.Metadata.AppVersion = "0.0.2"
				}
				require.NoError(t, cfg.Releases.Update(rel))
				want := tc.want
				if verb == "uninstall" {
					if tc.name == "newer" {
						want = ""
					}
					err = uninstallFleetManager(ctx, cfg, fakeFleetCluster{}, "fleet", false, io.Discard)
				} else {
					err = installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, io.Discard)
				}
				if want != "" {
					require.ErrorContains(t, err, want)
					return
				}
				require.NoError(t, err)
			})
		}
	}
}

// Another writer can leave the receipt's data byte-for-byte the same and
// still have written it, or recreate the reservation with the same data.
// Either one ends this holder's authority before its next write.
func TestProviderSameDataDriftUnderTheLease(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, drift := range []string{"receipt", "reservation"} {
		t.Run(drift, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.bad = "receipt"
			require.ErrorContains(t, f.run(), "finalization")
			f.writes = nil
			ctx := t.Context()
			gvr := v1.SchemeGroupVersion.WithResource("configmaps")
			require.NoError(t, f.r.fence.check(ctx))
			switch drift {
			case "receipt":
				cm := f.r.fence.lifecycle.current.DeepCopy()
				cm.ResourceVersion += "0"
				require.NoError(t, f.k.Tracker().Update(gvr, cm, "fleet"))
			case "reservation":
				obj, err := f.k.Tracker().Get(gvr, "fleet", reservationName)
				require.NoError(t, err)
				cm := obj.(*v1.ConfigMap).DeepCopy()
				require.NoError(t, f.k.Tracker().Delete(gvr, "fleet", reservationName))
				cm.UID = "recreated"
				require.NoError(t, f.k.Tracker().Add(cm))
			}
			require.Error(t, f.r.fence.check(ctx))
			require.Error(t, f.r.begin(ctx, providerPublishPhase))
			require.Empty(t, f.writes)
		})
	}
}
