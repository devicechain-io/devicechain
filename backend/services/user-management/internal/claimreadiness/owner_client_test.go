// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type ownerRoundTrip func(*http.Request) (*http.Response, error)

func (f ownerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCollectHandoffReceiptSlot(t *testing.T) {
	for _, scenario := range []string{"valid", "retry", "no-manifest", "replayed", "substituted", "expired", "stale-boot", "changed-inventory",
		"stalled", "other-peer", "container-changed", "address-changed"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { testCollectHandoff(t, scenario) })
		})
	}
}

func testCollectHandoff(t *testing.T, scenario string) {
	t.Helper()
	const area = cj.CommandDelivery
	now := time.Now().UTC().Truncate(time.Microsecond)
	census, manifest, _, slot := routeCensusFixture(t)
	catalogue := testCatalogue("v2.0.0")
	p := releasePod(catalogue, "cd", area)
	p.Metadata.Namespace, p.Spec.ServiceAccountName = "ns", "cd-sa"
	p.Status.ContainerStatuses[0].ContainerID = "cd-container"
	p.Status.ContainerStatuses[0].State.Running.StartedAt = now.Add(-time.Minute)
	podJSON, err := json.Marshal(p)
	require.NoError(t, err)
	w := Writer{Name: p.Metadata.Name, UID: p.Metadata.UID, IP: p.Status.PodIP, ContainerID: "cd-container", ExpectedArea: true, Trusted: true}
	switch scenario { // the census read the pod before it was replaced
	case "container-changed":
		w.ContainerID = "previous"
	case "address-changed":
		w.IP = "10.9.9.9"
	}
	census.Writers[area] = []Writer{w}
	census.RoutePin = &manifest.RoutePin
	census.Routes, err = census.BindRoutes(manifest)
	require.NoError(t, err)
	slot.CensusHash, err = census.Routes.CensusHash()
	require.NoError(t, err)
	issuer, issuerKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	owner, ownerKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	other, otherKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	bootID := cj.ActivationKeyID(owner)
	// The registry can still contain a predecessor of the live boot.
	census.Boots = []cj.ShadowBoot{{BootID: cj.ActivationKeyID(other), PodUID: w.UID, PodName: w.Name}, {BootID: bootID, PodUID: w.UID, PodName: w.Name}}
	lifetime := time.Second
	if scenario == "stalled" {
		lifetime = 2 * cj.OwnerRPCTimeout
	}
	s := cj.RouteContinuity{Placement: cj.Continuity{ActivationProof: slot.ActivationProof, Instance: manifest.Instance,
		FirstEpoch: 1, FromGeneration: 1, Generation: 2, VPartition: manifest.VPartition,
		IssuedAt: now, Deadline: now.Add(lifetime), Floors: &manifest.Floors}, Routes: census.Routes}
	payload, err := s.Encode(manifest.RoutePin)
	require.NoError(t, err)
	census.RouteContinuity, err = cj.SignActivationEvidence(cj.PurposeContinuity, issuerKey, payload)
	require.NoError(t, err)
	keys := cj.CollectorKeys{Live: func(string) (ed25519.PublicKey, error) { return issuer, nil }}
	var calls int
	var firstRequest, priorAnswer []byte
	c := &OwnerClient{
		sign: (testOwnerIssuer{key: issuerKey}).Sign,
		keys: func(context.Context) cj.CollectorKeys { return keys },
		open: func() (ownerReviewer, error) {
			kube := &http.Client{Transport: ownerRoundTrip(func(r *http.Request) (*http.Response, error) {
				body := podJSON
				if r.URL.Path == "/api/v1/namespaces/ns/serviceaccounts/cd-sa" {
					body = []byte(`{"metadata":{"namespace":"ns","name":"cd-sa","uid":"account-uid"}}`)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
			})}
			return ownerReviewer{client: kube, base: "https://kube", namespace: "ns", instance: manifest.Instance,
				accounts: map[string]string{area: "cd-sa"}, catalogue: catalogue}, nil
		},
		inventory: func(context.Context) (map[string][]Writer, error) {
			if scenario == "changed-inventory" {
				return nil, nil
			}
			return census.Writers, nil
		},
		call: func(ctx context.Context, ip string, boot cj.OwnerBoot, _ cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
			calls++
			require.Equal(t, "route-operation", action)
			require.Equal(t, w.IP, ip)
			require.Equal(t, bootID, boot.KeyID)
			q, _, err := cj.VerifyRouteOperation(request, boot, keys.Live, manifest.RoutePin, census.Routes.ManifestHash, time.Now())
			require.NoError(t, err)
			require.Equal(t, bootID, q.Operation.Subject)
			if calls == 1 {
				firstRequest = request
			} else {
				require.NotEqual(t, firstRequest, request, "a new attempt must sign a fresh nonce")
			}
			if scenario == "retry" && calls == 1 {
				return nil, boot, cj.ErrStoreUnavailable
			}
			if scenario == "stalled" && calls == 1 {
				<-ctx.Done()
				return nil, boot, ctx.Err()
			}
			if scenario == "replayed" && calls > 1 {
				return priorAnswer, boot, nil
			}
			signer, pub, endorsedBoot := ownerKey, owner, boot
			if scenario == "stale-boot" {
				signer, pub, endorsedBoot.KeyID = otherKey, other, cj.ActivationKeyID(other)
			}
			claim, err := cj.EndorseOwner(endorsedBoot, pub, now, now.Add(time.Minute))
			require.NoError(t, err)
			endorsement, err := cj.SignActivationEvidence(cj.PurposeKeyEndorsement, issuerKey, claim)
			require.NoError(t, err)
			if scenario == "substituted" {
				q.Operation.Action, q.Operation.Subject = cj.ReceiptWritersIdle, cj.StoreSubject
				payload, err := q.Encode(manifest.RoutePin, keys.Live, now)
				require.NoError(t, err)
				request, err = cj.SignActivationEvidence(cj.PurposeActivationBinding, issuerKey, payload)
				require.NoError(t, err)
			}
			sum := sha256.Sum256(request)
			data, err := json.Marshal(cj.OwnerReceipt{Operation: sum[:], Endorsement: endorsement, ObservedAt: now})
			require.NoError(t, err)
			priorAnswer, err = cj.SignActivationEvidence(cj.PurposeOwnerOperation, signer, data)
			if scenario == "expired" {
				time.Sleep(time.Until(s.Placement.Deadline))
			}
			if scenario == "other-peer" {
				boot.KeyID = cj.ActivationKeyID(other)
			}
			return priorAnswer, boot, err
		},
	}
	need := Requirement{area, cj.ReceiptHandoffsClear, bootID}
	if scenario == "no-manifest" {
		census.RoutePin = nil
	}
	if scenario == "replayed" {
		_, err := c.Collect(t.Context(), census, slot.ActivationProof, need, nil)
		require.NoError(t, err, "first attempt supplies a real signed reply")
	}
	got, err := c.Collect(t.Context(), census, slot.ActivationProof, need, nil)
	if scenario == "valid" || scenario == "retry" || scenario == "stalled" {
		require.NoError(t, err)
		require.Equal(t, need, Requirement{got.Owner, got.Kind, got.Subject})
		require.Equal(t, slot.CensusHash, got.CensusHash)
		require.Equal(t, &s.Placement.Deadline, got.ValidUntil)
		return
	}
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	require.Empty(t, got, "refused evidence must leave the receipt slot empty")
	switch scenario {
	case "no-manifest", "container-changed", "address-changed":
		require.Zero(t, calls)
	}
}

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

	t.Run("renew against the identified boot", func(t *testing.T) {
		call := c.call
		defer func() { c.call = call }()
		statement, renewed := []byte("released continuity"), 0
		c.call = func(ctx context.Context, ip string, boot cj.OwnerBoot, keys cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
			if action != "renew" {
				return call(ctx, ip, boot, keys, action, request)
			}
			require.Equal(t, proof.Boot, boot)
			require.Equal(t, w.IP, ip)
			data, err := cj.VerifyActivationEvidence(cj.PurposeRenew, request, keys.Live)
			require.NoError(t, err)
			var challenge cj.OwnerChallengeRequest
			require.NoError(t, json.Unmarshal(data, &challenge))
			require.Equal(t, boot, challenge.Boot)
			require.Equal(t, statement, challenge.Continuity)
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			require.True(t, challenge.Deadline.Equal(deadline))
			renewed++
			return []byte("verified"), boot, nil
		}
		pass := c.OpenPass(t.Context(), map[string][]Writer{area: {w}}, 1)
		pass.Send(statement)
		require.NoError(t, pass.Close())
		require.Equal(t, 1, renewed)
	})

	replaceOnAnswer = true
	_, err = c.Identify(t.Context(), area, w)
	require.ErrorIs(t, err, cj.ErrOwnerProof, "the answer came from the previous container")
}
