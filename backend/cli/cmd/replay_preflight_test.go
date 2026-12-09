// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/stretchr/testify/require"
)

func TestReplayPreflightCommandRegisteredAndHidden(t *testing.T) {
	command, args, err := rootCmd.Find([]string{"replay", "preflight"})
	require.NoError(t, err)
	require.Empty(t, args)
	require.Equal(t, "dcctl replay preflight", command.CommandPath())
	require.True(t, command.Parent().Hidden, "replay stays hidden while it is locked off")
}

func replayPreflightResult(ready bool) bootstrap.ReplayPreflightResult {
	asOf := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	r := bootstrap.ReplayPreflightResult{
		ReplayPreflightReport: bootstrap.ReplayPreflightReport{
			Instance: "lab", Required: []string{"device-management", "event-management"},
			Blockers: []bootstrap.ReplayPreflightBlocker{},
			Rollout:  bootstrap.ReplayRolloutPlan{Recreate: []string{"event-management"}, Reason: "first activation"},
		},
		Release: "v1.15.0", ManifestSHA256: "sha256:" + strings.Repeat("d", 64), EvidenceAsOf: &asOf,
		Ready: ready, Activation: bootstrap.ReplayActivationLocked, ActivationDetail: "locked off",
	}
	if !ready {
		r.Blockers = append(r.Blockers, bootstrap.ReplayPreflightBlocker{Probe: "quota", Reason: bootstrap.ReplayProbeUnavailable, Detail: "no probe"})
	}
	return r
}

func runReplayPreflightCommand(t *testing.T, result bootstrap.ReplayPreflightResult, failure error, args ...string) (string, error) {
	t.Helper()
	cmd := newReplayCommand(func(_ context.Context, instance, kubeContext, dir string) (bootstrap.ReplayPreflightResult, error) {
		require.Equal(t, "lab", instance)
		require.Equal(t, "prod", kubeContext)
		require.Equal(t, "assets", dir)
		return result, failure
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"preflight", "--instance", "lab", "--kube-context", "prod", "--manifest-dir", "assets"}, args...))
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestReplayPreflightCommandExitCodes(t *testing.T) {
	out, err := runReplayPreflightCommand(t, replayPreflightResult(true), nil, "-o", "json")
	require.NoError(t, err)
	require.Contains(t, out, `"ready":true`)
	require.Contains(t, out, `"activation":"locked"`)

	out, err = runReplayPreflightCommand(t, replayPreflightResult(false), nil, "-o", "json")
	require.Equal(t, 3, exitCode(err))
	require.Contains(t, out, `"probe":"quota"`)
	require.Contains(t, out, `"reason":"PROBE_UNAVAILABLE"`)

	out, err = runReplayPreflightCommand(t, bootstrap.ReplayPreflightResult{},
		fmt.Errorf("%w: approval missing", bootstrap.ErrReplayManifestRefused), "-o", "json")
	require.Equal(t, 4, exitCode(err))
	require.Contains(t, out, `"reason":"MANIFEST_REFUSED"`)

	_, err = runReplayPreflightCommand(t, bootstrap.ReplayPreflightResult{}, errors.New("port-forward failed"))
	require.Equal(t, 1, exitCode(err))

	_, err = runReplayPreflightCommand(t, bootstrap.ReplayPreflightResult{}, nil, "-o", "yaml")
	require.Equal(t, 2, exitCode(err))

	// Cobra refuses these before RunE runs; they are still invalid arguments.
	_, err = runReplayPreflightCommand(t, bootstrap.ReplayPreflightResult{}, nil, "--bogus=true")
	require.Equal(t, 2, exitCode(err))
	_, err = runReplayPreflightCommand(t, bootstrap.ReplayPreflightResult{}, nil, "extra")
	require.Equal(t, 2, exitCode(err))
}

func TestReplayPreflightCommandRequiresTheManifestDirectory(t *testing.T) {
	cmd := newReplayCommand(func(context.Context, string, string, string) (bootstrap.ReplayPreflightResult, error) {
		t.Fatal("the preflight ran without a manifest directory")
		return bootstrap.ReplayPreflightResult{}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"preflight", "--instance", "lab"})
	require.Equal(t, 2, exitCode(cmd.ExecuteContext(t.Context())))
}

func TestReplayPreflightCommandText(t *testing.T) {
	out, err := runReplayPreflightCommand(t, replayPreflightResult(false), nil)
	require.Equal(t, 3, exitCode(err))
	for _, want := range []string{
		"Replay preflight for lab at release v1.15.0",
		"judged at 2026-12-09T12:00:00Z (database clock)",
		"blocked  probe quota  PROBE_UNAVAILABLE: no probe",
		"Not ready: 1 blockers.",
		"Activation: locked (locked off)",
	} {
		require.Contains(t, out, want)
	}
}
