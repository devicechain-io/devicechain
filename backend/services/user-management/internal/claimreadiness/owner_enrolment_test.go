// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// testOwnerIssuer is the key registry: active, sign and lookup are its three faults.
type testOwnerIssuer struct {
	key                  ed25519.PrivateKey
	active, sign, lookup error
}

func (i testOwnerIssuer) Active(context.Context) error { return i.active }

func (i testOwnerIssuer) Sign(_ context.Context, purpose cj.ActivationPurpose, payload []byte) ([]byte, error) {
	if i.sign != nil {
		return nil, i.sign
	}
	return cj.SignActivationEvidence(purpose, i.key, payload)
}

func (i testOwnerIssuer) PublicKey(context.Context, string) (ed25519.PublicKey, error) {
	return i.key.Public().(ed25519.PublicKey), i.lookup
}

func TestOwnerReview(t *testing.T) {
	const area = cj.DeviceManagement
	c := testCatalogue("v2.0.0")
	cluster, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	hello := cj.OwnerHello{Area: area, PodName: "dm", PodUID: "dm-uid", PublicKey: pub}
	for _, name := range []string{"eligible", "another pod", "review pod", "token pod", "other account", "account uid", "wrong audience", "extra audience", "unauthenticated", "namespace", "replacement", "service account", "workload", "image", "start missing", "terminating", "untrusted catalogue"} {
		t.Run(name, func(t *testing.T) {
			p := releasePod(c, "dm", area)
			p.Metadata.Namespace = "ns"
			p.Spec.ServiceAccountName = "dm-sa"
			status := &p.Status.ContainerStatuses[0]
			status.ContainerID = "containerd://boot"
			status.State.Running.StartedAt = now.Add(-time.Minute)
			var review reviewResponse
			s := &review.Status
			s.Authenticated = true
			s.Audiences = []string{cj.OwnerAudience}
			s.User.Username = "system:serviceaccount:ns:dm-sa"
			s.User.UID = "sa-uid"
			uid := "dm-uid"
			aud := []string{cj.OwnerAudience}
			switch name {
			case "another pod":
				uid = "different-uid"
			case "other account":
				s.User.Username = "system:serviceaccount:ns:cd-sa"
			case "account uid":
				s.User.UID = "other"
			case "wrong audience":
				s.Audiences = []string{"kubernetes"}
			case "extra audience":
				aud = append(aud, "second")
			case "unauthenticated":
				s.Authenticated = false
			case "namespace":
				p.Metadata.Namespace = "other"
			case "replacement":
				p.Metadata.UID = "new-uid"
			case "service account":
				p.Spec.ServiceAccountName = "other"
			case "workload":
				p.Metadata.Labels["devicechain.io/functional-area"] = cj.CommandDelivery
			case "image":
				status.ImageID = runtimeID(c, cj.CommandDelivery, 0)
			case "start missing":
				status.State.Running.StartedAt = time.Time{}
			case "terminating":
				x := "now"
				p.Metadata.DeletionTimestamp = &x
			}
			s.User.Extra = map[string][]string{"authentication.kubernetes.io/pod-name": {"dm"}, "authentication.kubernetes.io/pod-uid": {uid}}
			if name == "review pod" {
				s.User.Extra["authentication.kubernetes.io/pod-uid"] = []string{"wrong"}
			}
			if name == "token pod" {
				uid = "different-uid"
			}
			claims := jwt.MapClaims{"iss": "cluster", "aud": aud, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "sub": "system:serviceaccount:ns:dm-sa",
				"kubernetes.io": map[string]any{"namespace": "ns", "serviceaccount": map[string]string{"name": "dm-sa", "uid": "sa-uid"}, "pod": map[string]string{"name": "dm", "uid": uid}}}
			token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(cluster)
			require.NoError(t, err)
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer reviewer" {
					w.WriteHeader(403)
					return
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /apis/authentication.k8s.io/v1/tokenreviews":
					var req struct {
						Kind string
						Spec struct {
							Token     string
							Audiences []string
						}
					}
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Kind != "TokenReview" || req.Spec.Token != token || len(req.Spec.Audiences) != 1 || req.Spec.Audiences[0] != cj.OwnerAudience {
						w.WriteHeader(400)
						return
					}
					w.WriteHeader(201)
					_ = json.NewEncoder(w).Encode(review)
				case "GET /api/v1/namespaces/ns/pods/dm":
					_ = json.NewEncoder(w).Encode(p)
				default:
					w.WriteHeader(404)
				}
			}))
			defer api.Close()
			reviewer := ownerReviewer{api.Client(), api.URL, "ns", "reviewer", "acme", map[string]string{area: "dm-sa"}, c}
			if name == "untrusted catalogue" {
				reviewer.catalogue = nil
			}
			boot, expires, err := reviewer.review(t.Context(), token, hello)
			if name != "eligible" {
				require.ErrorIs(t, err, errReview)
				return
			}
			require.NoError(t, err)
			require.Equal(t, now.Add(time.Minute), expires)
			require.Equal(t, "acme", boot.Instance)
			require.Equal(t, status.State.Running.StartedAt, boot.StartedAt)
			require.Equal(t, cj.ActivationKeyID(pub), boot.KeyID)
		})
	}
}

func TestOwnerPodNameStaysOnePathSegment(t *testing.T) {
	for name, want := range map[string]bool{
		"device-management-6d4-x7k2p": true, "a": true, "a.b": true,
		"": false, ".": false, "a/b": false, "a%2fb": false, "a?x": false, "a#x": false, "a\n": false, "A": false, "a.": false,
	} {
		require.Equal(t, want, podName.MatchString(name), "%q", name)
	}
}

func TestOwnerEnrolment(t *testing.T) {
	issuer, issuerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hello := cj.OwnerHello{Area: cj.CommandDelivery, PodName: "cd", PodUID: "uid", PublicKey: pub}
	now := time.Now().UTC()
	boot := cj.OwnerBoot{Instance: "acme", Namespace: "ns", ServiceAccount: "cd-sa", AccountUID: "sa", PodName: "cd", PodUID: "uid", Area: cj.CommandDelivery, Release: "v2", ImageDigest: testDigest("cd"), ContainerID: "boot", StartedAt: now.Add(-time.Hour), KeyID: cj.ActivationKeyID(pub)}
	expiry := now.Add(45 * time.Second)
	lookup := func(string) (ed25519.PublicKey, error) { return issuer, nil }
	fault := errors.New("database down")
	for name, want := range map[string]struct{ challenge, endorse int }{
		"eligible": {200, 200}, "old container start": {200, 403}, "workload gone": {200, 403}, "projection ended": {200, 403},
		"missing proof": {200, 403}, "another key's proof": {200, 403}, "another purpose": {200, 403},
		"different token": {200, 403}, "unknown nonce": {200, 403}, "expired challenge": {200, 403},
		"no key yet": {503, 0}, "registry fault": {500, 0}, "no key to sign": {200, 503}, "signing fault": {200, 500}, "lookup fault": {200, 500},
	} {
		t.Run(name, func(t *testing.T) {
			live, until, reviews := boot, expiry, 0
			var gone error
			registry := testOwnerIssuer{key: issuerKey}
			switch name {
			case "no key yet":
				registry.active = ErrNoKey
			case "registry fault":
				registry.active = fault
			case "no key to sign":
				registry.sign = ErrNoKey
			case "signing fault":
				registry.sign = fault
			case "lookup fault":
				registry.lookup = fault
			}
			e := &enrolment{issuer: registry, pending: map[string]pendingChallenge{}, review: func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
				reviews++
				return live, until, gone
			}}
			post := func(path, credential string, v any) *httptest.ResponseRecorder {
				raw, err := json.Marshal(v)
				require.NoError(t, err)
				req := httptest.NewRequest("POST", "https://user-management"+path, bytes.NewReader(raw))
				req.Header.Set("Authorization", "Bearer "+credential)
				w := httptest.NewRecorder()
				e.ServeHTTP(w, req)
				return w
			}
			w := post("/challenge", "projection", hello)
			require.Equal(t, want.challenge, w.Code)
			if want.endorse == 0 {
				require.Zero(t, reviews, "nothing is reviewed while no key can sign")
				require.Empty(t, e.pending)
				return
			}
			var challenge cj.OwnerChallenge
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &challenge))
			payload, err := json.Marshal(challenge)
			require.NoError(t, err)
			possession := append([]byte("devicechain/claims/v2/possession\x00"), payload...)
			answer := cj.OwnerAnswer{Nonce: challenge.Nonce, Proof: ed25519.Sign(priv, possession)}
			credential := "projection"
			switch name {
			case "old container start":
				live.StartedAt = now
			case "workload gone":
				gone = errReview
			case "projection ended":
				until = now
			case "missing proof":
				answer.Proof = nil
			case "another key's proof":
				answer.Proof = ed25519.Sign(issuerKey, possession)
			case "another purpose":
				answer.Proof = ed25519.Sign(priv, payload)
			case "different token":
				credential = "replacement"
			case "unknown nonce":
				answer.Nonce = "guessed"
			case "expired challenge":
				p := e.pending[answer.Nonce]
				p.until = now
				e.pending[answer.Nonce] = p
			}
			w = post("/endorse", credential, answer)
			require.Equal(t, want.endorse, w.Code)
			if want.endorse != 200 {
				require.Empty(t, w.Body.Bytes())
				return
			}
			var result cj.OwnerResult
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.Equal(t, issuer, result.Issuer)
			c, err := cj.VerifyOwnerEndorsement(boot, result.Endorsement, lookup, time.Now())
			require.NoError(t, err)
			require.Equal(t, expiry, c.ValidUntil)
			require.Equal(t, 403, post("/endorse", credential, answer).Code, "replayed challenge")
		})
	}
}
