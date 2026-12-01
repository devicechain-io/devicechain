// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/action"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// uidAssigningClientset is a fake that gives every created Secret a fresh UID, as an API server
// does (and settles its StringData): the fake leaves it empty, and a stamp of an empty UID could not tell a re-created Secret from
// the one it replaced.
func uidAssigningClientset() *fake.Clientset {
	c := fake.NewSimpleClientset()
	n := 0
	c.PrependReactor("create", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if s, ok := a.(k8stesting.CreateAction).GetObject().(*corev1.Secret); ok {
			n++
			s.UID = types.UID(fmt.Sprintf("secret-uid-%d", n))
			// ...and stores StringData as Data in the same write, as an API server does, so the
			// re-run reads a usable credential without a second write moving the version.
			for k, v := range s.StringData {
				if s.Data == nil {
					s.Data = map[string][]byte{}
				}
				s.Data[k] = []byte(v)
			}
			s.StringData = nil
		}
		return false, nil, nil
	})
	return c
}

func mintStampsOf(t *testing.T, vals map[string]interface{}) map[string]interface{} {
	t.Helper()
	inst, _ := vals["instance"].(map[string]interface{})
	m, _ := inst["areaMintCredentialStamps"].(map[string]interface{})
	return m
}

// 🔴 A MINT SECRET THIS RUN CREATED CHANGES THE STAMP; ONE IT LEFT ALONE DOES NOT. The stamp is what
// rolls user-management and the area onto a new credential, so it must move exactly when the
// Secret did: a re-run that changed nothing must hand the release the same values (and roll
// nothing), and a re-mint after the Secret was lost must hand it a different one.
func TestAMintSecretThisRunCreatedChangesTheStampAndNoOtherRunDoes(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	c := uidAssigningClientset()

	first := map[string]interface{}{}
	if _, err := prepareAreaMintCredentials(ctx, c, st, first); err != nil {
		t.Fatal(err)
	}
	created := mintStampsOf(t, first)["automation"]
	if s, _ := created.(string); s == "" {
		t.Fatalf("a created mint Secret put no stamp into the release values: %v", first)
	}

	// Unchanged: a re-run mints nothing, so the release values do not move.
	again := map[string]interface{}{}
	if _, err := prepareAreaMintCredentials(ctx, c, st, again); err != nil {
		t.Fatal(err)
	}
	if got := mintStampsOf(t, again)["automation"]; got != created {
		t.Fatalf("a re-run that minted nothing changed the stamp from %v to %v, which would restart "+
			"user-management and the area for nothing", created, got)
	}

	// Replaced: the Secret is lost, this run mints a new credential, and the stamp moves.
	if err := c.CoreV1().Secrets(ns).Delete(ctx, areaMintSecretName(st.Instance, "automation"), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	remint := map[string]interface{}{}
	if _, err := prepareAreaMintCredentials(ctx, c, st, remint); err != nil {
		t.Fatal(err)
	}
	if got := mintStampsOf(t, remint)["automation"]; got == created || got == nil || got == "" {
		t.Fatalf("a re-minted credential left the stamp at %v, so user-management would keep checking the "+
			"lost one until the kubelet synced the Secret", got)
	}
}

// A run that deploys no area-bound area reads nothing and stamps nothing; a Secret that cannot be
// read after ensureAreaMintSecrets is an error, never a release without the stamp.
func TestAreaMintStampsFailClosedAndStayOutOfOtherProfiles(t *testing.T) {
	ctx := context.Background()
	t.Run("no area-bound area", func(t *testing.T) {
		st := mintState(t)
		st.Profile = "default"
		c := fake.NewSimpleClientset()
		stamps, err := areaMintCredentialStamps(ctx, c, st)
		if err != nil || stamps != nil || len(c.Actions()) != 0 {
			t.Fatalf("got %v, %v after %d calls; want nothing read and nothing stamped", stamps, err, len(c.Actions()))
		}
		vals := map[string]interface{}{}
		withAreaMintCredentialStamps(vals, stamps)
		if len(vals) != 0 {
			t.Fatalf("no stamps still wrote %v", vals)
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := areaMintCredentialStamps(ctx, fake.NewSimpleClientset(), mintState(t)); !apierrors.IsNotFound(err) {
			t.Fatalf("a missing mint Secret was stamped as %v", err)
		}
	})
}

// The chart half: the stamp lands on the pod template of exactly the Deployments that mount the
// credential, so a new stamp is a new pod template for user-management and the area (which the
// release rolls and waits for) and for nothing else; the same stamp renders the same template.
func TestTheChartStampsTheMintCredentialOnEveryPodThatMountsIt(t *testing.T) {
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	const key = areaMintStampAnnotationPrefix + "automation"

	annotations := func(t *testing.T, profile, stamp string) map[string]string {
		t.Helper()
		st.Profile = profile
		vals := helmValues(st)
		withAreaMintCredentialStamps(vals, map[string]string{"automation": stamp})
		out := map[string]string{}
		for _, d := range renderChartDocs(t, shippedChart(t), vals) {
			if d["kind"] != "Deployment" {
				continue
			}
			name, _ := d["metadata"].(map[string]interface{})["name"].(string)
			tmpl, _ := d["spec"].(map[string]interface{})["template"].(map[string]interface{})
			meta, _ := tmpl["metadata"].(map[string]interface{})
			ann, _ := meta["annotations"].(map[string]interface{})
			if v, ok := ann[key].(string); ok {
				out[name] = v
			}
		}
		return out
	}

	got := annotations(t, "full", "stamp-1")
	if len(got) != 2 || got["user-management"] != "stamp-1" || got["automation"] != "stamp-1" {
		t.Fatalf("the stamp is on %v; want it on user-management and automation, and only there", got)
	}
	if next := annotations(t, "full", "stamp-2"); next["user-management"] != "stamp-2" || next["automation"] != "stamp-2" {
		t.Fatalf("a new stamp rendered %v, so the release would roll neither pod onto the new credential", next)
	}
	if none := annotations(t, "default", "stamp-1"); len(none) != 0 {
		t.Fatalf("a profile without automation stamped %v", none)
	}
}

// 🔴 THE STAMP IS ONLY WORTH ITS ROLLOUT IF THE RELEASE WAITS FOR IT, AND THE WAIT IS BOUNDED. The
// report "upgraded" comes after the upgrade action returns, so an action that does not wait would
// report it while user-management still checks the old credential; one with no timeout would hang
// on a rollout that never becomes ready instead of failing with Helm's timeout error.
func TestTheChartUpgradeWaitsForTheRolloutWithABound(t *testing.T) {
	upg := newHelmUpgrade(&action.Configuration{}, "dc-inst")
	if !upg.Wait {
		t.Fatal("the chart upgrade does not wait for the rollout it starts")
	}
	if upg.Timeout <= 0 || upg.Timeout > 30*time.Minute {
		t.Fatalf("the chart upgrade waits %v; want a positive bound", upg.Timeout)
	}
}
