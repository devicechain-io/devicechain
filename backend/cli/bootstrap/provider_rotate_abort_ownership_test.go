// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	coord "k8s.io/api/coordination/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kt "k8s.io/client-go/testing"
)

// replaceSecret puts another object at name: a new UID, the same content.
func (g *abortRig) replaceSecret(name string, uid types.UID) {
	obj, err := g.f.k.Tracker().Get(secretsResource, "fleet", name)
	require.NoError(g.t, err)
	other := obj.(*v1.Secret).DeepCopy()
	other.UID, other.ResourceVersion = uid, "7"
	require.NoError(g.t, g.f.k.Tracker().Delete(secretsResource, "fleet", name))
	require.NoError(g.t, g.f.k.Tracker().Add(other))
}

func (g *abortRig) requireSecret(name string, uid types.UID) {
	obj, err := g.f.k.CoreV1().Secrets("fleet").Get(g.t.Context(), name, metav1.GetOptions{})
	require.NoError(g.t, err)
	require.Equal(g.t, uid, obj.UID)
	require.NotContains(g.t, g.f.writes, "delete "+name)
}

func (g *abortRig) requireAbsent(name string) {
	_, err := g.f.k.CoreV1().Secrets("fleet").Get(g.t.Context(), name, metav1.GetOptions{})
	require.True(g.t, apierrors.IsNotFound(err), "Secret/%s: %v", name, err)
}

// A staged Secret whose create reply was lost carries the expected name and
// annotations whoever created it. The abort never deletes it: not dcctl's
// own, and not a foreign one created in the same window. The operator
// removes it after checking who created it, and the same abort finishes.
func TestProviderRotateAbortPendingCreate(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "own", true: "foreign"}[foreign], func(t *testing.T) {
			g := newAbortRig(t, "identity-db")
			name := g.staged()[0]
			key := "Secret/" + name
			g.loseReply = name
			_, interrupted := cut(g.forward)
			require.True(t, interrupted)
			require.Equal(t, "create "+key, g.state().Operation.Pending)
			uid := types.UID(name)
			if foreign {
				uid = "foreign"
				g.replaceSecret(name, uid)
			}
			for range 2 {
				err := g.abort()
				require.ErrorContains(t, err, key)
				require.ErrorContains(t, err, "reply was lost")
				g.requireSecret(name, uid)
				require.Contains(t, g.state().Rotation.Unacknowledged, key)
				require.Empty(t, g.state().Operation.Pending)
			}
			require.Equal(t, "aborting", g.state().Rotation.Step)
			require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", name))
			require.NoError(t, g.abort())
			require.NoError(t, g.judgeAborted())
			require.Empty(t, g.state().Rotation.Unacknowledged)
		})
	}
	// The forward run keeps its rule: it uses the Secret after its content
	// check, but never grants a later rotation permission to delete it.
	t.Run("forward", func(t *testing.T) {
		g := newAbortRig(t, "identity-db")
		name := g.staged()[0]
		g.loseReply = name
		_, interrupted := cut(g.forward)
		require.True(t, interrupted)
		require.NoError(t, g.forward())
		require.NoError(t, g.judgeRetired())
		require.NotContains(t, g.state().Created, "Secret/"+name)
	})
}

func TestProviderRotateRetirementProvenance(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			g := newAbortRig(t, "signing")
			first := g.staged()[0]
			if lost {
				g.loseReply = first
				_, interrupted := cut(g.forward)
				require.True(t, interrupted)
				g.replaceSecret(first, "foreign")
			}
			require.NoError(t, g.forward())
			g.o.Request, g.switched = "rotate-again", false
			if lost {
				require.ErrorContains(t, g.forward(), "cannot prove creation of Secret/"+first)
				g.requireSecret(first, "foreign")
				require.Equal(t, "retiring", g.state().Rotation.Step)
				require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", first))
			}
			require.NoError(t, g.forward())
			require.NoError(t, g.judgeRetired())
			g.requireAbsent(first)
			require.NotContains(t, g.state().Created, "Secret/"+first)
		})
	}
}

// The object can change between the abort's GET and its DELETE. The DELETE
// carries the UID and resourceVersion the GET saw, so a replacement is never
// deleted, and a changed object is deleted only after a fresh look.
func TestProviderRotateAbortDeleteRace(t *testing.T) {
	t.Run("replaced", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		g.drive("draining")
		name := g.staged()[0]
		g.beforeDelete = func(n string) { g.replaceSecret(n, "foreign") }
		require.ErrorContains(t, g.abort(), name)
		g.requireSecret(name, "foreign")
		require.Equal(t, "aborting", g.state().Rotation.Step)
		require.ErrorContains(t, g.abort(), name)
		g.requireSecret(name, "foreign")
	})
	t.Run("changed", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		g.drive("draining")
		name := g.staged()[0]
		g.beforeDelete = func(n string) {
			obj, err := g.f.k.Tracker().Get(secretsResource, "fleet", n)
			require.NoError(t, err)
			s := obj.(*v1.Secret).DeepCopy()
			s.ResourceVersion = "99"
			require.NoError(t, g.f.k.Tracker().Update(secretsResource, s, "fleet"))
		}
		require.ErrorContains(t, g.abort(), name)
		g.requireSecret(name, types.UID(name))
		require.NoError(t, g.abort())
		require.NoError(t, g.judgeAborted())
	})
}

// A staged Secret the receipt records, removed by someone else. The forward
// run refuses its absence, as before. The abort confirms the absence and
// forgets that one UID while the database excludes every switch, then
// finishes. A foreign object in its place still stops it (ForeignSecret).
func TestProviderRotateAbortAbsentStaged(t *testing.T) {
	for _, stop := range []string{"draining", "before-commit"} {
		t.Run(stop, func(t *testing.T) {
			g := newAbortRig(t, "identity-db")
			g.drive(stop)
			name := g.staged()[0]
			require.NotEmpty(t, g.state().Objects["Secret/"+name])
			require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", name))
			n := len(g.f.writes)
			require.ErrorContains(t, g.forward(), name)
			require.Len(t, g.f.writes, n, "a refused forward run wrote")
			require.NoError(t, g.abort())
			require.True(t, g.held["draining"], "the repair was written outside the database exclusion")
			require.NoError(t, g.judgeAborted())
		})
	}
	t.Run("during", func(t *testing.T) {
		g := newAbortRig(t, "identity-db")
		g.drive("draining")
		name := g.staged()[0]
		g.onProof[3] = func() { require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", name)) }
		require.ErrorContains(t, g.abort(), name)
		require.Equal(t, "aborting", g.state().Rotation.Step)
		require.NoError(t, g.abort())
		require.NoError(t, g.judgeAborted())
	})
}

// An immutable TLS Secret recreated with its original content while the
// rotation was open has a new UID, so the restored release computes a new
// template annotation. The abort drains a Deployment still running the old
// template, and reconcile restores it. Covers recreation before the drain,
// after both scale-downs and after the first one only.
func TestProviderRotateAbortRecreatedInput(t *testing.T) {
	for _, stop := range []string{"staging", "draining", "one-drained", "before-commit"} {
		t.Run(stop, func(t *testing.T) {
			g := newAbortRig(t, "signing")
			if stop == "one-drained" {
				drained, armed := 0, true
				g.f.d.PrependReactor("update", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
					n, _, _ := unstructured.NestedInt64(a.(kt.UpdateAction).GetObject().(*unstructured.Unstructured).Object, "spec", "replicas")
					if armed && n == 0 {
						if drained++; drained == 2 {
							armed = false
							panic("cut after one Deployment drained")
						}
					}
					return false, nil, nil
				})
				_, interrupted := cut(g.forward)
				require.True(t, interrupted)
				require.Equal(t, 2, drained, "the second scale-down was not the cut")
			} else {
				g.drive(stop)
			}
			g.replaceSecret("fleet-identity-tls", "recreated")
			require.NoError(t, g.abort())
			require.NoError(t, g.judgeAborted())
		})
	}
}

// The original signer is proved on every endpoint publication probes, even
// in a new process that never ran the forward database pass.
func TestProviderRotateAbortSigner(t *testing.T) {
	g := newAbortRig(t, "signing")
	g.drive("draining")
	g.advertised = "new"
	require.Error(t, g.abort(), "an endpoint advertising another signer was accepted")
	require.Contains(t, g.probed, "old")
	g.advertised = ""
	require.NoError(t, g.abort())
	require.NoError(t, g.judgeAborted())
}

// The abort reports success only when this run still held the lease as it
// gave it back, as provider upgrade does.
func TestProviderRotateAbortRequiresLeaseThroughRelease(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	gvr := coord.SchemeGroupVersion.WithResource("leases")
	for _, loss := range []string{"none", "gone", "foreign"} {
		t.Run(loss, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newAbortRig(t, "signing")
				g.drive("draining")
				ctx := t.Context()
				require.NoError(t, g.f.r.fence.claim.ReleaseChecked(ctx))
				x := g.aborter()
				require.NoError(t, x.inspect(ctx))
				var out strings.Builder
				err := x.leased(ctx, g.f.r.o.Context, &out, func(ctx context.Context) error {
					err := x.held(ctx)
					switch loss {
					case "gone":
						require.NoError(t, g.f.k.Tracker().Delete(gvr, ns, claimLeaseName))
					case "foreign":
						obj, e := g.f.k.Tracker().Get(gvr, ns, claimLeaseName)
						require.NoError(t, e)
						lease := obj.(*coord.Lease).DeepCopy()
						other := "another run"
						lease.Spec.HolderIdentity = &other
						require.NoError(t, g.f.k.Tracker().Update(gvr, lease, ns))
					}
					return err
				})
				if loss == "none" {
					require.NoError(t, err)
					require.True(t, slices.Contains(strings.Split(out.String(), "\n"), "Provider rotation aborted. The current credentials remain in use."), out.String())
					return
				}
				require.ErrorContains(t, err, "lease lost")
				require.NotContains(t, out.String(), "aborted")
			})
		})
	}
}

// The hold excludes cooperating dcctl writers, and only while its session
// lives. A switch it cannot exclude can land after the aborting CAS: the
// runtime role altering its own password, or any change once the hold's
// session died. The abort proves the credentials again before it deletes
// anything, and a switch found then leaves aborting to the forward run.
func TestProviderRotateAbortRecheck(t *testing.T) {
	staged := func(g *abortRig) {
		for _, name := range g.staged() {
			g.requireSecret(name, types.UID(name))
		}
	}
	t.Run("before-route-deletion", func(t *testing.T) {
		g := newAbortRig(t, "identity-db")
		g.drive("staging")
		g.afterDecide = func() { g.switched = true }
		require.ErrorIs(t, g.abort(), errAbortRefused)
		require.Equal(t, "aborting", g.state().Rotation.Step)
		require.NoError(t, g.f.r.exposure(t.Context(), 2), "routes deleted before recheck")
		require.NoError(t, g.forward())
		require.NoError(t, g.judgeRetired())
	})
	t.Run("self-alter", func(t *testing.T) {
		g := newAbortRig(t, "identity-db")
		g.drive("draining")
		g.afterDecide = func() { g.switched = true }
		require.ErrorIs(t, g.abort(), errAbortRefused)
		require.Equal(t, 4, g.proofs, "no recheck after the CAS")
		require.Equal(t, "aborting", g.state().Rotation.Step)
		staged(g)
		require.ErrorIs(t, g.abort(), errAbortRefused)
		staged(g)
		require.NoError(t, g.forward())
		require.NoError(t, g.judgeRetired())
	})
	t.Run("hold-lost", func(t *testing.T) {
		for _, lands := range []bool{false, true} {
			g := newAbortRig(t, "identity-db")
			g.drive("draining")
			g.loseHold = true
			require.ErrorIs(t, g.abort(), errAbortHoldLost)
			require.Equal(t, "aborting", g.state().Rotation.Step)
			staged(g)
			if !lands {
				require.NoError(t, g.abort())
				require.NoError(t, g.judgeAborted())
				continue
			}
			// With the lock released, a switch landed before the retry.
			g.switched = true
			require.ErrorIs(t, g.abort(), errAbortRefused)
			staged(g)
			require.NoError(t, g.forward())
			require.NoError(t, g.judgeRetired())
		}
	})
	t.Run("open-at-recheck", func(t *testing.T) {
		g := newAbortRig(t, "identity-db")
		g.drive("draining")
		g.lateCommit = 4
		require.ErrorIs(t, g.abort(), errAbortLocked)
		require.True(t, g.switched)
		require.Equal(t, "aborting", g.state().Rotation.Step)
		staged(g)
		require.NoError(t, g.forward())
		require.NoError(t, g.judgeRetired())
	})
}

// A receipt written by an earlier build carries no mark: it may hold a
// staged Secret's UID taken after a lost create reply. The abort deletes no
// staged Secret of such a receipt. It names each one, and the same abort
// finishes once the operator has removed them.
func TestProviderRotateAbortLegacyReceipt(t *testing.T) {
	g := newAbortRig(t, "identity-db")
	g.drive("draining")
	require.True(t, g.state().Rotation.Marked, "this build does not mark its receipts")
	cm, err := g.f.k.CoreV1().ConfigMaps("fleet").Get(t.Context(), lifecycleName, metav1.GetOptions{})
	require.NoError(t, err)
	s := g.state()
	rot := *s.Rotation
	rot.Marked = false
	s.Rotation = &rot
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "Marked", "the legacy shape still names the mark")
	cm = cm.DeepCopy()
	cm.Data[lifecycleKey] = string(raw)
	require.NoError(t, g.f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("configmaps"), cm, "fleet"))
	name := g.staged()[0]
	for range 2 {
		err = g.abort()
		require.ErrorContains(t, err, name)
		require.ErrorContains(t, err, "earlier dcctl build")
		g.requireSecret(name, types.UID(name))
	}
	require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", name))
	require.NoError(t, g.abort())
	require.NoError(t, g.judgeAborted())
}

// A staged Secret removed after the switch committed, with the receipt still
// at draining. The abort refuses (the switch landed), and the forward run,
// whose database pass finds the switch, stages it again from the same
// candidate and finishes. Without the switch it still refuses (AbsentStaged).
func TestProviderRotateMissingStagedAfterSwitch(t *testing.T) {
	// The forward run re-stages in three writes: the inventory without the
	// lost UID, the create intent, the create. A cut after each, or none
	// (0), must leave a retry that still finds what it owes.
	for _, n := range []int{0, 1, 2, 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			g := newAbortRig(t, "identity-db")
			g.drive("after-commit")
			require.Equal(t, "draining", g.state().Rotation.Step)
			name := g.staged()[0]
			require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", name))
			require.ErrorIs(t, g.abort(), errAbortRefused)
			if n != 0 {
				base := len(g.f.writes)
				g.f.cut = base + n
				_, interrupted := cut(g.forward)
				g.f.cut = 0
				require.True(t, interrupted, "cut %d", n)
				want := []string{"update fleet-provider-lifecycle", "update fleet-provider-lifecycle", "create " + name}[n-1]
				require.Equal(t, want, g.f.writes[base+n-1], "cut %d landed on another write", n)
				require.ErrorIs(t, g.abort(), errAbortRefused)
			}
			require.NoError(t, g.forward())
			require.NoError(t, g.judgeRetired())
			_, err := g.f.k.CoreV1().Secrets("fleet").Get(t.Context(), name, metav1.GetOptions{})
			require.NoError(t, err, "the staged Secret was not staged again")
		})
	}
}

func TestProviderRotateRecordedSwitchRestage(t *testing.T) {
	for _, step := range []string{"switching", "proving", "retiring", "retired"} {
		t.Run(step, func(t *testing.T) {
			g := newAbortRig(t, "identity-db")
			g.drive(step)
			name := g.staged()[0]
			require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", name))
			g.f.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
				s := a.(kt.CreateAction).GetObject().(*v1.Secret)
				if s.Name != name {
					return false, nil, nil
				}
				s.UID, s.ResourceVersion, s.Namespace = "recreated", "2", "fleet"
				require.NoError(t, g.f.k.Tracker().Create(secretsResource, s, "fleet"))
				return true, s, nil
			})
			require.ErrorIs(t, g.abort(), errAbortSwitched)
			require.NoError(t, g.forward())
			require.NoError(t, g.judgeRetired())
			g.requireSecret(name, "recreated")
			require.Equal(t, "recreated/2", g.f.r.versions[name])
		})
	}
}

// A drain the forward run started is still under way: both Deployments are
// at zero but an old pod is terminating. The abort never scales anything back
// up while it does. It stops, and the same abort finishes once the pod is
// gone.
func TestProviderRotateAbortWaitsForDrain(t *testing.T) {
	g := newAbortRig(t, "signing")
	g.drive("before-commit")
	now := metav1.Now()
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "provider-old", Namespace: "fleet", UID: "old-pod", DeletionTimestamp: &now, Finalizers: []string{"example.org/slow"},
		Labels: map[string]string{"app.kubernetes.io/name": providerService}}}
	require.NoError(t, g.f.k.Tracker().Add(pod))
	scaled := 0
	g.f.d.PrependReactor("update", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
		if n, _, _ := unstructured.NestedInt64(a.(kt.UpdateAction).GetObject().(*unstructured.Unstructured).Object, "spec", "replicas"); n > 0 {
			scaled++
		}
		return false, nil, nil
	})
	require.Error(t, g.abort())
	require.Zero(t, scaled, "scaled up while an old consumer was still terminating")
	require.NoError(t, g.f.k.Tracker().Delete(v1.SchemeGroupVersion.WithResource("pods"), "fleet", "provider-old"))
	require.NoError(t, g.abort())
	require.NoError(t, g.judgeAborted())
	require.Positive(t, scaled)
}

// The production dispatch: each credential's decision runs inside its own
// hold, and each hold failure reads as what it is.
func TestProviderRotateAbortHoldDispatch(t *testing.T) {
	var got []string
	inside := false
	holds := abortHolds{
		password: func(ctx context.Context, area string, fn func(context.Context) error) error {
			got = append(got, "password "+area)
			inside = true
			defer func() { inside = false }()
			return fn(ctx)
		},
		adoption: func(ctx context.Context, fn func(context.Context) error) error {
			got = append(got, "adoption")
			inside = true
			defer func() { inside = false }()
			return fn(ctx)
		},
	}
	for credential, want := range map[string]string{"identity-db": "password user-management", "fleet-db": "password fleet", "adoption": "adoption", "signing": "", "trust": ""} {
		got = nil
		x := &rotationRun{o: ProviderRotateOptions{Credential: credential}}
		decided := false
		require.NoError(t, x.exclude(t.Context(), holds, func(context.Context) error {
			decided = true
			require.Equal(t, want != "", inside, "%s decided outside its hold", credential)
			return nil
		}))
		require.True(t, decided)
		if want == "" {
			require.Empty(t, got, credential)
		} else {
			require.Equal(t, []string{want}, got, credential)
		}
	}
	x := &rotationRun{o: ProviderRotateOptions{Credential: "everything"}}
	require.ErrorIs(t, x.exclude(t.Context(), holds, nil), errAbortRefused)
	for failure, want := range map[error]error{provider.ErrSwitchLocked: errAbortLocked, provider.ErrSwitchUnexcluded: errAbortRefused, provider.ErrHoldLost: errAbortHoldLost} {
		x := &rotationRun{o: ProviderRotateOptions{Credential: "fleet-db"}}
		failing := abortHolds{password: func(context.Context, string, func(context.Context) error) error { return failure }}
		require.ErrorIs(t, x.exclude(t.Context(), failing, nil), want)
	}
}
