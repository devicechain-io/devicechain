// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	coord "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kt "k8s.io/client-go/testing"
)

// The renewal loop looks only now and then, so the lease can be gone or held
// by another run when the upgrade gives it back, with no loss noticed yet. The
// upgrade was not exclusive to its end and must not report success.
func TestProviderUpgradeRequiresLeaseThroughRelease(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	gvr := coord.SchemeGroupVersion.WithResource("leases")
	for _, loss := range []string{"none", "gone", "foreign"} {
		t.Run(loss, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newInstallHarness(t)
				require.NoError(t, h.run(t))
				f := installedUpgrade(t, h)
				ctx := t.Context()
				require.NoError(t, f.r.fence.claim.ReleaseChecked(ctx))
				old := f.r
				fresh, err := newProviderRollout(old.o, old.p, old.c, old.img)
				require.NoError(t, err)
				fresh.timeout, fresh.probe, fresh.external, fresh.verify = old.timeout, old.probe, old.external, old.verify
				*f.r = *fresh
				f.checked = map[string]bool{}
				u := providerUpgrade{r: f.r, request: "next", database: f.upgradeDB}
				require.NoError(t, u.inspect(ctx))
				var out strings.Builder
				err = u.leased(ctx, f.r.o.Context, &out, func(ctx context.Context) error {
					err := u.held(ctx)
					// After the last fenced write, before the lease is given back.
					switch loss {
					case "gone":
						require.NoError(t, f.k.Tracker().Delete(gvr, ns, claimLeaseName))
					case "foreign":
						obj, e := f.k.Tracker().Get(gvr, ns, claimLeaseName)
						require.NoError(t, e)
						lease := obj.(*coord.Lease).DeepCopy()
						other := "another run"
						lease.Spec.HolderIdentity = &other
						require.NoError(t, f.k.Tracker().Update(gvr, lease, ns))
					}
					return err
				})
				if loss == "none" {
					require.NoError(t, err)
					require.Equal(t, "Provider sign-in: https://fleet.example.org\n", out.String())
					_, e := f.k.Tracker().Get(gvr, ns, claimLeaseName)
					require.True(t, apierrors.IsNotFound(e), "lease not given back")
					return
				}
				require.ErrorContains(t, err, "lease lost")
				require.Empty(t, out.String())
				if loss == "foreign" {
					obj, e := f.k.Tracker().Get(gvr, ns, claimLeaseName)
					require.NoError(t, e, "deleted another run's lease")
					require.Equal(t, "another run", *obj.(*coord.Lease).Spec.HolderIdentity)
				}
			})
		})
	}
}

// A same-release upgrade judges the running pods against this binary's own
// stamped record, so a node reporting a platform child of the pinned index is
// accepted exactly as install accepted it. An unrelated digest is refused
// before any write.
func TestProviderSameReleaseUpgradeAcceptsStampedPlatformDigest(t *testing.T) {
	for _, report := range []string{"child", "unrelated"} {
		t.Run(report, func(t *testing.T) {
			h := newInstallHarness(t)
			stampPinTestManifest(t, pinTestManifest("v2.0.0", "operator", "fleet-provider", "user-management", "dc-nats-server", "frontend"))
			require.NoError(t, h.run(t))
			f := installedUpgrade(t, h)
			ctx := t.Context()
			pods := f.k.CoreV1().Pods("fleet")
			list, err := pods.List(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			digest := func(repo string) string {
				if report == "unrelated" {
					return "sha256:" + strings.Repeat("e", 64)
				}
				return pinTestChild("v2.0.0", repo, "arm64")
			}
			changed := 0
			for _, p := range list.Items {
				switch {
				case strings.HasPrefix(p.Name, "user-management-"):
					p.Status.ContainerStatuses[0].ImageID = digest("user-management")
				case strings.HasPrefix(p.Name, "provider-"):
					for i := range p.Status.ContainerStatuses {
						p.Status.ContainerStatuses[i].ImageID = digest("fleet-provider")
					}
					p.Status.InitContainerStatuses[0].ImageID = digest("frontend")
				default:
					continue
				}
				p.Spec.NodeName = "arm64"
				changed++
				_, err = pods.Update(ctx, &p, metav1.UpdateOptions{})
				require.NoError(t, err)
			}
			require.Equal(t, 4, changed)
			err = f.upgrade("next", f.r.img, nil, f.upgradeDB)
			if report == "child" {
				require.NoError(t, err)
				require.True(t, f.https)
				require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
				return
			}
			require.ErrorContains(t, err, "stamped image unverified")
			require.Empty(t, f.writes)
			require.NoError(t, f.r.exposure(ctx, 2))
		})
	}
}

// Every database step runs only behind a confirmed Gateway closure: the wait
// before the first one, which is all that guards a resumed verification, and
// the check before each migration.
func TestProviderUpgradeRequiresGatewayClosure(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	// Neither a database call, a private revision nor a route may follow.
	unpublished := func(t *testing.T, f *rolloutFixture, from int) {
		for _, w := range f.writes[from:] {
			require.NotRegexp(t, `^(migrate|verify) `, w)
			require.False(t, strings.HasPrefix(w, "create "+issuerRoute) || strings.HasPrefix(w, "create "+consoleRoute), w)
			require.False(t, strings.HasPrefix(w, "create sh.helm.release"), w)
		}
		require.NoError(t, f.r.exposure(t.Context(), 0))
	}
	closing := func(f *rolloutFixture, open func() bool) {
		ext := f.r.external
		f.r.external = func(ctx context.Context, g gatewayProof, n int) error {
			if n == 0 && open() {
				return errors.New("issuer still answers through the Gateway")
			}
			return ext(ctx, g, n)
		}
	}
	t.Run("resumed verification", func(t *testing.T) {
		f := installedUpgrade(t, h)
		img := f.r.img
		// Cut after the receipt records both migrations.
		f.cut = 7
		require.PanicsWithValue(t, "interrupted after write", func() { _ = f.upgrade("next", img, nil, f.upgradeDB) })
		require.Equal(t, []string{"migrate 0", "migrate 1"}, slices.DeleteFunc(slices.Clone(f.writes), func(w string) bool { return !strings.HasPrefix(w, "migrate") }))
		f.cut = 0
		closing(f, func() bool { return true })
		before := len(f.writes)
		err := f.upgrade("next", img, nil, f.upgradeDB)
		require.ErrorContains(t, err, "Gateway closure unconfirmed")
		op := f.r.fence.lifecycle.state.Operation
		require.Equal(t, "withdrawing", op.Phase)
		require.Equal(t, 2, op.Upgrade.Migrated)
		unpublished(t, f, before)
	})
	t.Run("before second migration", func(t *testing.T) {
		f := installedUpgrade(t, h)
		closing(f, func() bool { return slices.Contains(f.writes, "migrate 0") })
		err := f.upgrade("next", f.r.img, nil, f.upgradeDB)
		require.ErrorContains(t, err, "issuer still answers")
		require.Equal(t, 1, f.r.fence.lifecycle.state.Operation.Upgrade.Migrated)
		at := slices.Index(f.writes, "migrate 0")
		unpublished(t, f, at+1)
	})
}

// The private stage asks the API server to dry-run each route. A real POST
// there would publish the console before any endpoint is proven.
func TestProviderStageRouteDryRunCannotExpose(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	routes := []string{"httproutes", "tlsroutes"}
	for _, reply := range []string{"options", "refused", "mutated"} {
		t.Run(reply, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			dry := map[string][]string{}
			refusedAt := -1
			for _, resource := range routes {
				f.d.PrependReactor("create", resource, func(a kt.Action) (bool, runtime.Object, error) {
					if f.r.phase == providerPublishPhase {
						return false, nil, nil
					}
					o := a.(kt.CreateAction).GetObject().(*unstructured.Unstructured)
					dry[o.GetName()] = a.(kt.CreateActionImpl).GetCreateOptions().DryRun
					if o.GetName() != consoleRoute || reply == "options" {
						return false, nil, nil
					}
					refusedAt = len(f.writes)
					if reply == "refused" {
						return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), o.GetName(), errors.New(providerDryRunCanary))
					}
					changed := o.DeepCopy()
					rules := changed.Object["spec"].(map[string]any)["rules"].([]any)
					rules[0].(map[string]any)["backendRefs"].([]any)[0].(map[string]any)["name"] = "elsewhere"
					return true, changed, nil
				})
			}
			if reply == "options" {
				f.judge("")
			} else {
				err := f.run()
				require.ErrorContains(t, err, consoleRoute+" server dry-run refused or mutated")
				require.NotContains(t, err.Error(), providerDryRunCanary)
				require.Equal(t, refusedAt, len(f.writes), "wrote after the dry run was refused")
				for i := range f.r.routes {
					_, e := f.d.Tracker().Get(f.r.routes[i].gvr, "fleet", f.r.routes[i].name)
					require.True(t, apierrors.IsNotFound(e), "route %s exists", f.r.routes[i].name)
				}
			}
			for _, name := range []string{issuerRoute, consoleRoute} {
				require.Equal(t, []string{metav1.DryRunAll}, dry[name], name)
			}
		})
	}
}

// Withdrawal deletes only a route whose recorded UID, ownership stamp,
// operation, attempt and spec all still hold. Keeping the UID while changing
// any one of the others must leave that route alone, and its verified peer
// must also be left alone until both are verified.
func TestProviderWithdrawalRefusesEditedAcknowledgedRoute(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	edits := map[string]func(*unstructured.Unstructured){
		"operation": func(o *unstructured.Unstructured) { annotate(o, operationKey, "different") },
		"attempt":   func(o *unstructured.Unstructured) { annotate(o, attemptKey, "99") },
		"scope":     func(o *unstructured.Unstructured) { annotate(o, installScope, "dcctl-provider/other") },
		"helm":      func(o *unstructured.Unstructured) { annotate(o, "meta.helm.sh/release-name", "other") },
		"backend": func(o *unstructured.Unstructured) {
			rules := o.Object["spec"].(map[string]any)["rules"].([]any)
			rules[0].(map[string]any)["backendRefs"].([]any)[0].(map[string]any)["port"] = int64(8443)
		},
	}
	for i := range 2 {
		for name, edit := range edits {
			t.Run(name+"/"+[]string{"issuer", "console"}[i], func(t *testing.T) {
				f := newRolloutFixture(t, h)
				f.judge("")
				require.NotEmpty(t, f.r.record.UID[0])
				require.NotEmpty(t, f.r.record.UID[1])
				target, peer := f.r.routes[i], f.r.routes[1-i]
				obj, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
				require.NoError(t, err)
				live := obj.(*unstructured.Unstructured).DeepCopy()
				uid := live.GetUID()
				edit(live)
				require.NoError(t, f.d.Tracker().Update(target.gvr, live, "fleet"))
				obj, err = f.d.Tracker().Get(target.gvr, "fleet", target.name)
				require.NoError(t, err)
				edited := obj.(*unstructured.Unstructured).DeepCopy()
				require.Equal(t, uid, edited.GetUID())
				f.writes = nil
				err = f.r.withdraw(t.Context())
				require.ErrorContains(t, err, "foreign or unacknowledged "+target.kind+"/"+target.name)
				require.NotContains(t, f.writes, "delete "+target.name)
				obj, err = f.d.Tracker().Get(target.gvr, "fleet", target.name)
				require.NoError(t, err)
				require.Equal(t, edited, obj)
				require.NotContains(t, f.writes, "delete "+peer.name)
				_, err = f.d.Tracker().Get(peer.gvr, "fleet", peer.name)
				require.NoError(t, err, "deleted peer of an ambiguous route")
			})
		}
	}
}

func annotate(o *unstructured.Unstructured, key, value string) {
	a := o.GetAnnotations()
	a[key] = value
	o.SetAnnotations(a)
}
