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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/handoff"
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

func (i testOwnerIssuer) ActiveKey(context.Context, string) (ed25519.PublicKey, error) {
	return i.key.Public().(ed25519.PublicKey), i.lookup
}

type ownerCase struct {
	p      pod
	review reviewResponse
	claims jwt.MapClaims
	hello  cj.OwnerHello
	r      ownerReviewer
	token  string // replaces the signed claims when set
}

func TestOwnerReview(t *testing.T) {
	const area = cj.DeviceManagement
	const podNameKey, podUIDKey = "authentication.kubernetes.io/pod-name", "authentication.kubernetes.io/pod-uid"
	c := testCatalogue("v2.0.0")
	cluster, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	// beside adds a container that the catalogue attests, so only its presence can refuse it.
	beside := func(declared *[]container, statuses *[]containerState) {
		*declared = []container{{Name: "extra", Image: pinned(c, area)}}
		*statuses = []containerState{running("extra", runtimeID(c, area, 0))}
	}
	type change = func(*ownerCase)
	// reviewed cases reach Kubernetes. unasked ones must not.
	reviewed := map[string]change{
		"eligible":        func(*ownerCase) {},
		"other account":   func(f *ownerCase) { f.review.Status.User.Username = "system:serviceaccount:ns:cd-sa" },
		"account uid":     func(f *ownerCase) { f.review.Status.User.UID = "other" },
		"wrong audience":  func(f *ownerCase) { f.review.Status.Audiences = []string{"kubernetes"} },
		"two audiences":   func(f *ownerCase) { f.review.Status.Audiences = []string{cj.OwnerAudience, "second"} },
		"unauthenticated": func(f *ownerCase) { f.review.Status.Authenticated = false },
		"review error":    func(f *ownerCase) { f.review.Status.Error = "token review failed" },
		"review pod":      func(f *ownerCase) { f.review.Status.User.Extra[podUIDKey] = []string{"wrong"} },
		"two pod uids":    func(f *ownerCase) { f.review.Status.User.Extra[podUIDKey] = []string{"dm-uid", "second"} },
		"review pod name": func(f *ownerCase) { f.review.Status.User.Extra[podNameKey] = []string{"wrong"} },
		"live pod name":   func(f *ownerCase) { f.p.Metadata.Name = "other" },
		"namespace":       func(f *ownerCase) { f.p.Metadata.Namespace = "other" },
		"replacement":     func(f *ownerCase) { f.p.Metadata.UID = "new-uid" },
		"service account": func(f *ownerCase) { f.p.Spec.ServiceAccountName = "other" },
		"instance label":  func(f *ownerCase) { f.p.Metadata.Labels["devicechain.io/instance"] = "other" },
		"area label":      func(f *ownerCase) { f.p.Metadata.Labels["devicechain.io/functional-area"] = cj.CommandDelivery },
		"container name": func(f *ownerCase) {
			f.p.Spec.Containers[0].Name, f.p.Status.ContainerStatuses[0].Name = "other", "other"
		},
		"init container":  func(f *ownerCase) { beside(&f.p.Spec.InitContainers, &f.p.Status.InitContainerStatuses) },
		"debug container": func(f *ownerCase) { beside(&f.p.Spec.EphemeralContainers, &f.p.Status.EphemeralContainerStatuses) },
		"running image":   func(f *ownerCase) { f.p.Status.ContainerStatuses[0].ImageID = runtimeID(c, cj.CommandDelivery, 0) },
		"no container id": func(f *ownerCase) { f.p.Status.ContainerStatuses[0].ContainerID = "" },
		"start missing":   func(f *ownerCase) { f.p.Status.ContainerStatuses[0].State.Running.StartedAt = time.Time{} },
		"terminating":     func(f *ownerCase) { at := "now"; f.p.Metadata.DeletionTimestamp = &at },
		"another area's image, declared and running": func(f *ownerCase) {
			f.p.Spec.Containers[0].Image = pinned(c, cj.CommandDelivery)
			f.p.Status.ContainerStatuses[0].ImageID = runtimeID(c, cj.CommandDelivery, 0)
		},
	}
	kubernetes := func(f *ownerCase, object, field, value string) {
		f.claims["kubernetes.io"].(map[string]any)[object].(map[string]string)[field] = value
	}
	unasked := map[string]change{
		"not a token":         func(f *ownerCase) { f.token = "projection" },
		"expired token":       func(f *ownerCase) { f.claims["exp"] = now.Add(-time.Second).Unix() },
		"token not yet valid": func(f *ownerCase) { f.claims["nbf"] = now.Add(time.Minute).Unix() },
		"token subject":       func(f *ownerCase) { f.claims["sub"] = "system:serviceaccount:ns:cd-sa" },
		"token audience":      func(f *ownerCase) { f.claims["aud"] = []string{"kubernetes"} },
		"extra audience":      func(f *ownerCase) { f.claims["aud"] = []string{cj.OwnerAudience, "second"} },
		"token pod":           func(f *ownerCase) { kubernetes(f, "pod", "uid", "different-uid") },
		"token account":       func(f *ownerCase) { kubernetes(f, "serviceaccount", "name", "cd-sa") },
		"token without uid":   func(f *ownerCase) { kubernetes(f, "serviceaccount", "uid", "") },
		"untrusted catalogue": func(f *ownerCase) { f.r.catalogue = nil },
		"area off":            func(f *ownerCase) { f.hello.Area = cj.CommandDelivery },
		"path in pod name":    func(f *ownerCase) { f.hello.PodName = "dm/../cd" },
	}
	run := func(name string, change change, wantCalls bool) {
		t.Run(name, func(t *testing.T) {
			f := ownerCase{p: releasePod(c, "dm", area), hello: cj.OwnerHello{Area: area, PodName: "dm", PodUID: "dm-uid", PublicKey: pub}}
			f.p.Metadata.Namespace = "ns"
			f.p.Spec.ServiceAccountName = "dm-sa"
			f.p.Status.ContainerStatuses[0].ContainerID = "containerd://boot"
			f.p.Status.ContainerStatuses[0].State.Running.StartedAt = now.Add(-time.Minute)
			s := &f.review.Status
			s.Authenticated, s.Audiences = true, []string{cj.OwnerAudience}
			s.User.Username, s.User.UID = "system:serviceaccount:ns:dm-sa", "sa-uid"
			s.User.Extra = map[string][]string{podNameKey: {"dm"}, podUIDKey: {"dm-uid"}}
			f.claims = jwt.MapClaims{"iss": "cluster", "aud": []string{cj.OwnerAudience}, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Minute).Unix(), "sub": "system:serviceaccount:ns:dm-sa",
				"kubernetes.io": map[string]any{"namespace": "ns", "serviceaccount": map[string]string{"name": "dm-sa", "uid": "sa-uid"}, "pod": map[string]string{"name": "dm", "uid": "dm-uid"}}}
			calls := 0
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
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
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Kind != "TokenReview" || req.Spec.Token != f.token || len(req.Spec.Audiences) != 1 || req.Spec.Audiences[0] != cj.OwnerAudience {
						w.WriteHeader(400)
						return
					}
					w.WriteHeader(201)
					_ = json.NewEncoder(w).Encode(f.review)
				case "GET /api/v1/namespaces/ns/pods/dm":
					_ = json.NewEncoder(w).Encode(f.p)
				default:
					w.WriteHeader(404)
				}
			}))
			defer api.Close()
			f.r = ownerReviewer{api.Client(), api.URL, "ns", "reviewer", "acme", map[string]string{area: "dm-sa"}, c}
			change(&f)
			if f.token == "" {
				f.token, err = jwt.NewWithClaims(jwt.SigningMethodRS256, f.claims).SignedString(cluster)
				require.NoError(t, err)
			}
			var boot cj.OwnerBoot
			var expires time.Time
			e := newEnrolment(testOwnerIssuer{}, anyOwner, func(ctx context.Context, token string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
				boot, expires, err = f.r.review(ctx, token, q)
				return boot, expires, err
			})
			send := func(path string, body any) int {
				w := httptest.NewRecorder()
				req := enrolmentRequest(t, path, body)
				req.Header.Set("Authorization", "Bearer "+f.token)
				e.ServeHTTP(w, req)
				return w.Code
			}
			post := func() int { return send(cj.DispatchPath, cj.DispatchRequest{OwnerHello: f.hello}) }
			e.registerDispatch(testDispatch{})
			require.Equal(t, 404, send(cj.BrokersPath, f.hello), "no broker source")
			require.Equal(t, 404, post())
			require.Zero(t, calls)
			e.dispatch = testDispatch{}
			require.Equal(t, name == "eligible", post() == 200)
			require.Equal(t, wantCalls, calls > 0, "asked Kubernetes")
			calls = 0
			e.brokers = func(context.Context, cj.OwnerBoot) (cj.BrokerPin, error) { return brokerPin(t, "c-1"), nil }
			require.Equal(t, name == "eligible", send(cj.BrokersPath, f.hello) == 200)
			require.Equal(t, wantCalls, calls > 0, "asked Kubernetes about the brokers' reader")
			if name != "eligible" {
				require.ErrorIs(t, err, errReview)
				return
			}
			require.NoError(t, err)
			require.Equal(t, now.Add(time.Minute), expires)
			require.Equal(t, "acme", boot.Instance)
			require.Equal(t, now.Add(-time.Minute), boot.StartedAt)
			require.Equal(t, cj.ActivationKeyID(pub), boot.KeyID)
		})
	}
	for name, change := range reviewed {
		run(name, change, true)
	}
	for name, change := range unasked {
		run(name, change, false)
	}
}

func brokerPin(t *testing.T, container string) cj.BrokerPin {
	t.Helper()
	look := cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: "boot"}, LookID: "look"}
	o := cj.ShadowBrokerObservation{BootID: "boot", LookID: "look", Direct: true,
		Servers: map[string]cj.ShadowServerObservation{"dc-nats-0": {ID: "N1", PodUID: "p-0"}}}
	pin, err := o.Pin(look, cj.BrokerGeneration{StatefulSetUID: "s", Generation: 1, Revision: "r",
		Ordinals: []cj.BrokerOrdinal{{PodUID: "p-0", ContainerID: container, ContainerStartedAt: time.Now().UTC()}}})
	require.NoError(t, err)
	return pin
}

// A pod is gone only when a list that was read now leaves its UID out.
func TestGonePodsAnswersDeviceManagementAlone(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	e := newEnrolment(untouchedIssuer{t}, anyOwner, func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
		return cj.OwnerBoot{}, time.Now().Add(time.Minute), nil
	})
	ask := func(area string) (int, cj.PodsAnswer) {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, enrolmentRequest(t, cj.PodsPath, cj.PodsRequest{OwnerHello: cj.OwnerHello{Area: area, PodName: "p", PodUID: "u", PublicKey: pub},
			UIDs: []string{"here", "gone", ""}}))
		var got cj.PodsAnswer
		if w.Code == 200 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		}
		return w.Code, got
	}
	code, _ := ask(cj.DeviceManagement)
	require.Equal(t, 404, code, "no pod source")
	var failed error
	e.pods = func(context.Context) ([]pod, error) {
		var p pod
		p.Metadata.UID = "here"
		return []pod{p}, failed
	}
	code, _ = ask(cj.CommandDelivery)
	require.Equal(t, 403, code)
	code, got := ask(cj.DeviceManagement)
	require.Equal(t, 200, code)
	require.Equal(t, []string{"gone"}, got.Gone)
	failed = errors.New("no list")
	code, _ = ask(cj.DeviceManagement)
	require.Equal(t, 403, code)
}

// Only device-management gets the list, every request reads it again, and a failure has no answer.
func TestBrokerLookIsFreshAndForDeviceManagementAlone(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	reads, reviews := 0, 0
	e := newEnrolment(untouchedIssuer{t}, anyOwner, func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
		reviews++
		return cj.OwnerBoot{}, time.Now().Add(time.Minute), nil
	})
	pins := []cj.BrokerPin{brokerPin(t, "c-1"), brokerPin(t, "c-2"), "", "not a pin"}
	e.brokers = func(context.Context, cj.OwnerBoot) (cj.BrokerPin, error) {
		reads++
		if pins[reads-1] == "" {
			return "", errInconclusive
		}
		return pins[reads-1], nil
	}
	source := "10.0.0.1:1"
	look := func(area string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := enrolmentRequest(t, cj.BrokersPath, cj.OwnerHello{Area: area, PodName: "p", PodUID: "u", PublicKey: pub})
		r.RemoteAddr = source
		e.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 403, look(cj.CommandDelivery).Code)
	require.Zero(t, reviews+reads)
	source = "10.0.0.2:1"
	for i, want := range pins {
		w := look(cj.DeviceManagement)
		if i > 1 {
			require.Equal(t, 403, w.Code, "a failed look answered")
			require.Empty(t, w.Body.String())
			continue
		}
		var got cj.BrokerAnswer
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		require.Equal(t, want, got.Brokers, "an earlier list")
	}
	require.Equal(t, 4, reviews)

	e.brokers = func(context.Context, cj.OwnerBoot) (cj.BrokerPin, error) { return pins[0], nil }
	require.Equal(t, 429, look(cj.DeviceManagement).Code, "the four looks above are this source's share")
	require.Equal(t, 4, reviews, "a refused look reached Kubernetes")
	source = "10.0.0.3:1"
	require.Equal(t, 200, look(cj.DeviceManagement).Code, "one source used up another's share")

	// Looks that fill their window and every place leave a renewal from the same source alone.
	source = "10.0.0.2:1"
	e.issuer = testOwnerIssuer{}
	for range brokerLooksConcurrent {
		e.looks.slots <- struct{}{}
	}
	for e.looks.working.Take("10.0.0.2", time.Now()) {
	}
	w := httptest.NewRecorder()
	r := enrolmentRequest(t, "/challenge", cj.OwnerHello{Area: cj.DeviceManagement, PodName: "p", PodUID: "u", PublicKey: pub})
	r.RemoteAddr = source
	e.ServeHTTP(w, r)
	require.Equal(t, 200, w.Code)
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
		"different token": {200, 403}, "unknown nonce": {200, 403}, "expired challenge": {200, 403}, "expired during review": {200, 403},
		"no key yet": {503, 0}, "registry fault": {500, 0}, "no key to sign": {200, 503}, "signing fault": {200, 500}, "lookup fault": {200, 500},
	} {
		t.Run(name, func(t *testing.T) {
			live, until, reviews := boot, expiry, 0
			during := func() {}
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
			e := newEnrolment(registry, anyOwner, func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
				reviews++
				during()
				return live, until, gone
			})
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
			case "expired during review":
				p := e.pending[answer.Nonce]
				p.until = time.Now().Add(2 * time.Second)
				e.pending[answer.Nonce] = p
				during = func() { time.Sleep(time.Until(p.until)) }
			}
			w = post("/endorse", credential, answer)
			require.Equal(t, want.endorse, w.Code)
			switch name {
			case "expired challenge", "missing proof", "another key's proof", "another purpose", "different token", "unknown nonce":
				require.Equal(t, 1, reviews, "refused before a second review")
			case "eligible", "expired during review", "workload gone":
				require.Equal(t, 2, reviews)
			}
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

// anyOwner stands in for the token check where a test is about something else.
func anyOwner(string, cj.OwnerHello) error { return nil }

// untouched is a registry and a review that no refused request may reach.
func untouched(t *testing.T) *enrolment {
	return newEnrolment(untouchedIssuer{t}, anyOwner, func(context.Context, string, cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
		t.Error("asked Kubernetes")
		return cj.OwnerBoot{}, time.Time{}, errReview
	})
}

type untouchedIssuer struct{ t *testing.T }

func (u untouchedIssuer) Active(context.Context) error {
	u.t.Error("read the registry")
	return nil
}

func (u untouchedIssuer) Sign(context.Context, cj.ActivationPurpose, []byte) ([]byte, error) {
	return nil, u.Active(nil)
}

func (u untouchedIssuer) ActiveKey(context.Context, string) (ed25519.PublicKey, error) {
	return nil, u.Active(nil)
}

func enrolmentRequest(t *testing.T, path string, body any) *http.Request {
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "https://user-management"+path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer projection")
	return r
}

func TestOwnerEnrolmentRefusesABadRequestBeforeAnyWork(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hello := cj.OwnerHello{Area: cj.CommandDelivery, PodName: "cd", PodUID: "uid", PublicKey: pub}
	shortKey, longName := hello, hello
	shortKey.PublicKey = pub[:31]
	longName.PodName = strings.Repeat("a", cj.MaxOwnerBytes)
	for name, c := range map[string]struct {
		path   string
		body   any
		change func(*http.Request)
		want   int
	}{
		"plain text":     {"/challenge", hello, func(r *http.Request) { r.TLS = nil }, 400},
		"method":         {"/challenge", hello, func(r *http.Request) { r.Method = http.MethodGet }, 400},
		"path":           {"/other", hello, nil, 404},
		"no credential":  {"/challenge", hello, func(r *http.Request) { r.Header.Del("Authorization") }, 400},
		"two":            {"/challenge", hello, func(r *http.Request) { r.Header.Add("Authorization", "Bearer second") }, 400},
		"another shape":  {"/challenge", cj.OwnerAnswer{Nonce: "n"}, nil, 400},
		"key size":       {"/challenge", shortKey, nil, 400},
		"too long":       {"/challenge", longName, nil, 400},
		"answer's shape": {"/endorse", hello, nil, 400},
		"unknown nonce":  {"/endorse", cj.OwnerAnswer{Nonce: "guessed"}, nil, 403},
	} {
		t.Run(name, func(t *testing.T) {
			r := enrolmentRequest(t, c.path, c.body)
			if c.change != nil {
				c.change(r)
			}
			w := httptest.NewRecorder()
			untouched(t).ServeHTTP(w, r)
			require.Equal(t, c.want, w.Code)
		})
	}
}

func TestOwnerEnrolmentBoundsRequests(t *testing.T) {
	e := untouched(t)
	send := func(source string) int {
		r := enrolmentRequest(t, "/other", nil)
		r.RemoteAddr = source
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code
	}
	for i := range ownerRequestsPerSource {
		require.Equal(t, 404, send(fmt.Sprintf("10.0.0.1:%d", 1000+i)))
	}
	require.Equal(t, 429, send("10.0.0.1:9999"), "another port is the same source")
	require.Equal(t, 404, send("10.0.0.2:1"), "one source does not use up another's share")

	// With every slot taken a request waits only as long as its context.
	for range ownerConcurrent {
		e.slots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	e.ServeHTTP(w, enrolmentRequest(t, "/endorse", cj.OwnerAnswer{Nonce: "n"}).WithContext(ctx))
	require.Equal(t, 429, w.Code)
	<-e.slots
	w = httptest.NewRecorder()
	e.ServeHTTP(w, enrolmentRequest(t, "/endorse", cj.OwnerAnswer{Nonce: "n"}))
	require.Equal(t, 403, w.Code)
	require.Len(t, e.slots, ownerConcurrent-1, "a finished request gives its slot back")
}

// Nobody has authenticated the caller when the token is first read, so a forged token may agree
// with any hello. What it can never pass reaches neither the database nor Kubernetes.
func TestOwnerChallengeReadsTheTokenFirst(t *testing.T) {
	signer, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	var asked atomic.Int32
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer api.Close()
	dir := mountCluster(t, api)
	t.Setenv("DC_OWNER_DM_ACCOUNT", "dm-sa")
	t.Setenv("DC_OWNER_CD_ACCOUNT", "")
	check, review, _ := inClusterReview("acme", dir)

	now := time.Now()
	for name, c := range map[string]struct {
		area, account, pod, uid, token string
		active                         int32
		want                           int
	}{
		"eligible, and no key yet": {cj.DeviceManagement, "dm-sa", "dm", "dm-uid", "", 1, 503},
		"garbage token":            {cj.DeviceManagement, "dm-sa", "dm", "dm-uid", "garbage", 0, 403},
		"three garbage parts":      {cj.DeviceManagement, "dm-sa", "dm", "dm-uid", "a.b.c", 0, 403},
		"another account's token":  {cj.DeviceManagement, "other", "dm", "dm-uid", "", 0, 403},
		"empty area":               {"", "", "dm", "dm-uid", "", 0, 403},
		"unknown area":             {"event-sources", "", "dm", "dm-uid", "", 0, 403},
		"area without an account":  {cj.CommandDelivery, "", "dm", "dm-uid", "", 0, 403},
		"empty pod name":           {cj.DeviceManagement, "dm-sa", "", "dm-uid", "", 0, 403},
		"path in pod name":         {cj.DeviceManagement, "dm-sa", "dm/x", "dm-uid", "", 0, 403},
		"empty pod UID":            {cj.DeviceManagement, "dm-sa", "dm", "", "", 0, 403},
	} {
		t.Run(name, func(t *testing.T) {
			token := c.token
			if token == "" {
				token, err = jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"aud": []string{cj.OwnerAudience}, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
					"sub": "system:serviceaccount:ns:" + c.account, "kubernetes.io": map[string]any{"namespace": "ns",
						"serviceaccount": map[string]string{"name": c.account, "uid": "sa-uid"}, "pod": map[string]string{"name": c.pod, "uid": c.uid}}}).SignedString(signer)
				require.NoError(t, err)
			}
			var active atomic.Int32
			e := newEnrolment(countingIssuer{testOwnerIssuer{active: ErrNoKey}, &active}, check, review)
			r := enrolmentRequest(t, "/challenge", cj.OwnerHello{Area: c.area, PodName: c.pod, PodUID: c.uid, PublicKey: pub})
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			require.Equal(t, c.want, w.Code)
			require.Equal(t, c.active, active.Load(), "registry reads")
			require.Zero(t, asked.Load(), "Kubernetes calls")
		})
	}
}

type countingIssuer struct {
	testOwnerIssuer
	reads *atomic.Int32
}

func (i countingIssuer) Active(ctx context.Context) error {
	i.reads.Add(1)
	return i.testOwnerIssuer.Active(ctx)
}

// One source whose work hangs keeps its own two places, never another source's.
func TestOwnerEnrolmentBoundsWorkPerSource(t *testing.T) {
	entered := make(chan struct{})
	e := newEnrolment(testOwnerIssuer{}, anyOwner, func(ctx context.Context, _ string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
		switch q.PodUID {
		case "hangs":
			entered <- struct{}{}
			<-ctx.Done()
			return cj.OwnerBoot{}, time.Time{}, errReview
		case "panics":
			panic("review")
		}
		return cj.OwnerBoot{}, time.Now().Add(time.Minute), nil
	})
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	send := func(ctx context.Context, source, uid string) int {
		r := enrolmentRequest(t, "/challenge", cj.OwnerHello{Area: cj.DeviceManagement, PodName: "dm", PodUID: uid, PublicKey: pub}).WithContext(ctx)
		r.RemoteAddr = source + ":1"
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code
	}
	held, end := context.WithCancel(t.Context())
	defer end()
	done := make(chan int, ownerConcurrentPerSource)
	for range ownerConcurrentPerSource {
		go func() { done <- send(held, "10.0.0.1", "hangs") }()
		<-entered
	}
	// Were it admitted, this one would be served at once: a slot is free.
	require.Equal(t, 429, send(t.Context(), "10.0.0.1", "quick"), "its third at once")
	require.Equal(t, 200, send(t.Context(), "10.0.0.2", "quick"), "another source is served")
	end()
	for range ownerConcurrentPerSource {
		require.Equal(t, 403, <-done)
	}
	require.Empty(t, e.working.Held(), "work that failed gives its place back")
	require.Panics(t, func() { send(t.Context(), "10.0.0.1", "panics") })
	require.Empty(t, e.working.Held(), "work that panicked gives its place back")
	require.Empty(t, e.slots)

	// A request that ends while it waits for a slot gives its place back too.
	for range ownerConcurrent {
		e.slots <- struct{}{}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	require.Equal(t, 429, send(ended, "10.0.0.1", "quick"))
	require.Empty(t, e.working.Held())
}

// Credentials for many tenants use a share of their own. With all of it taken, in every way it can
// be, the same pod still renews its identity at once, and another pod still gets credentials.
func TestIdentityRenewalNeverWaitsBehindTenants(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hello := cj.OwnerHello{Area: cj.CommandDelivery, PodName: "cd", PodUID: "cd", PublicKey: pub}
	setup := func() (*enrolment, func(string, string) int) {
		e := newEnrolment(testOwnerIssuer{}, anyOwner, func(ctx context.Context, _ string, q cj.OwnerHello) (cj.OwnerBoot, time.Time, error) {
			if q.PodUID == "hangs" {
				<-ctx.Done()
				return cj.OwnerBoot{}, time.Time{}, errReview
			}
			return cj.OwnerBoot{}, time.Now().Add(time.Minute), nil
		})
		e.dispatch = testDispatch{}
		return e, func(source, path string) int {
			q := hello
			var body any = q
			if path == "hang" {
				q.PodUID, path = "hangs", cj.DispatchPath
			}
			if path == cj.DispatchPath {
				body = cj.DispatchRequest{OwnerHello: q}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
			defer cancel()
			r := enrolmentRequest(t, path, body).WithContext(ctx)
			r.RemoteAddr = source + ":1"
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			return w.Code
		}
	}
	t.Run("a window of tenants", func(t *testing.T) {
		_, send := setup()
		for i := range 500 {
			want := 200
			if i >= tenantRequestsPerSource {
				want = 429
			}
			require.Equal(t, want, send("10.0.0.1", cj.DispatchPath))
		}
		for range ownerRequestsPerSource {
			require.Equal(t, 200, send("10.0.0.1", "/challenge"))
		}
		require.Equal(t, 429, send("10.0.0.1", "/challenge"))
		require.Equal(t, 200, send("10.0.0.2", cj.DispatchPath), "another pod")
	})
	t.Run("work that hangs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e, send := setup()
			var wg sync.WaitGroup
			defer wg.Wait()
			for i := range ownerConcurrent {
				wg.Go(func() { send(fmt.Sprint("10.0.0.", i/ownerConcurrentPerSource), "hang") })
			}
			synctest.Wait()
			require.Len(t, e.tenants.slots, ownerConcurrent)
			start := time.Now()
			require.Equal(t, 200, send("10.0.0.0", "/challenge"))
			require.Zero(t, time.Since(start), "it waited behind the tenants")
		})
	})
}

func TestOwnerEnrolmentKeepsOneChallengePerPod(t *testing.T) {
	e := untouched(t)
	first, err := e.issue(cj.OwnerHello{PodUID: "a"}, "token", cj.OwnerBoot{})
	require.NoError(t, err)
	second, err := e.issue(cj.OwnerHello{PodUID: "a"}, "token", cj.OwnerBoot{})
	require.NoError(t, err)
	require.Len(t, e.pending, 1)
	require.NotContains(t, e.pending, first.Nonce)
	require.Contains(t, e.pending, second.Nonce)
	for i := len(e.pending); i < 1024; i++ {
		e.pending[fmt.Sprint(i)] = pendingChallenge{until: time.Now().Add(time.Hour), hello: cj.OwnerHello{PodUID: fmt.Sprint(i)}}
	}
	_, err = e.issue(cj.OwnerHello{PodUID: "b"}, "token", cj.OwnerBoot{})
	require.ErrorIs(t, err, errReview)
}

func TestPublisherStartScope(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	cluster, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"aud": []string{cj.OwnerAudience}, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "sub": "system:serviceaccount:ns:cd",
		"kubernetes.io": map[string]any{"namespace": "ns", "serviceaccount": map[string]string{"name": "cd", "uid": "account"}, "pod": map[string]string{"name": "cd", "uid": "cd-uid"}}}).SignedString(cluster)
	require.NoError(t, err)
	for _, fault := range []string{"", "wrong area", "wrong projection", "missing node", "other node", "node replaced", "terminated", "waiting", "deleting", "bad image", "wrong purpose", "wrong key", "new token", "expired", "old container", "wrong scope", "no reviewer", "no process start", "restart", "first start in the status", "status one restart behind", "previous container changed"} {
		t.Run(fault, func(t *testing.T) {
			catalogue := testCatalogue("v2.0.0")
			p := releasePod(catalogue, "cd", cj.CommandDelivery)
			p.Metadata.Namespace, p.Spec.NodeName, p.Spec.ServiceAccountName = "ns", "node", "cd"
			p.Status.Conditions = nil // no readiness before registration
			s := &p.Status.ContainerStatuses[0]
			s.ContainerID, s.State.Running.StartedAt = "container", now
			previous := ""
			switch fault {
			case "restart", "previous container changed":
				previous, s.LastState.Terminated = "before", &terminatedState{Message: "before"}
			case "first start in the status":
				previous = "before"
			case "status one restart behind":
				previous, s.LastState.Terminated = "before", &terminatedState{Message: "two before"}
			}
			var tr reviewResponse
			tr.Status.Authenticated, tr.Status.Audiences = true, []string{cj.OwnerAudience}
			tr.Status.User.Username, tr.Status.User.UID = "system:serviceaccount:ns:cd", "account"
			extra := map[string][]string{"authentication.kubernetes.io/pod-name": {"cd"}, "authentication.kubernetes.io/pod-uid": {"cd-uid"}, "authentication.kubernetes.io/node-name": {"node"}, "authentication.kubernetes.io/node-uid": {"uid"}}
			tr.Status.User.Extra = extra
			q := cj.OwnerHello{Area: cj.CommandDelivery, PodName: "cd", PodUID: "cd-uid", PublicKey: pub}
			var reads atomic.Int32
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/apis/authentication.k8s.io/v1/tokenreviews":
					_ = enc.Encode(tr)
				case "/api/v1/namespaces/ns/pods/cd":
					if reads.Add(1) == 2 && fault == "old container" {
						s.ContainerID = "replacement"
					}
					if reads.Load() == 2 && fault == "previous container changed" {
						s.LastState.Terminated.Message = "other"
					}
					_ = enc.Encode(p)
				case "/api/v1/nodes/node":
					_ = enc.Encode(map[string]any{"metadata": map[string]string{"name": "node", "uid": "uid"}, "status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True", "lastHeartbeatTime": now}}}})
				default:
					w.WriteHeader(404)
				}
			}))
			defer api.Close()
			r := ownerReviewer{api.Client(), api.URL, "ns", "reviewer", "acme", map[string]string{cj.CommandDelivery: "cd"}, catalogue}
			if fault == "" {
				_, _, err := r.review(t.Context(), token, q)
				require.Error(t, err, "normal endorsement still requires readiness")
			}
			e := newEnrolment(untouchedIssuer{t}, anyOwner, r.review)
			e.publisher = r.publisher
			// A build that enforces binds a publisher only with the brokers read for it.
			pin := brokerPin(t, "c-1")
			e.brokers = func(context.Context, cj.OwnerBoot) (cj.BrokerPin, error) { return pin, nil }
			post := func(path, token string, v any) *httptest.ResponseRecorder {
				req := enrolmentRequest(t, path, v)
				req.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				e.ServeHTTP(w, req)
				return w
			}
			hello := cj.PublisherHello{OwnerHello: q, PreviousKeyID: previous, ProcessStartedAt: now.Add(time.Millisecond)}
			reject := true
			credential := token
			switch fault {
			case "wrong area":
				hello.Area = cj.DeviceManagement
			case "no process start":
				hello.ProcessStartedAt = time.Time{}
			case "missing node":
				delete(extra, "authentication.kubernetes.io/node-uid")
			case "other node":
				extra["authentication.kubernetes.io/node-name"] = []string{"other"}
			case "node replaced":
				extra["authentication.kubernetes.io/node-uid"] = []string{"other"}
			case "wrong projection":
				credential = "bad"
			case "terminated":
				s.State.Terminated = &terminatedState{}
			case "waiting":
				s.State.Waiting = &struct{}{}
			case "deleting":
				p.Metadata.DeletionTimestamp = new(string)
			case "bad image":
				s.ImageID = "unknown"
			case "first start in the status", "status one restart behind":
			case "no reviewer":
				e.publisher = nil
			default:
				reject = false
			}
			w := post("/publisher/challenge", credential, hello)
			if reject {
				require.Equal(t, 403, w.Code)
				return
			}
			require.Equal(t, 200, w.Code)
			var c cj.PublisherChallenge
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &c))
			require.Equal(t, "uid", c.NodeUID)
			require.Equal(t, hello.ProcessStartedAt, c.ProcessStartedAt)
			require.Equal(t, "container", c.Boot.ContainerID)
			purpose := cj.PurposePublisherStart
			signer := key
			path := "/publisher/bind"
			switch fault {
			case "wrong purpose":
				purpose = cj.PurposeIdentified
			case "wrong key":
				_, signer, err = ed25519.GenerateKey(rand.Reader)
				require.NoError(t, err)
			case "new token":
				credential = "different"
			case "expired":
				pending := e.pending[c.Nonce]
				pending.until = now
				e.pending[c.Nonce] = pending
			case "wrong scope":
				path = "/endorse"
			}
			proof, err := cj.SignActivationEvidence(purpose, signer, w.Body.Bytes())
			require.NoError(t, err)
			answer := cj.OwnerAnswer{Nonce: c.Nonce, Proof: proof}
			w = post(path, credential, answer)
			if fault != "" && fault != "restart" {
				require.Equal(t, 403, w.Code)
				return
			}
			require.Equal(t, 200, w.Code)
			var bound cj.PublisherChallenge
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bound))
			require.Equal(t, c, bound)
			require.Equal(t, previous, bound.PreviousKeyID)
			if fault == "" {
				require.Equal(t, int32(3), reads.Load())
			}
			require.Equal(t, 403, post(path, credential, answer).Code)
		})
	}
}

// Both stale reviews are within the clock tolerance. Neither can supply
// the identity of the process holding the key, even in the same second.
func TestPublisherRejectsTwoIdenticalStaleReviews(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	previous := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Second)
	ended := previous.Add(2 * time.Second)
	process := ended.Add(400 * time.Millisecond) // the next container, 2.4 s after the previous one started
	boot := cj.OwnerBoot{ContainerID: "previous", StartedAt: previous, PodUID: "cd-uid", KeyID: cj.ActivationKeyID(pub)}
	reviews, shown := 0, "before the previous one"
	e := newEnrolment(untouchedIssuer{t}, anyOwner, nil)
	pin := brokerPin(t, "c-1")
	e.brokers = func(context.Context, cj.OwnerBoot) (cj.BrokerPin, error) { return pin, nil }
	e.publisher = func(context.Context, string, cj.OwnerHello) (cj.PublisherChallenge, time.Time, error) {
		reviews++
		return cj.PublisherChallenge{Boot: boot, PreviousKeyID: shown, NodeName: "node", NodeUID: "node-uid"}, time.Now().Add(time.Hour), nil
	}
	hello := cj.PublisherHello{PreviousKeyID: "previous key", ProcessStartedAt: process,
		OwnerHello: cj.OwnerHello{Area: cj.CommandDelivery, PodName: "cd", PodUID: "cd-uid", PublicKey: pub}}
	for _, start := range []time.Time{previous, process.Truncate(time.Second)} {
		boot.StartedAt = start
		for range 2 {
			c, err := e.startPublisher(t.Context(), "token", hello)
			require.ErrorIs(t, err, errReview)
			require.Empty(t, c)
			require.Empty(t, e.pending)
		}
	}
	require.Equal(t, 4, reviews)
	boot.ContainerID, shown = "current", hello.PreviousKeyID
	c, err := e.startPublisher(t.Context(), "token", hello)
	require.NoError(t, err)
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	proof, err := cj.SignActivationEvidence(cj.PurposePublisherStart, key, raw)
	require.NoError(t, err)
	bound, err := e.bindPublisher(t.Context(), "token", cj.OwnerAnswer{Nonce: c.Nonce, Proof: proof})
	require.NoError(t, err)
	require.Equal(t, "current", bound.Boot.ContainerID)
}

func TestLegacyPublisherPinRejectsEarlierTermination(t *testing.T) {
	previous := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Second)
	ended := previous.Add(2 * time.Second)
	l := publisherLook()
	l.Registered = cj.PublisherIdentity{NodeUID: "node-uid", ContainerID: "previous", ContainerStartedAt: previous, ProcessStartedAt: ended.Add(400 * time.Millisecond)}
	p := releasePod(testCatalogue("v2.0.0"), "cd", cj.CommandDelivery)
	p.Metadata.Namespace, p.Spec.NodeName, p.Status.Phase = "ns", "node", "Running"
	s := &p.Status.ContainerStatuses[0]
	s.ContainerID, s.State.Running = "previous", nil
	s.State.Terminated = &terminatedState{ContainerID: "previous", StartedAt: previous, FinishedAt: ended, Message: l.BootID}
	r := ownerReviewer{namespace: "ns"}
	_, err := r.publisherState(t.Context(), l, []pod{p}, ShadowSources{})
	require.ErrorIs(t, err, errInconclusive, "the previous container's end cleared a running process")
	// The same evidence a second later is after this process started, so it is its own end.
	s.State.Terminated.FinishedAt = ended.Add(time.Second)
	out, err := r.publisherState(t.Context(), l, []pod{p}, ShadowSources{})
	require.NoError(t, err)
	require.Equal(t, "POD_TERMINATED", out.PodState)
}

type testDispatch struct{}

func (testDispatch) IssueReviewedDispatch(context.Context, cj.DispatchRequest, cj.OwnerBoot, time.Time) ([]handoff.Certification, error) {
	return []handoff.Certification{{Issuer: "um"}}, nil
}
