// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestDisableAreaStopsSQLAfterTakeover(t *testing.T) {
	savedLogin, savedDB := upgradeLoginSession, upgradeDatabaseSession
	t.Cleanup(func() { upgradeLoginSession, upgradeDatabaseSession = savedLogin, savedDB })
	// Lose the Lease during a statement. Only session-local unwinding is safe afterwards.
	for i, after := range slices.Concat(dropOpening, dropRevokes, dropTakeBack) {
		t.Run(after, func(t *testing.T) {
			st, steal := heldState(t, cleanupState())
			d := newDropScript(t)
			upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error {
				return fn(d.main)
			}
			upgradeDatabaseSession = func(ctx context.Context, _ *State, database string, fn func(instanceDBQuerier) error) error {
				return d.open(ctx, database, fn)
			}
			lostAt := 0
			d.main.execErr = func(string) error {
				if len(d.log) == i+2 { // the admission lock precedes the drop
					lostAt = len(d.log)
					steal()
				}
				return nil
			}
			d.inst.execErr = d.main.execErr
			reads := d.main.reads
			d.main.reads = func(sql string) (scriptedRow, bool) {
				if sql == areaLoginSessionsSQL && lostAt != 0 {
					t.Error("terminated sessions after takeover")
				}
				return reads(sql)
			}
			_, err := cleanupDisabledArea(t.Context(), fake.NewSimpleClientset(), st)
			if lostAt == 0 || !errors.Is(err, ErrClaimLost) {
				t.Fatalf("takeover at %d, got %v, want Lease loss", lostAt, err)
			}
			for _, stmt := range d.log[lostAt:] {
				if stmt != "inst: ROLLBACK" && stmt != "main: RESET ROLE" && stmt != "main: select pg_advisory_unlock($1)" {
					t.Fatalf("sent %s after takeover", stmt)
				}
			}
			if slices.Contains(d.log, "inst: BEGIN") && !slices.Contains(d.log, "inst: COMMIT") && !slices.Contains(d.log, "inst: ROLLBACK") {
				t.Error("did not roll back the interrupted revokes")
			}
		})
	}
}

func TestAreaMintRefusesSuccessorSecret(t *testing.T) {
	for _, database := range []bool{true, false} {
		st := mintState(t)
		name := areaMintSecretName(st.Instance, "automation")
		if database {
			name = areaDatabaseSecretName(st.Instance, "automation")
		}
		t.Run(name, func(t *testing.T) {
			ns := InstanceNamespace(st.Instance)
			winner := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Data: map[string][]byte{secretKeyPassword: []byte("winner"), areaMintCredentialKey: []byte("winner")}}
			setAnnotations(winner, instanceOwner(st.Instance, st.InstanceUID), "winner")
			winner.Annotations[areaDatabaseGenerationAnnotation] = "winner"
			c := fake.NewSimpleClientset(winner)
			// The initial read saw absence. By the time we mint, the successor has created it.
			first := true
			c.PrependReactor("get", "secrets", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if first && a.(clienttesting.GetAction).GetName() == name {
					first = false
					return true, nil, apierrors.NewNotFound(a.GetResource().GroupResource(), name)
				}
				return false, nil, nil
			})
			var err error
			if database {
				_, err = ensureAreaDatabaseSecrets(t.Context(), c, st, []areaLimit{{Area: "automation", Limit: 40}})
			} else {
				err = ensureAreaMintSecrets(t.Context(), c, st)
			}
			var conflict *ErrForeignSecret
			if !errors.As(err, &conflict) || st.mintedAreaLogins["automation"] {
				t.Errorf("mint returned %v, want conflict without recording a mint", err)
			}
			got, err := c.CoreV1().Secrets(ns).Get(t.Context(), name, metav1.GetOptions{})
			if err != nil || string(got.Data[secretKeyPassword]) != "winner" || string(got.Data[areaMintCredentialKey]) != "winner" ||
				got.Annotations[areaDatabaseGenerationAnnotation] != "winner" {
				t.Fatalf("successor's Secret did not survive the mint (read error %v)", err)
			}
		})
	}
}

func TestAlertUpgradePinsSecretFromWiringCheck(t *testing.T) {
	s := alertConfigSecret("original", dcv1beta1.AlertRouting{})
	s.ResourceVersion = "11"
	c := fake.NewSimpleClientset(s)
	dyn := stackClient(alertConfigSecretName)
	dyn.PrependReactor("list", "alertmanagers", func(clienttesting.Action) (bool, runtime.Object, error) {
		winner := alertConfigSecret("winner", dcv1beta1.AlertRouting{})
		winner.ResourceVersion = "12"
		if err := c.Tracker().Update(corev1.SchemeGroupVersion.WithResource("secrets"), winner, monitoringNamespace); err != nil {
			t.Fatal(err)
		}
		return false, nil, nil
	})
	c.PrependReactor("update", "secrets", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if a.(clienttesting.UpdateAction).GetObject().(*corev1.Secret).ResourceVersion == "11" {
			return true, nil, apierrors.NewConflict(a.GetResource().GroupResource(), s.Name, errors.New("stale Secret"))
		}
		return false, nil, nil
	})
	_, err := applyAlertRoutingUpgrade(t.Context(), c, dyn, &State{AlertRouting: AlertRoutingRequest{Webhook: testWebhook}})
	if !apierrors.IsConflict(err) || string(getAlertSecret(t, c).Data[alertConfigKey]) != "winner" {
		t.Fatalf("upgrade failed to protect the successor's routing, got %v", err)
	}
}

// A successor that publishes takes the Lease first, so the conflicting patch is retried only
// as far as the Lease check, which refuses it: the successor's clear stands.
func TestAlertPublicationPinsInstanceRevision(t *testing.T) {
	st, steal := heldState(t, &State{Instance: "prod"})
	obj := declaredInstance(t, "prod", nil)
	obj.SetResourceVersion("20")
	dyn := stackClient(alertConfigSecretName, obj)
	dyn.PrependReactor("patch", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
		var patch unstructured.Unstructured
		if err := json.Unmarshal(a.(clienttesting.PatchAction).GetPatch(), &patch.Object); err != nil {
			t.Fatal(err)
		}
		if patch.GetResourceVersion() != "20" {
			t.Fatalf("patched after the successor's publication, at revision %q", patch.GetResourceVersion())
		}
		steal()
		winner := obj.DeepCopy()
		winner.SetResourceVersion("21")
		winner.SetAnnotations(map[string]string{dcv1beta1.AnnotationAlertRouting: "none"})
		if err := dyn.Tracker().Update(instanceGVR, winner, ""); err != nil {
			t.Fatal(err)
		}
		return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale Instance"))
	})
	routing := dcv1beta1.AlertRouting{Receivers: []string{"webhook"}}
	errs := publishAlertRoutingForInstances(t.Context(), fake.NewSimpleClientset(alertConfigSecret("config", routing)), dyn, st, []string{"prod"}, routing)
	if len(errs) != 1 || !errors.Is(errs[0], ErrClaimLost) || readBack(t, dyn, "prod").Annotations[dcv1beta1.AnnotationAlertRouting] != "none" {
		t.Fatalf("publication failed to protect the successor's clear, got %v", errs)
	}
}

// The operator's status writes move the Instance's resourceVersion too. While the Lease is
// still held, that conflict is retried from a fresh read rather than failing an upgrade.
func TestAlertPublicationRetriesStatusConflict(t *testing.T) {
	st, _ := heldState(t, &State{Instance: "prod"})
	obj := declaredInstance(t, "prod", nil)
	obj.SetResourceVersion("20")
	withField(t, obj, "kept", "spec", "futureSetting")
	dyn := stackClient(alertConfigSecretName, obj)
	var sent []string
	dyn.PrependReactor("patch", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
		var patch unstructured.Unstructured
		if err := json.Unmarshal(a.(clienttesting.PatchAction).GetPatch(), &patch.Object); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, patch.GetResourceVersion())
		if len(sent) > 1 {
			return false, nil, nil
		}

		status := obj.DeepCopy()
		status.SetResourceVersion("21")
		if err := dyn.Tracker().Update(instanceGVR, status, ""); err != nil {
			t.Fatal(err)
		}
		return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("status moved"))
	})
	routing := dcv1beta1.AlertRouting{Receivers: []string{"webhook"}}
	errs := publishAlertRoutingForInstances(t.Context(), fake.NewSimpleClientset(alertConfigSecret("config", routing)), dyn, st, []string{"prod"}, routing)
	if !slices.Equal(sent, []string{"20", "21"}) || len(errs) != 0 ||
		readBack(t, dyn, "prod").Annotations[dcv1beta1.AnnotationAlertRouting] != routing.Format() {
		t.Fatalf("a status-only conflict failed the publication: revisions %q, errors %v", sent, errs)
	}
	raw, err := dyn.Tracker().Get(instanceGVR, "", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := unstructured.NestedString(raw.(*unstructured.Unstructured).Object, "spec", "futureSetting"); err != nil || got != "kept" {
		t.Fatalf("narrow patch lost a newer declaration field: got %q, error %v", got, err)
	}
}

// Ownership lost while the retry rereads the effective routing (after its own Lease check)
// is only caught by the confirmation immediately before dispatch; it must stop the patch.
func TestAlertPublicationRetryLosesTheLeaseDuringRevalidation(t *testing.T) {
	st, steal := heldState(t, &State{Instance: "prod"})
	obj := declaredInstance(t, "prod", nil)
	obj.SetResourceVersion("20")
	dyn := stackClient(alertConfigSecretName, obj)
	patches := 0
	dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		patches++
		status := obj.DeepCopy()
		status.SetResourceVersion("21")
		if err := dyn.Tracker().Update(instanceGVR, status, ""); err != nil {
			t.Fatal(err)
		}
		return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("status moved"))
	})
	routing := dcv1beta1.AlertRouting{Receivers: []string{"webhook"}}
	typed := fake.NewSimpleClientset(alertConfigSecret("config", routing))
	typed.PrependReactor("get", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		if patches > 0 {
			steal()
		}
		return false, nil, nil
	})
	errs := publishAlertRoutingForInstances(t.Context(), typed, dyn, st, []string{"prod"}, routing)
	if patches != 1 || len(errs) != 1 || !errors.Is(errs[0], ErrClaimLost) {
		t.Fatalf("a Lease lost during revalidation must stop the retry: %d patches, errors %v", patches, errs)
	}
}

func TestAlertPublicationConfirmsAfterInstanceRead(t *testing.T) {
	st, steal := heldState(t, &State{Instance: "prod"})
	dyn := declarationClient(declaredInstance(t, "prod", nil))
	dyn.PrependReactor("get", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		steal()
		return false, nil, nil
	})
	err := publishAlertRouting(t.Context(), fake.NewSimpleClientset(), dyn, st)
	if !errors.Is(err, ErrClaimLost) || countVerb(dyn, "patch") != 0 {
		t.Fatalf("expected Lease loss without a patch, got %v, %d patches", err, countVerb(dyn, "patch"))
	}
}

func TestAlertSecretConfirmsImmediatelyBeforeWrite(t *testing.T) {
	for _, path := range []string{"install-create", "install-update", "upgrade-update"} {
		t.Run(path, func(t *testing.T) {
			st, steal := heldState(t, &State{AlertRouting: AlertRoutingRequest{Webhook: testWebhook}})
			s := alertConfigSecret("original", dcv1beta1.AlertRouting{})
			s.ResourceVersion = "10"
			c := fake.NewSimpleClientset(s)
			if path == "install-create" {
				c = fake.NewSimpleClientset()
			}
			dyn := stackClient(alertConfigSecretName)
			takeOver := func(clienttesting.Action) (bool, runtime.Object, error) {
				steal()
				return false, nil, nil
			}
			var err error
			if path == "upgrade-update" {
				dyn.PrependReactor("list", "alertmanagers", takeOver)
				_, err = applyAlertRoutingUpgrade(t.Context(), c, dyn, st)
			} else {
				c.PrependReactor("get", "secrets", takeOver)
				_, err = settleAlertRouting(t.Context(), c, st)
			}
			if !errors.Is(err, ErrClaimLost) {
				t.Fatalf("got %v, want Lease loss", err)
			}
			for _, a := range c.Actions() {
				if a.GetVerb() != "get" {
					t.Errorf("unexpected %s after takeover", a.GetVerb())
				}
			}
		})
	}
}

func TestAlertPublicationRevalidatesAfterConflict(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"replacement", "instance \"prod\" or its alert routing changed during publication"},
		{"annotation", "instance \"prod\" or its alert routing changed during publication"},
		{"effective route", "Alertmanager routing changed while publishing on instance \"prod\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := heldState(t, &State{Instance: "prod"})
			obj := declaredInstance(t, "prod", nil)
			obj.SetUID("original")
			obj.SetResourceVersion("20")
			dyn := stackClient(alertConfigSecretName, obj)
			routing := dcv1beta1.AlertRouting{Receivers: []string{"webhook"}}
			typed := fake.NewSimpleClientset(alertConfigSecret("config", routing))
			dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				next := obj.DeepCopy()
				next.SetResourceVersion("21")
				switch tc.name {
				case "replacement":
					next.SetUID("replacement")
				case "annotation":
					next.SetAnnotations(map[string]string{dcv1beta1.AnnotationAlertRouting: ""})
				case "effective route":
					if err := typed.CoreV1().Secrets(monitoringNamespace).Delete(t.Context(), alertConfigSecretName, metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				if err := dyn.Tracker().Update(instanceGVR, next, ""); err != nil {
					t.Fatal(err)
				}
				return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("moved"))
			})
			err := patchAlertRouting(t.Context(), typed, dyn, st, "prod", routing)
			if err == nil || err.Error() != tc.want || countVerb(dyn, "patch") != 1 {
				t.Fatalf("got %v and %d patches, want %q after one patch", err, countVerb(dyn, "patch"), tc.want)
			}
		})
	}
}
