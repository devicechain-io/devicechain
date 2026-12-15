// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/backup"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestNormalBootstrapRefusesHeldDeclaration(t *testing.T) {
	old := readInstanceDeclaration
	t.Cleanup(func() { readInstanceDeclaration = old })
	readInstanceDeclaration = func(context.Context, string, string) (*dcv1beta1.Instance, error) {
		return &dcv1beta1.Instance{ObjectMeta: metav1.ObjectMeta{
			Name: "held", Annotations: map[string]string{recoveryHoldAnnotation: "held"},
		}}, nil
	}
	state := &State{Instance: "held"}
	require.ErrorContains(t, stepDeclareInstance(t.Context(), state), "held for stream recovery")
	require.False(t, state.DeclarationWritten)

	live := &dcv1beta1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "live"}}
	require.ErrorContains(t, checkRecoveryDeclaration(live, true), "requires a fresh target")
	require.NoError(t, checkRecoveryDeclaration(live, false))
}

func TestHeldBootstrapStopsBeforeWorkloads(t *testing.T) {
	pipeline := NewDefaultPipeline()
	called, held := false, false
	for i := range pipeline.Steps {
		step := &pipeline.Steps[i]
		switch step.ID {
		case installflow.StepBootstrapHelm:
			step.Name = "Infrastructure hold, renamed"
			step.Run = func(ctx context.Context, st *State) error {
				held = true
				return stepHelmInstall(ctx, st)
			}
		default:
			// Any step after the held one (readiness, broker balance, report) is a workload
			// step the hold must never reach; steps before it run normally.
			step.Run = func(context.Context, *State) error {
				if held {
					called = true
				}
				return nil
			}
		}
	}
	require.NoError(t, pipeline.Run(t.Context(), &State{RecoveryHold: true, DryRun: true}))
	require.True(t, held)
	require.False(t, called, "a held bootstrap ran a step after the Helm install")
	pipeline.Steps = append(pipeline.Steps, Step{Name: "control", Run: func(context.Context, *State) error { called = true; return nil }})
	held = false
	require.NoError(t, pipeline.Run(t.Context(), &State{DryRun: true}))
	require.True(t, called, "control: an unheld bootstrap must run past the Helm install")
	require.ErrorContains(t, stepHelmInstall(t.Context(), &State{RecoveryHold: true}), "requires the cluster claim")
}

func TestRecoveryResumeRequiresReceiptAndCheckpointEvidence(t *testing.T) {
	receipt := backup.StreamJournal{Set: "backup", Generation: "broker", Streams: map[string]string{"events": "incarnation"}}
	require.ErrorContains(t, checkRecoveryResume(receipt, "broker", nil), "receipt is incomplete")
	receipt.Complete = true
	require.ErrorContains(t, checkRecoveryResume(receipt, "other", nil), "receipt is incomplete")
	require.ErrorContains(t, checkRecoveryResume(receipt, "broker", nil), "stream evidence missing")
	receipt.Checkpoint = &backup.CheckpointCut{ID: "cut", At: time.Now(), SetDigest: "digest"}
	require.ErrorContains(t, checkRecoveryResume(receipt, "broker", nil), "off-cluster purge evidence missing")
	require.ErrorContains(t, checkRecoveryResume(receipt, "broker", func(backup.CheckpointCut) error { return nil }),
		"recovery remains held pending the slice-4 release proof")
	receipt.Streams["events"] = ""
	require.ErrorContains(t, checkRecoveryResume(receipt, "broker", nil), "receipt is incomplete")
}

func TestRecoveryHoldClosesMQTTAdmission(t *testing.T) {
	state := &State{RecoveryHold: true, KubeContext: "kind-test"}
	require.Empty(t, mqttCapableUsers(state))
	require.NotContains(t, infraVars(state), "nats_mqtt_node_port=31883")
	state.RecoveryHold = false
	require.NotEmpty(t, mqttCapableUsers(state))
	require.Contains(t, infraVars(state), "nats_mqtt_node_port=31883")
}

func TestHeldBootstrapStagesOnlyObjectStorage(t *testing.T) {
	typed := fake.NewSimpleClientset()
	w, _ := recoveryWriters(t)
	st := &State{Instance: "held", InstanceUID: "instance-generation"}
	ns := InstanceNamespace(st.Instance)
	manifest := fmt.Sprintf(`apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  namespace: %s
  name: held-content
---
apiVersion: apps/v1
kind: Deployment
metadata:
  namespace: %s
  name: application
`, ns, ns)
	require.NoError(t, stageRecoveryBlobClaims(t.Context(), w, typed, st, manifest))
	claims, err := typed.CoreV1().PersistentVolumeClaims(ns).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, claims.Items, 1)
	require.Equal(t, helmReleaseNameFor(st.Instance), claims.Items[0].Annotations["meta.helm.sh/release-name"])
	workloads, err := typed.AppsV1().Deployments(ns).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, workloads.Items)
	require.NoError(t, stageRecoveryBlobClaims(t.Context(), w, typed, st, manifest))
	st.InstanceUID = "other-generation"
	require.ErrorContains(t, stageRecoveryBlobClaims(t.Context(), w, typed, st, manifest), "different recovery target")
}
