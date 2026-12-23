// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestDocumentTransitionsAdvanceActuationGeneration(t *testing.T) {
	e := newAgentEnv(t)
	e.publish(t, openPolicyJS)
	ctx := t.Context()
	now := time.Now()
	claims := adminClaims(&now, auth.AmrPasswordOTP())
	original, err := e.store.AgentPolicyHead(ctx, agentTenant)
	require.NoError(t, err)
	off := strings.Replace(openPolicyJS, `"actuation":"enabled"`, `"actuation":"disabled"`, 1)
	_, err = e.m.SaveAgentPolicyDraft(ctx, claims, off)
	require.NoError(t, err)
	stopped, err := e.m.PublishAgentPolicyDraft(ctx, claims)
	require.NoError(t, err)
	require.Equal(t, original.ActuationGeneration+1, stopped.Head.ActuationGeneration, "publishing off")
	restored, err := e.m.RollbackAgentPolicy(ctx, claims, original.PublishedVersion)
	require.NoError(t, err)
	require.Equal(t, stopped.Head.ActuationGeneration+1, restored.Head.ActuationGeneration, "rolling back to on")
	stillOn, err := e.m.RollbackAgentPolicy(ctx, claims, original.PublishedVersion)
	require.NoError(t, err)
	require.Equal(t, restored.Head.ActuationGeneration, stillOn.Head.ActuationGeneration)
}
