// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kt "k8s.io/client-go/testing"
)

// Use the actual upgrade and Helm storage. Every later invocation starts
// from just the target stamp, with no in-memory observer or session pins.
func upgradedForRemoval(t *testing.T, forward bool) *rolloutFixture {
	t.Helper()
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	src := f.r.img
	if forward {
		stampPinTestManifest(t, pinTestManifest("v2.1.0", "operator", "fleet-provider", "user-management", "dc-nats-server", "frontend"))
		target, problems := providerInstallImages(StampedReleaseManifest())
		require.Empty(t, problems)
		require.NotEqual(t, src.operator.Digest, target.operator.Digest)
		// Simulate the kubelet reporting the newly submitted image.
		f.k.PrependReactor("update", "pods", func(a kt.Action) (bool, runtime.Object, error) {
			p := a.(kt.UpdateAction).GetObject().(*v1.Pod)
			_, p.Status.ContainerStatuses[0].ImageID, _ = strings.Cut(p.Spec.Containers[0].Image, "@")
			if len(p.Spec.InitContainers) != 0 {
				_, p.Status.InitContainerStatuses[0].ImageID, _ = strings.Cut(p.Spec.InitContainers[0].Image, "@")
			}
			return false, nil, nil
		})
		pairs := providerPairs{{src.operator.Tag, target.operator.Tag}: {images: src}}
		require.NoError(t, f.upgrade("forward", target, pairs, f.upgradeDB))
	}
	img, problems := providerInstallImages(StampedReleaseManifest())
	require.Empty(t, problems)
	require.NoError(t, f.upgrade("reconcile", img, nil, f.upgradeDB))
	require.Equal(t, src.operator, f.r.fence.lifecycle.state.Operation.Upgrade.Observer)
	f.removalController()
	f.sessionController()
	verify := f.r.verify
	f.r.verify = func(ctx context.Context, final bool) error {
		// The database proof itself runs in TestProviderHandoffPostgres.
		f.r.signer = "verified-signer"
		return verify(ctx, final)
	}
	external := f.r.external
	started := 0
	f.r.external = func(ctx context.Context, g gatewayProof, n int) error {
		r := f.r
		if !r.uninstalling() && r.started && r.phase == providerObserverPhase && r.img.session != started {
			started = r.img.session
			f.workloads()
		}
		return external(ctx, g, n)
	}
	return f
}

func (f *rolloutFixture) restartHandoff(kind, id string) error {
	r := f.r
	target, problems := providerInstallImages(StampedReleaseManifest())
	require.Empty(f.t, problems)
	r.o.Operation, r.o.Request = kind, id
	_, err := f.prepare(id, target, nil, nil)
	require.NoError(f.t, err)
	r.trust, err = r.o.consoleTrust(r.p)
	require.NoError(f.t, err)
	return r.inspect(f.t.Context())
}

func (f *rolloutFixture) handoff(kind, id string) error {
	if err := f.restartHandoff(kind, id); err != nil {
		return err
	}
	if kind == "uninstall" {
		return f.r.uninstall(f.t.Context())
	}
	return f.r.run(f.t.Context())
}

func TestProviderUpgradeHandoff(t *testing.T) {
	for _, forward := range []bool{false, true} {
		t.Run(fmt.Sprintf("forward=%t", forward), func(t *testing.T) {
			f := upgradedForRemoval(t, forward)
			r, ctx := f.r, t.Context()
			original := r.fence.lifecycle.state
			observer := original.Operation.Upgrade.Observer
			old := "fleet-browser"
			for cycle := 1; cycle <= 2; cycle++ {
				remove, attach := fmt.Sprintf("remove-%d", cycle), fmt.Sprintf("attach-%d", cycle)
				require.NoError(t, f.handoff("uninstall", remove))
				require.Equal(t, providerObserverPhase, r.phase)
				require.Equal(t, observer.ref(), observerImage(r.last))
				require.Equal(t, release.StatusPendingUpgrade, r.last.Info.Status)
				require.NoError(t, r.exposure(ctx, 0))
				before := len(f.writes)
				require.NoError(t, f.handoff("uninstall", remove))
				require.Len(t, f.writes, before)
				require.NoError(t, f.handoff("install", attach))
				s := r.fence.lifecycle.state
				require.Nil(t, r.source)
				require.Equal(t, original.installID(), s.Origin)
				require.Equal(t, original.Version, s.Version)
				require.Equal(t, original.lastUpgrade(), s.Lineage)
				require.Equal(t, completedPhase, s.Operation.Phase)
				require.Equal(t, observer.ref(), observerImage(r.last))
				require.Equal(t, r.scope()+"/upgrade/reconcile", r.last.Info.Description)
				require.Equal(t, original.Objects["PersistentVolumeClaim/"+brokerClaim], s.Objects["PersistentVolumeClaim/"+brokerClaim])
				require.Contains(t, r.last.Manifest, fmt.Sprintf("/data/session-%d", s.Session))
				require.Contains(t, r.last.Manifest, r.img.browser())
				secret := func(name string) []byte {
					obj, err := f.k.CoreV1().Secrets("fleet").Get(ctx, name, metav1.GetOptions{})
					require.NoError(t, err)
					require.Equal(t, s.Objects["Secret/"+name], obj.UID)
					return obj.Data["cookie-key"]
				}
				require.NotEqual(t, secret(old), secret(r.img.browser()))
				old = r.img.browser()
				require.Len(t, f.checked, 4)
				require.True(t, f.https)
				require.NoError(t, r.exposure(ctx, 2))
			}
			for _, step := range f.writes {
				require.NotContains(t, step, "migrate")
				require.NotContains(t, step, "devicechain-fleet-manager")
			}
		})
	}
}

func TestProviderHandoffSpentRequests(t *testing.T) {
	f := upgradedForRemoval(t, true)
	spent := []string{f.r.fence.lifecycle.state.installID(), "forward", "reconcile"}
	for _, step := range []struct{ kind, id string }{{"uninstall", "remove"}, {"install", "attach"}, {"uninstall", "again"}, {"install", "back"}} {
		for _, id := range spent {
			before := len(f.writes)
			require.Error(t, f.restartHandoff(step.kind, id), id)
			require.Len(t, f.writes, before)
		}
		require.NoError(t, f.handoff(step.kind, step.id))
		spent = append(spent, step.id)
	}
}

func TestProviderHandoffWorkload(t *testing.T) {
	f := upgradedForRemoval(t, false)
	f.changePublishedDigest()
	require.ErrorContains(t, f.handoff("uninstall", "remove"), "published provider workload changed")
	require.Empty(t, f.writes)
	require.NoError(t, f.r.exposure(t.Context(), 2))
}

func TestProviderHandoffNeedsDeployedUpgrade(t *testing.T) {
	f := upgradedForRemoval(t, false)
	history := storage.Init(driver.NewSecrets(f.k.CoreV1().Secrets("fleet")))
	last, err := history.Last(FleetManagerReleaseName)
	require.NoError(t, err)
	last.Info.Status = release.StatusPendingUpgrade
	require.NoError(t, history.Update(last))
	f.writes = nil
	require.ErrorIs(t, f.handoff("uninstall", "remove"), errRevision)
	require.Empty(t, f.writes)
	require.NoError(t, f.r.exposure(t.Context(), 2))
}

func (f *rolloutFixture) editReceipt(edit func(*v1.ConfigMap, *providerReceipt)) {
	gvr := v1.SchemeGroupVersion.WithResource("configmaps")
	obj, err := f.k.Tracker().Get(gvr, "fleet", lifecycleName)
	require.NoError(f.t, err)
	cm := obj.(*v1.ConfigMap)
	var s providerReceipt
	require.NoError(f.t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &s))
	edit(cm, &s)
	raw, err := json.Marshal(s)
	require.NoError(f.t, err)
	cm.Data[lifecycleKey] = string(raw)
	require.NoError(f.t, f.k.Tracker().Update(gvr, cm, "fleet"))
}

func TestProviderHandoffReceiptFence(t *testing.T) {
	for _, field := range []string{"UID", "resourceVersion"} {
		t.Run(field, func(t *testing.T) {
			f := upgradedForRemoval(t, false)
			require.NoError(t, f.restartHandoff("uninstall", "remove"))
			f.editReceipt(func(cm *v1.ConfigMap, _ *providerReceipt) {
				if field == "UID" {
					cm.UID = "replacement"
				} else {
					cm.ResourceVersion += "0"
				}
			})
			current, err := f.k.CoreV1().ConfigMaps("fleet").Get(t.Context(), lifecycleName, metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, f.r.fence.lifecycle.current.Data, current.Data)
			require.ErrorIs(t, f.r.uninstall(t.Context()), errReceipt)
			require.Empty(t, f.writes)
			require.NoError(t, f.r.exposure(t.Context(), 2))
		})
	}
}

func TestProviderHandoffHistory(t *testing.T) {
	f := upgradedForRemoval(t, true)
	require.NoError(t, f.handoff("uninstall", "remove"))
	original := f.r.fence.lifecycle.state
	f.writes = nil
	for _, field := range []string{"observer", "spent", "marker", "lineage"} {
		f.editReceipt(func(_ *v1.ConfigMap, s *providerReceipt) {
			*s = original
			lineage := *s.Lineage
			s.Lineage = &lineage
			switch field {
			case "observer":
				s.Lineage.Observer = fleetImage{}
			case "spent":
				s.Lineage.Previous = nil
			case "marker":
				s.Handoff = ""
			case "lineage":
				s.Lineage = nil
			}
		})
		require.ErrorIs(t, f.restartHandoff("install", "attach"), errReceipt, field)
	}
	f.editReceipt(func(_ *v1.ConfigMap, s *providerReceipt) { *s = original })
	for _, revision := range []int{original.Revision, original.Revision - 1} {
		history := storage.Init(driver.NewSecrets(f.k.CoreV1().Secrets("fleet")))
		rel, err := history.Get(original.Release, revision)
		require.NoError(t, err)
		saved := rel.Info.Description
		rel.Info.Description = f.r.scope()
		require.NoError(t, history.Update(rel))
		require.ErrorIs(t, f.restartHandoff("install", "attach"), errRevision)
		rel.Info.Description = saved
		require.NoError(t, history.Update(rel))
	}
	require.NoError(t, f.restartHandoff("install", "attach"))
	require.NoError(t, f.r.exposure(t.Context(), 0))
}

func TestProviderHandoffEndpoint(t *testing.T) {
	f := upgradedForRemoval(t, false)
	require.NoError(t, f.handoff("uninstall", "remove"))
	f.writes = nil
	f.afterProbe = f.replaceIdentityEndpoint
	require.ErrorContains(t, f.handoff("install", "attach"), "provider endpoint replaced after private verification")
	require.NotContains(t, f.writes, "create "+issuerRoute)
	require.NotContains(t, f.writes, "create "+consoleRoute)
	require.NoError(t, f.r.exposure(t.Context(), 0))
	f.afterProbe = func() {
		api := f.k.DiscoveryV1().EndpointSlices("fleet")
		slice, err := api.Get(t.Context(), providerService+"-slice", metav1.GetOptions{})
		require.NoError(t, err)
		slice.UID = "another-slice"
		_, err = api.Update(t.Context(), slice, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	require.ErrorContains(t, f.handoff("install", "attach"), "provider endpoint replaced after private verification")
	f.afterProbe = func() {
		now := metav1.Now()
		require.NoError(t, f.k.Tracker().Add(&v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "orphan", Namespace: "fleet", DeletionTimestamp: &now, Finalizers: []string{"hold"}}}))
	}
	require.ErrorIs(t, f.handoff("install", "attach"), errOldProvider)
	require.NotContains(t, f.writes, "create "+issuerRoute)
	require.NotContains(t, f.writes, "create "+consoleRoute)
	require.NoError(t, f.k.Tracker().Delete(v1.SchemeGroupVersion.WithResource("pods"), "fleet", "orphan"))
	require.NoError(t, f.handoff("install", "attach"))
	require.Len(t, f.checked, 4)
	require.NoError(t, f.r.exposure(t.Context(), 2))
}

func TestProviderHandoffRefusesRotation(t *testing.T) {
	f := upgradedForRemoval(t, false)
	original := f.r.fence.lifecycle.state
	o := ProviderRotateOptions{Credential: "signing"}
	o.Request = "rotate"
	rotation, err := original.nextRotation(o, "tag", "signer", map[types.UID]bool{})
	require.NoError(t, err)
	for _, step := range []string{"staging", "draining", "aborting", "restoring", "retired", "aborted", "upgrade-after-abort", "upgrade-after-commit"} {
		s := rotation
		rot := *rotation.Rotation
		s.Rotation = &rot
		rot.Step = step
		if step == "restoring" || step == "aborted" || step == "upgrade-after-abort" {
			s.Generations = rot.From
		}
		if step == "retired" || step == "aborted" || strings.HasPrefix(step, "upgrade-") {
			s.Operation.Phase = completedPhase
			rot.Marked = false
		}
		if strings.HasPrefix(step, "upgrade-") {
			s = s.begin(original.Operation)
			s.Operation.Request = "another-upgrade"
		}
		f.editReceipt(func(_ *v1.ConfigMap, stored *providerReceipt) { *stored = s })
		for _, kind := range []string{"install", "uninstall"} {
			err = f.restartHandoff(kind, "takeover")
			if s.Operation.Phase == completedPhase {
				require.ErrorIs(t, err, errRotationHandoff, step)
			} else if undoing(step) {
				require.ErrorContains(t, err, "rotate --request rotate --abort", step)
			} else {
				require.ErrorContains(t, err, "open provider rotate", step)
			}
			require.Empty(t, f.writes)
		}
	}
}

func TestProviderHandoffWrongTarget(t *testing.T) {
	f := upgradedForRemoval(t, false)
	require.NoError(t, f.handoff("uninstall", "remove"))
	f.writes = nil
	original := f.r.p
	for _, change := range []func(*providerPlan){
		func(p *providerPlan) { p.ClusterUID += "-other" },
		func(p *providerPlan) { p.Project += "-other" },
		func(p *providerPlan) { p.Issuer = "https://different.example.org" },
		func(p *providerPlan) { p.Identity.Database += "other" },
		func(p *providerPlan) { p.Fleet.Database += "other" },
	} {
		p := original
		change(&p)
		f.r.p = p
		require.Error(t, f.restartHandoff("install", "attach"))
		require.Empty(t, f.writes)
	}
	f.r.p = original
	require.NoError(t, f.restartHandoff("install", "attach"))
	require.NoError(t, f.r.exposure(t.Context(), 0))
}

func TestProviderHandoffLostHelmReply(t *testing.T) {
	f := upgradedForRemoval(t, true)
	for _, step := range []struct {
		kind, id string
		delta    int
	}{{"uninstall", "remove", 2}, {"install", "attach", 1}} {
		missing := helmReleaseSecretName(FleetManagerReleaseName, f.r.last.Version+step.delta)
		lost := false
		f.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
			if !lost && a.(kt.CreateAction).GetObject().(*v1.Secret).Name == missing {
				lost = true
				_, _, _ = f.record(a)
				return true, nil, errors.New("lost Helm reply")
			}
			return false, nil, nil
		})
		require.ErrorIs(t, f.handoff(step.kind, step.id), errRevision)
		require.True(t, lost)
		require.NoError(t, f.handoff(step.kind, step.id))
		require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
	}
}

// Cut once after Helm creates the publish revision, then again after
// start adopts it but before withdraw can record anything else.
func TestProviderHandoffDoubleCrash(t *testing.T) {
	f := upgradedForRemoval(t, false)
	require.NoError(t, f.handoff("uninstall", "remove"))
	r, ctx := f.r, t.Context()
	publish := helmReleaseSecretName(FleetManagerReleaseName, r.last.Version+3)
	f.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if a.(kt.CreateAction).GetObject().(*v1.Secret).Name == publish {
			_, _, _ = f.record(a)
			return true, nil, errors.New("lost publish reply")
		}
		return false, nil, nil
	})
	require.ErrorIs(t, f.handoff("install", "attach"), errRevision)
	f.cut = len(f.writes) + 1
	require.PanicsWithValue(t, "interrupted after write", func() { _ = f.handoff("install", "attach") })
	f.cut = 0
	require.NoError(t, r.fence.claim.ReleaseChecked(ctx))
	require.NoError(t, r.o.recoverPublication(ctx, r.c))
	require.NoError(t, r.fence.acquire(ctx, r.o.Context))
	require.NoError(t, f.handoff("install", "attach"))
	require.NoError(t, r.exposure(ctx, 2))
}

// Capture every change of latest revision, including status-only writes.
// The API server test runs v1.18's uninstall decision at each of these.
func handoffRevisions(t *testing.T) []*release.Release {
	f := upgradedForRemoval(t, false)
	latest := f.r.last
	var revisions []*release.Release
	f.k.PrependReactor("*", "*", func(a kt.Action) (bool, runtime.Object, error) {
		if a.GetVerb() != "create" && a.GetVerb() != "update" {
			return false, nil, nil
		}
		obj := a.(interface{ GetObject() runtime.Object }).GetObject()
		if s, ok := obj.(*v1.Secret); ok && s.Type == "helm.sh/release.v1" {
			rel, err := decodeHelmRelease(string(s.Data["release"]))
			require.NoError(t, err)
			if rel.Version >= latest.Version {
				latest = rel
				revisions = append(revisions, rel)
				if !rel.Info.Status.IsPending() {
					require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
					require.Equal(t, "attach", f.r.fence.lifecycle.state.Operation.Request)
				}
			}
		} else if cm, ok := obj.(*v1.ConfigMap); ok && cm.Name == lifecycleName {
			require.True(t, latest.Info.Status.IsPending(), "unfenced receipt write at revision %d", latest.Version)
		}
		return false, nil, nil
	})
	f.cut = 1
	require.PanicsWithValue(t, "interrupted after write", func() { _ = f.handoff("uninstall", "remove") })
	f.cut = 0
	require.ErrorIs(t, f.restartHandoff("uninstall", "other"), errRevision)
	require.NoError(t, f.handoff("uninstall", "remove"))
	require.True(t, latest.Info.Status.IsPending())
	f.k.PrependReactor("update", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if f.r.fence.lifecycle.state.Operation.Phase == completedPhase && f.r.o.Operation == "install" {
			return true, nil, errors.New("lost before marking deployed")
		}
		return false, nil, nil
	})
	require.ErrorIs(t, f.handoff("install", "attach"), errRevision)
	require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
	f.k.ReactionChain = f.k.ReactionChain[1:]
	require.NoError(t, f.handoff("install", "attach"))
	require.Equal(t, release.StatusDeployed, latest.Info.Status)
	return revisions[:len(revisions)-1]
}

func TestProviderHandoffV118Fence(t *testing.T) {
	for _, rel := range handoffRevisions(t) {
		require.True(t, rel.Info.Status.IsPending(), "revision %d", rel.Version)
	}
}

func TestProviderPublicationMetadata(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		for _, kind := range []string{"upgrade", "uninstall"} {
			t.Run(fmt.Sprintf("%s/legacy=%t", kind, legacy), func(t *testing.T) {
				f := publishedForRemoval(t)
				r, ctx := f.r, t.Context()
				require.NoError(t, r.inspect(ctx))
				if legacy {
					inventory, err := r.snapshot(ctx)
					require.NoError(t, err)
					r.record.Workload = inventory.digest()
					r.last.Info.Notes = r.record.notes()
					require.NoError(t, storage.Init(driver.NewSecrets(f.k.CoreV1().Secrets("fleet"))).Update(r.last))
				}
				update := func(name, version, hint string) {
					cm, err := f.k.CoreV1().ConfigMaps("fleet").Get(ctx, name, metav1.GetOptions{})
					require.NoError(t, err)
					if cm.Annotations == nil {
						cm.Annotations = map[string]string{}
					}
					cm.ResourceVersion, cm.Annotations[publishedVersion] = version, hint
					require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("configmaps"), cm, "fleet"))
				}
				update("issuer-ca", "2", "")
				require.ErrorContains(t, r.backendTLS(ctx, r.proof), "BackendTLSPolicy")
				update(brokerService, "2", "")
				_, err := r.inputVersions(ctx)
				require.ErrorContains(t, err, "broker ConfigMap changed")
				retry := func() error {
					if kind == "upgrade" {
						r.o.Operation = "upgrade"
						return f.upgrade("next", r.img, nil, f.upgradeDB)
					}
					return f.handoff("uninstall", "remove")
				}
				if legacy && kind == "uninstall" {
					require.NoError(t, retry(), "no historical versions")
					require.Equal(t, providerObserverPhase, r.phase)
					require.NoError(t, r.exposure(ctx, 0))
					return
				}
				if legacy {
					require.ErrorContains(t, retry(), "uninstall and install again")
					update("issuer-ca", "3", "1")
					update(brokerService, "3", "wrong")
					require.ErrorContains(t, retry(), publishedVersion)
					update(brokerService, "4", "1")
				}
				// No version hint can authorize a replacement, even with
				// the same name, CA bundle and annotation.
				cm, err := f.k.CoreV1().ConfigMaps("fleet").Get(ctx, "issuer-ca", metav1.GetOptions{})
				require.NoError(t, err)
				other := cm.DeepCopy()
				other.UID = "replacement"
				configs := v1.SchemeGroupVersion.WithResource("configmaps")
				require.NoError(t, f.k.Tracker().Update(configs, other, "fleet"))
				require.ErrorContains(t, retry(), "published provider workload changed")
				require.NoError(t, f.k.Tracker().Update(configs, cm, "fleet"))
				require.NoError(t, retry())
			})
		}
	}
}

func TestProviderHandoffGuides(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(data)
	}
	for _, guide := range []string{"provider-identity.md", "../../../deploy/helm/devicechain-fleet/README.md"} {
		text := read(guide)
		for _, setting := range []string{"debug_print_parse", "debug_print_rewritten", "debug_print_plan"} {
			require.Contains(t, text, setting, guide)
		}
	}
	for _, root := range []string{"../../../docs/docs", "../../../docs/i18n/es/docusaurus-plugin-content-docs/current", "../../../docs/i18n/zh-CN/docusaurus-plugin-content-docs/current"} {
		_, section, found := strings.Cut(read(root+"/deployment/fleet-manager.md"), "{#provider-uninstall}")
		require.True(t, found)
		for _, term := range []string{"BackendTLSPolicy", "ConfigMap", "pending-upgrade", publishedVersion} {
			require.Contains(t, section, term, root)
		}
		db := read(root + "/deployment/fleet-provider-databases.md")
		require.NotContains(t, db, "`CONTEXT`", root)
		require.Contains(t, db, "`ALTER ROLE`", root)
	}
}
