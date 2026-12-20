// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/stretchr/testify/require"
)

func TestRolloutFenceCommandsRegistered(t *testing.T) {
	for _, name := range []string{"status", "raise", "abort"} {
		command, args, err := rootCmd.Find([]string{"rollout-fence", name})
		if err != nil || len(args) != 0 || command.CommandPath() != "dcctl rollout-fence "+name {
			t.Fatalf("rollout-fence %s is unavailable: args=%v err=%v", name, args, err)
		}
	}
}

func TestRolloutFenceStatusJSON(t *testing.T) {
	next, protocol := int64(3), int64(2)
	heartbeat := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	cmd := newRolloutFenceCommand(func(_ context.Context, instance, kubeContext string) (bootstrap.RolloutFenceReport, error) {
		require.Equal(t, "lab", instance)
		require.Equal(t, "prod", kubeContext)
		return bootstrap.RolloutFenceReport{Instance: instance, Activated: true, Areas: []bootstrap.RolloutFenceArea{{
			Area: "event-management", Floor: 2, NextLevel: &next,
			Processes: []bootstrap.RolloutFenceProcess{{
				Pod: "event-old", PodUID: "old-uid", ReplicaSet: "old", Container: "event-management",
				Incarnation: "containerd://abc", State: "running", ImageDigest: "old-digest",
				AdvertisedDigest: "old-digest", ProtocolLevel: &protocol, LastHeartbeat: &heartbeat,
			}},
			Blockers: []bootstrap.RolloutFenceBlocker{{
				Pod: "event-old", PodUID: "old-uid", ReplicaSet: "old", Incarnation: "containerd://abc",
				Reason: rolloutfence.StaleAdvertisement, Message: rolloutfence.StaleAdvertisement.Message(),
			}},
		}}}, nil
	}, nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"status", "--instance", "lab", "--kube-context", "prod", "--output", "json"})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.JSONEq(t, `{
		"instance":"lab","activated":true,"areas":[{
			"area":"event-management","floor":2,"nextLevel":3,
			"processes":[{
				"pod":"event-old","podUid":"old-uid","replicaSet":"old","container":"event-management",
				"incarnation":"containerd://abc","state":"running","imageDigest":"old-digest",
				"advertisedDigest":"old-digest","protocolLevel":2,"lastHeartbeat":"2026-12-05T00:00:00Z","drainRecorded":false
			}],
			"blockers":[{"pod":"event-old","podUid":"old-uid","replicaSet":"old","incarnation":"containerd://abc","reason":"STALE_ADVERTISEMENT","message":"stale advertisement"}]
		}]
	}`, out.String())
}

func TestRolloutFenceRaiseWritersBusy(t *testing.T) {
	cmd := newRolloutFenceCommand(nil, func(_ context.Context, instance, kubeContext, area string, level int64) (bootstrap.RolloutFenceRaiseResult, error) {
		require.Equal(t, "lab", instance)
		require.Empty(t, kubeContext)
		require.Equal(t, "event-management", area)
		require.EqualValues(t, 3, level)
		return bootstrap.RolloutFenceRaiseResult{
			Instance: instance, Area: area, Level: level, Outcome: "writers_busy", Blockers: []bootstrap.RolloutFenceBlocker{},
		}, fmt.Errorf("locked: %w", rolloutfence.ErrWritersBusy)
	})
	var out, stderr bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"raise", "--instance", "lab", "--area", "event-management", "--level", "3", "--output", "json"})
	err := cmd.ExecuteContext(t.Context())
	require.ErrorIs(t, err, rolloutfence.ErrWritersBusy)
	require.Equal(t, 4, exitCode(err))
	require.Empty(t, stderr.String())
	require.JSONEq(t, `{"instance":"lab","area":"event-management","level":3,"outcome":"writers_busy","blockers":[],"reason":"WRITERS_BUSY","message":"instance \"lab\" area \"event-management\": rollout fence: writers busy, retry the raise after active write transactions finish"}`, out.String())
}

func TestRolloutFenceRaisePrintsBlockingProcess(t *testing.T) {
	cmd := newRolloutFenceCommand(nil, func(_ context.Context, instance, _, area string, level int64) (bootstrap.RolloutFenceRaiseResult, error) {
		return bootstrap.RolloutFenceRaiseResult{
			Instance: instance, Area: area, Level: level, Outcome: "blocked",
			Blockers: []bootstrap.RolloutFenceBlocker{{
				Pod: "event-old", PodUID: "old-uid", ReplicaSet: "old", Incarnation: "containerd://abc",
				Reason: rolloutfence.MissingAdvertisement,
			}},
		}, rolloutfence.ErrBlocked
	})
	var out, stderr bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"raise", "--instance", "lab", "--area", "event-management", "--level", "3"})
	err := cmd.ExecuteContext(t.Context())
	require.ErrorIs(t, err, rolloutfence.ErrBlocked)
	require.Equal(t, 3, exitCode(err))
	require.Empty(t, out.String())
	require.Contains(t, stderr.String(), "pod=\"event-old\" uid=old-uid replicaSet=\"old\" incarnation=\"containerd://abc\"")
	require.Contains(t, stderr.String(), "missing advertisement")
}

func TestRolloutFenceRaiseIsHiddenPreview(t *testing.T) {
	for _, name := range []string{"raise", "abort"} {
		command, _, err := rootCmd.Find([]string{"rollout-fence", name})
		require.NoError(t, err)
		require.True(t, command.Hidden)
		require.Contains(t, command.Short, "Preview")
	}
}

func TestRolloutFenceReportsPendingAndMissingGuards(t *testing.T) {
	cmd := newRolloutFenceCommand(nil, func(context.Context, string, string, string, int64) (bootstrap.RolloutFenceRaiseResult, error) {
		return bootstrap.RolloutFenceRaiseResult{}, fmt.Errorf("%w for epoch 31", rolloutfence.ErrGuardsNotAcknowledged)
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"raise", "--instance", "lab", "--area", "event-management", "--level", "4", "-o", "json"})
	err := cmd.ExecuteContext(t.Context())
	require.ErrorIs(t, err, rolloutfence.ErrGuardsNotAcknowledged)
	require.Equal(t, 6, exitCode(err))
	require.JSONEq(t, `{"instance":"lab","area":"event-management","level":4,"outcome":"guards_not_acknowledged","blockers":[],"reason":"GUARDS_NOT_ACKNOWLEDGED","message":"rollout fence: guards not acknowledged for epoch 31"}`, out.String())

	out.Reset()
	level := int64(4)
	require.NoError(t, printFenceStatus(&out, bootstrap.RolloutFenceReport{Instance: "lab", Areas: []bootstrap.RolloutFenceArea{{
		Area: "event-management", Floor: 2, NextLevel: &level,
		Pending: &rolloutfence.PendingRaise{Epoch: 31, Target: 4},
	}}}))
	require.Contains(t, out.String(), "floor 2")
	require.Contains(t, out.String(), "pending epoch 31  target 4")
	require.Contains(t, out.String(), "Not activated: no protocol floor has been raised")

	out.Reset()
	require.NoError(t, printFenceStatus(&out, bootstrap.RolloutFenceReport{Instance: "lab", Activated: true}))
	require.NotContains(t, out.String(), "Not activated")
}

func TestRolloutFenceJSONReportsFailuresBeforeLedger(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		reason string
	}{
		{"status connection", []string{"status", "--instance", "lab"}, 1, "FAILED"},
		{"status missing instance", []string{"status"}, 2, "INVALID_ARGUMENT"},
		{"raise connection", []string{"raise", "--instance", "lab", "--area", "event-management", "--level", "3"}, 1, "FAILED"},
		{"missing required flag", []string{"raise", "--instance", "lab"}, 2, "INVALID_ARGUMENT"},
		{"invalid integer", []string{"raise", "--instance", "lab", "--area", "event-management", "--level", "x"}, 2, "INVALID_ARGUMENT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newRolloutFenceCommand(func(context.Context, string, string) (bootstrap.RolloutFenceReport, error) {
				return bootstrap.RolloutFenceReport{}, fmt.Errorf("connection refused")
			}, func(context.Context, string, string, string, int64) (bootstrap.RolloutFenceRaiseResult, error) {
				return bootstrap.RolloutFenceRaiseResult{}, fmt.Errorf("connection refused")
			})
			var out, stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			cmd.SetArgs(append(tc.args, "-o", "json"))
			require.Equal(t, tc.code, exitCode(cmd.ExecuteContext(t.Context())))
			var result struct{ Reason, Message string }
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			require.Equal(t, tc.reason, result.Reason)
			require.NotEmpty(t, result.Message)
			require.Empty(t, stderr.String())
		})
	}
}

// A raise beside an area Pod of an earlier release is blocked, not failed: the remedy is to finish
// the upgrade, and nothing was created.
func TestRolloutFenceRaiseRefusesBesideAnEarlierReleasesPod(t *testing.T) {
	cmd := newRolloutFenceCommand(nil, func(_ context.Context, instance, _, _ string, _ int64) (bootstrap.RolloutFenceRaiseResult, error) {
		return bootstrap.RolloutFenceRaiseResult{}, &bootstrap.ErrRolloutFenceEarlierPods{Instance: instance, Pods: []string{"automation-old"}}
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"raise", "--instance", "lab", "--area", "event-management", "--level", "3", "--output", "json"})
	err := cmd.ExecuteContext(t.Context())
	require.Equal(t, 3, exitCode(err))
	var got map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	require.Equal(t, "EARLIER_RELEASE_PODS", got["reason"])
	require.Equal(t, "blocked", got["outcome"])
	require.Contains(t, got["message"], "automation-old")
}

// A raise that is blocked or busy AND could not give the instance operation lease back reports
// both: the reshaped outcome keeps its exit code, and the stranded lease is still named.
func TestRolloutFenceRaiseReportsAStrandedLease(t *testing.T) {
	for name, outcome := range map[string]error{"blocked": rolloutfence.ErrBlocked, "writers busy": rolloutfence.ErrWritersBusy} {
		t.Run(name, func(t *testing.T) {
			stranded := &bootstrap.LeaseNotReturnedError{Err: errors.New("leases is forbidden: delete denied")}
			cmd := newRolloutFenceCommand(nil, func(_ context.Context, instance, _, area string, level int64) (bootstrap.RolloutFenceRaiseResult, error) {
				return bootstrap.RolloutFenceRaiseResult{Instance: instance, Area: area, Level: level}, errors.Join(outcome, stranded)
			})
			var out, stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{"raise", "--instance", "lab", "--area", "event-management", "--level", "3", "-o", "json"})
			err := cmd.ExecuteContext(t.Context())
			require.ErrorIs(t, err, outcome)
			require.ErrorAs(t, err, new(*bootstrap.LeaseNotReturnedError))
			require.Contains(t, out.String(), "giving back the instance operation lease")
		})
	}
}
