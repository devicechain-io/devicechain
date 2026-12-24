// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func otaRequest(t *testing.T, ctx context.Context, api *Api, device, artifact string) OTAAssignmentRequest {
	t.Helper()
	identity, profiles, err := api.OTAAssignmentEligibility(ctx, artifact)
	require.NoError(t, err)
	require.Equal(t, []string{"gateway"}, profiles)
	return OTAAssignmentRequest{
		OTAReceiptKey: OTAReceiptKey{SourceInstance: api.RDB.Microservice.InstanceId, OperationID: 10, LineID: 20},
		DeviceToken:   device, DeviceIncarnation: 1, OTAArtifactIdentity: identity,
	}
}

func concurrentOTAAssignments(ctx context.Context, req OTAAssignmentRequest, a, b *Api) ([]OTAAssignmentDecision, []error) {
	const replicas = 4
	var wg sync.WaitGroup
	start := make(chan struct{})
	decisions := make([]OTAAssignmentDecision, replicas)
	errs := make([]error, replicas)
	for i := range replicas {
		wg.Go(func() {
			<-start
			decisions[i], errs[i] = []*Api{a, b}[i%2].AssignWithOTAReceipt(ctx, req)
		})
	}
	close(start)
	wg.Wait()
	return decisions, errs
}

// Keep the first result only as the judge's expected commitment. The simulated caller retries
// with its original request, after a different actor has finished the attempt.
func judgeLostOTAReply(t *testing.T, ctx context.Context, req OTAAssignmentRequest, a, b *Api) OTAAssignmentDecision {
	t.Helper()
	first, err := a.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, first.AssignmentToken)
	require.NotEmpty(t, first.AttemptToken)
	terminal, err := b.CancelUpdate(ctx, first.AssignmentToken)
	require.NoError(t, err)
	require.Equal(t, string(ota.StateCancelled), terminal.Attempt.State)

	replies, errs := concurrentOTAAssignments(ctx, req, a, b)
	var assignments []UpdateAssignment
	require.NoError(t, b.RDB.DB(ctx).Find(&assignments).Error)
	require.Len(t, assignments, 1, "replaying a lost reply after termination created another assignment")
	for i, reply := range replies {
		require.NoError(t, errs[i])
		require.Equal(t, first, reply, "the receipt decision changed after the reply was lost")
	}
	status, err := b.ReadOTAAttemptStatus(ctx, req.OTAReceiptKey, first.AssignmentToken, first.AttemptToken)
	require.NoError(t, err)
	require.Equal(t, &ota.FleetAttemptStatus{
		State: ota.StateCancelled, Version: terminal.Attempt.Version, FailureCode: terminal.Attempt.FailureCode,
	}, status)
	return first
}

func TestOTAReceiptReplaysLostReplyAfterTerminalAttempt(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	ctx := tenantCtx("acme")
	req := otaRequest(t, ctx, e.api, "dev-1", "fw-1")
	first := judgeLostOTAReply(t, ctx, req, e.api, e.api)

	conflicting := req
	conflicting.DeviceIncarnation++
	_, err := e.api.AssignWithOTAReceipt(ctx, conflicting)
	require.ErrorIs(t, err, ErrOTAReceiptConflict)

	next := req
	next.LineID++
	second, err := e.api.AssignWithOTAReceipt(ctx, next)
	require.NoError(t, err)
	require.NotEmpty(t, second.AssignmentToken)
	require.NotEqual(t, first, second)

	// Same artifact and device, and a live assignment owned by a different receipt.
	blocked := next
	blocked.LineID++
	refusal, err := e.api.AssignWithOTAReceipt(ctx, blocked)
	require.NoError(t, err)
	require.Equal(t, CodeUpdateInProgress, refusal.RefusalCode)
	require.Empty(t, refusal.AssignmentToken)
	_, err = e.api.CancelUpdate(ctx, second.AssignmentToken)
	require.NoError(t, err)
	replay, err := e.api.AssignWithOTAReceipt(ctx, blocked)
	require.NoError(t, err)
	require.Equal(t, refusal, replay)

	_, err = e.api.RetireArtifact(ctx, req.ArtifactToken)
	require.NoError(t, err)
	replay, err = e.api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	status, err := e.api.ReadOTAAttemptStatus(ctx, req.OTAReceiptKey, first.AssignmentToken, first.AttemptToken)
	require.NoError(t, err)
	require.NotNil(t, status)
	require.Equal(t, ota.StateCancelled, status.State)
	status, err = e.api.ReadOTAAttemptStatus(ctx, req.OTAReceiptKey, first.AssignmentToken, second.AttemptToken)
	require.NoError(t, err)
	require.Nil(t, status)
	status, err = e.api.ReadOTAAttemptStatus(tenantCtx("globex"), req.OTAReceiptKey, first.AssignmentToken, first.AttemptToken)
	require.NoError(t, err)
	require.Nil(t, status)
	require.NoError(t, e.api.RDB.Database.Create(&rdb.PurgedTenant{
		Token: "acme", Epoch: e.clock, PlantedAt: e.clock, CompletedAt: &e.clock,
	}).Error)
	_, err = e.api.ReadOTAReceipt(ctx, req)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
}

func TestOTAReceiptPersistsRetiredArtifactRefusal(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	ctx := tenantCtx("acme")
	req := otaRequest(t, ctx, e.api, "dev-1", "fw-1")
	_, err := e.api.RetireArtifact(ctx, req.ArtifactToken)
	require.NoError(t, err)
	_, _, err = e.api.OTAAssignmentEligibility(ctx, req.ArtifactToken)
	requireRefusal(t, err, CodeArtifactNotAvailable)
	first, err := e.api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, CodeArtifactNotAvailable, first.RefusalCode)
	require.Empty(t, first.AssignmentToken)

	e.api.Devices = nil
	again, err := e.api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first, again)
	var assignments []UpdateAssignment
	require.NoError(t, e.api.RDB.DB(ctx).Find(&assignments).Error)
	require.Empty(t, assignments)
}

func TestOTAReceiptHoldsForApprovedTrustAndRefusesReplacement(t *testing.T) {
	e := newUpdateEnv(t)
	content := []byte("firmware")
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", content)
	ctx := tenantCtx("acme")
	sign := func(token string) *ArtifactSigner {
		kp := newEd25519(t)
		signer, err := e.api.RegisterSigner(ctx, token, kp.pem)
		require.NoError(t, err)
		_, err = e.api.AddSignature(ctx, "fw-1", signer.Token, b64(kp.sign(rawDigest(content))))
		require.NoError(t, err)
		return signer
	}
	signer := sign("first")
	req := otaRequest(t, ctx, e.api, "dev-1", "fw-1")
	require.Equal(t, TrustSigned, req.MinimumTrust)
	_, err := e.api.RevokeSigner(ctx, signer.Token)
	require.NoError(t, err)
	_, err = e.api.AssignWithOTAReceipt(ctx, req)
	require.ErrorIs(t, err, ErrOTASignedArtifactRequired)
	replacement := sign("second")
	_, err = e.api.AssignWithOTAReceipt(ctx, req)
	require.ErrorIs(t, err, ErrOTASignedArtifactRequired)
	req = otaRequest(t, ctx, e.api, "dev-1", "fw-1")
	req.LineID++
	decision, err := e.api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	view, err := e.api.AssignmentByToken(ctx, decision.AssignmentToken)
	require.NoError(t, err)
	require.NotNil(t, view)
	require.NotNil(t, view.Pin)
	require.Equal(t, replacement.Token, view.Pin.Signer.Token)

	e.devices.incarnations = map[string]uint64{"acme/dev-1": 2}
	replay, err := e.api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, decision, replay)
	req.LineID++
	refusal, err := e.api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, CodeDeviceReplaced, refusal.RefusalCode)
}
