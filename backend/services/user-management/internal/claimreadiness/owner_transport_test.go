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
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type ownerCall struct {
	action  string
	request []byte
	boot    cj.OwnerBoot
}

// wiring is the coordinator's transport as main builds it, over a client whose only substitute
// is the network: the cluster API answers from a fixture, and the owner is a process that proves
// its key with a real endorsement and signs its answers with it. A call records what was sent.
type wiring struct {
	owners *Owners
	client *OwnerClient
	census Census
	proof  cj.ActivationProof
	issuer ed25519.PrivateKey
	calls  *[]ownerCall
	// answer replaces what a non-identify call returns.
	answer *[]byte
}

func newWiring(t *testing.T) wiring {
	t.Helper()
	const area = cj.CommandDelivery
	catalogue := testCatalogue("v2.0.0")
	p := releasePod(catalogue, "cd", area)
	p.Metadata.Namespace, p.Spec.ServiceAccountName = "ns", "cd-sa"
	status := &p.Status.ContainerStatuses[0]
	status.ContainerID, status.State.Running.StartedAt = "containerd://first", time.Now().UTC().Add(-time.Minute)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/ns/pods/cd":
			_, _ = w.Write(raw)
		case "/api/v1/namespaces/ns/serviceaccounts/cd-sa":
			_, _ = w.Write([]byte(`{"metadata":{"namespace":"ns","name":"cd-sa","uid":"account-uid"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	reviewer := ownerReviewer{client: server.Client(), base: server.URL, namespace: "ns", instance: "acme",
		accounts: map[string]string{area: "cd-sa"}, catalogue: catalogue}
	_, issuer, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	ownerPub, ownerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	var calls []ownerCall
	var answer []byte
	client := &OwnerClient{
		sign: (testOwnerIssuer{key: issuer}).Sign,
		keys: func(context.Context) cj.CollectorKeys {
			return cj.CollectorKeys{Live: func(string) (ed25519.PublicKey, error) { return issuer.Public().(ed25519.PublicKey), nil }}
		},
		open: func() (ownerReviewer, error) { return reviewer, nil },
		call: func(_ context.Context, _ string, boot cj.OwnerBoot, _ cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
			if action != "identify" {
				calls = append(calls, ownerCall{action, request, boot})
				return answer, boot, nil
			}
			boot.KeyID = cj.ActivationKeyID(ownerPub)
			now := time.Now()
			claim, err := cj.EndorseOwner(boot, ownerPub, now, now.Add(time.Minute))
			require.NoError(t, err)
			endorsement, err := cj.SignActivationEvidence(cj.PurposeKeyEndorsement, issuer, claim)
			require.NoError(t, err)
			data, err := json.Marshal(struct {
				Request     [32]byte
				Endorsement []byte
				Protocol    int32
			}{sha256.Sum256(request), endorsement, cj.WriterProtocol})
			require.NoError(t, err)
			signed, err := cj.SignActivationEvidence(cj.PurposeIdentified, ownerKey, data)
			return signed, boot, err
		},
	}
	owners := NewOwners(client, func(context.Context, string, ...string) Census { return Census{} })
	require.NotNil(t, owners)
	proof := cj.ActivationProof{ActivationBinding: cj.ActivationBinding{TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2,
		Epoch: 4, Revision: 5, RequestID: "req", Target: control.ModeEnforce}, ProofRound: 6, CensusHash: make([]byte, sha256.Size)}
	census := Census{Continuity: []byte("signed continuity"), Floors: cj.ErasureFloors{Device: 7, Command: 9},
		Writers: map[string][]Writer{area: {{Name: "cd", UID: "cd-uid", IP: "10.0.0.1", ContainerID: "containerd://first", ExpectedArea: true, Trusted: true}}}}
	return wiring{owners, client, census, proof, issuer, &calls, &answer}
}

// Each coordinator step reaches the owner on the action its handler serves, with the caller's
// bytes untouched, and the answer comes back untouched for the caller to verify.
func TestOwnersCarryEachStepToItsHandler(t *testing.T) {
	w := newWiring(t)
	target, err := w.owners.Abort.Resolve(t.Context(), w.census, w.proof, cj.CommandDelivery)
	require.NoError(t, err)
	require.Equal(t, cj.CommandDelivery, target.Boot.Area)
	require.NotEmpty(t, target.Endorsement)
	for _, step := range []struct {
		action string
		call   func(context.Context, cj.OwnerBoot, []byte) ([]byte, error)
	}{
		{"floor", w.owners.Abort.Probe}, {"operation", w.owners.Abort.Send}, {"delivery", w.owners.Abort.Deliver},
	} {
		t.Run(step.action, func(t *testing.T) {
			*w.calls, *w.answer = nil, []byte("the owner's signed answer")
			got, err := step.call(t.Context(), target.Boot, []byte("the coordinator's signed request"))
			require.NoError(t, err)
			require.Equal(t, []byte("the owner's signed answer"), got)
			require.Equal(t, []ownerCall{{step.action, []byte("the coordinator's signed request"), target.Boot}}, *w.calls)
		})
	}
}

func TestRegisteredAsksTheCommandOwnerForAnIdleReadback(t *testing.T) {
	w := newWiring(t)
	*w.calls, *w.answer = nil, []byte("not a signed registry answer")
	_, err := w.owners.Registered(t.Context(), w.census, w.proof)
	require.Error(t, err, "an answer the owner did not sign is refused")
	require.Len(t, *w.calls, 1)
	sent := (*w.calls)[0]
	require.Equal(t, "registered", sent.action)
	payload, err := cj.VerifyActivationEvidence(cj.PurposeActivationBinding, sent.request, func(string) (ed25519.PublicKey, error) { return w.issuer.Public().(ed25519.PublicKey), nil })
	require.NoError(t, err, "the request is signed by the registry key")
	var op cj.OwnerOperation
	require.NoError(t, json.Unmarshal(payload, &op))
	require.True(t, op.Valid())
	require.Equal(t, cj.CommandDelivery, op.Owner)
	require.Equal(t, cj.ReceiptWritersIdle, op.Action)
	require.Equal(t, sent.boot, op.Boot, "addressed to the boot that proved its key")
	require.Equal(t, w.census.Continuity, op.Continuity)
	require.EqualValues(t, 9, *op.ErasureEpoch, "the command floor, not the device floor")
	require.Equal(t, w.proof.RequestID, op.RequestID)

	t.Run("no continuity, no call", func(t *testing.T) {
		*w.calls = nil
		census := w.census
		census.Continuity = nil
		_, err := w.owners.Registered(t.Context(), census, w.proof)
		require.ErrorIs(t, err, cj.ErrOwnerProof)
		require.Empty(t, *w.calls)
	})
}

// The transport carries every owner step, and asks no owner for a receipt while the census
// has no pinned route manifest.
func TestOwnersCollectNothingWithoutAPinnedManifest(t *testing.T) {
	w := newWiring(t)
	require.NotNil(t, w.owners.Capabilities)
	require.NotNil(t, w.owners.Abort)
	require.NotNil(t, w.owners.Registered)
	require.Nil(t, w.census.RoutePin)
	_, err := w.owners.Collect(t.Context(), w.census, w.proof, Requirement{cj.CommandDelivery, cj.ReceiptAck, cj.StoreSubject}, nil)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	require.Empty(t, *w.calls)
}

// A pod that has just gone away fails the attempt that named it, and nothing is remembered: the
// next attempt takes a fresh census, which no longer lists it, and reaches the next pod.
func TestResolveKeepsNothingAboutAPodThatWentAway(t *testing.T) {
	w := newWiring(t)
	live := w.census.Writers[cj.CommandDelivery][0]
	gone := Writer{Name: "gone", UID: "gone-uid", IP: "10.0.0.9", ContainerID: "containerd://old", ExpectedArea: true, Trusted: true}
	stale := w.census
	stale.Writers = map[string][]Writer{cj.CommandDelivery: {gone, live}}
	_, err := w.owners.Abort.Resolve(t.Context(), stale, w.proof, cj.CommandDelivery)
	require.Error(t, err, "the first pod is not there")
	_, err = w.owners.Abort.Resolve(t.Context(), stale, w.proof, cj.CommandDelivery)
	require.Error(t, err, "the same census keeps naming it, so it keeps failing")
	target, err := w.owners.Abort.Resolve(t.Context(), w.census, w.proof, cj.CommandDelivery)
	require.NoError(t, err, "a fresh census without it")
	require.Equal(t, live.Name, target.Boot.PodName)
}
