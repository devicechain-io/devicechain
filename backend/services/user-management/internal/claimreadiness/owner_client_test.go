// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

func TestIdentifyRejectsContainerReplacementDuringRPC(t *testing.T) {
	const area = cj.DeviceManagement
	catalogue := testCatalogue("v2.0.0")
	p := releasePod(catalogue, "dm", area)
	p.Metadata.Namespace, p.Spec.ServiceAccountName = "ns", "dm-sa"
	status := &p.Status.ContainerStatuses[0]
	status.ContainerID, status.State.Running.StartedAt = "containerd://first", time.Now().UTC().Add(-time.Minute)
	first, err := json.Marshal(p)
	require.NoError(t, err)
	status.ContainerID = "containerd://second"
	second, err := json.Marshal(p)
	require.NoError(t, err)
	var replaced atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/ns/pods/dm":
			if replaced.Load() {
				_, _ = w.Write(second)
			} else {
				_, _ = w.Write(first)
			}
		case "/api/v1/namespaces/ns/serviceaccounts/dm-sa":
			_, _ = w.Write([]byte(`{"metadata":{"namespace":"ns","name":"dm-sa","uid":"account-uid"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	issuerPub, issuerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	ownerPub, ownerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	replaceOnAnswer := false
	c := &OwnerClient{
		sign: (testOwnerIssuer{key: issuerKey}).Sign,
		keys: func(context.Context) cj.CollectorKeys {
			return cj.CollectorKeys{Live: func(string) (ed25519.PublicKey, error) { return issuerPub, nil }}
		},
		open: func() (ownerReviewer, error) {
			return ownerReviewer{client: server.Client(), base: server.URL, namespace: "ns", instance: "acme",
				accounts: map[string]string{area: "dm-sa"}, catalogue: catalogue}, nil
		},
		call: func(ctx context.Context, ip string, boot cj.OwnerBoot, _ cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
			deadline, bounded := ctx.Deadline()
			require.True(t, bounded)
			require.LessOrEqual(t, time.Until(deadline), ownerRequestTimeout)
			require.Equal(t, "identify", action)
			require.Equal(t, p.Status.PodIP, ip)
			require.Equal(t, "account-uid", boot.AccountUID)
			require.Empty(t, boot.KeyID)
			boot.KeyID = cj.ActivationKeyID(ownerPub)
			now := time.Now()
			claim, err := cj.EndorseOwner(boot, ownerPub, now, now.Add(time.Minute))
			require.NoError(t, err)
			endorsement, err := cj.SignActivationEvidence(cj.PurposeKeyEndorsement, issuerKey, claim)
			require.NoError(t, err)
			data, err := json.Marshal(struct {
				Request     [32]byte
				Endorsement []byte
				Protocol    int32
			}{sha256.Sum256(request), endorsement, cj.WriterProtocol})
			require.NoError(t, err)
			replaced.Store(replaceOnAnswer)
			answer, err := cj.SignActivationEvidence(cj.PurposeIdentified, ownerKey, data)
			return answer, boot, err
		},
	}
	w := Writer{Name: p.Metadata.Name, UID: p.Metadata.UID, IP: p.Status.PodIP, ContainerID: "containerd://first", ExpectedArea: true, Trusted: true}
	proof, err := c.Identify(t.Context(), area, w)
	require.NoError(t, err)
	require.Equal(t, cj.ActivationKeyID(ownerPub), proof.Boot.KeyID)

	replaceOnAnswer = true
	_, err = c.Identify(t.Context(), area, w)
	require.ErrorIs(t, err, cj.ErrOwnerProof, "the answer came from the previous container")
}
