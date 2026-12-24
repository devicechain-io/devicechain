// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
)

func signed(t *testing.T, purpose ActivationPurpose, key ed25519.PrivateKey, payload []byte) []byte {
	t.Helper()
	evidence, err := SignActivationEvidence(purpose, key, payload)
	require.NoError(t, err)
	return evidence
}

// registryOf knows exactly the given keys, as the activation registry does.
func registryOf(keys ...ed25519.PublicKey) KeyLookup {
	return func(kid string) (ed25519.PublicKey, error) {
		for _, k := range keys {
			if ActivationKeyID(k) == kid {
				return k, nil
			}
		}
		return nil, errors.New("unknown key")
	}
}

func testOwnerBoot(pub ed25519.PublicKey, started time.Time) OwnerBoot {
	return OwnerBoot{Instance: "acme", Namespace: "ns", ServiceAccount: "dm", AccountUID: "sa", PodName: "writer", PodUID: "uid", Area: DeviceManagement, Release: "v2", ImageDigest: "sha256:abc", ContainerID: "container", StartedAt: started, KeyID: ActivationKeyID(pub)}
}

func TestOwnerEndorsement(t *testing.T) {
	issuer, issuerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	boot := testOwnerBoot(pub, now.Add(-time.Minute))
	keys := registryOf(issuer)
	statement, err := EndorseOwner(boot, pub, now, now.Add(time.Hour))
	require.NoError(t, err)
	evidence := signed(t, PurposeKeyEndorsement, issuerKey, statement)
	c, err := VerifyOwnerEndorsement(boot, evidence, keys, now)
	require.NoError(t, err)
	require.Equal(t, now.Add(OwnerLifetime), c.ValidUntil, "a long projection does not extend an endorsement")
	require.Equal(t, pub, c.PublicKey)

	refused := func(name string, live OwnerBoot, evidence []byte, keys KeyLookup, at time.Time) {
		t.Run(name, func(t *testing.T) {
			_, err := VerifyOwnerEndorsement(live, evidence, keys, at)
			require.ErrorIs(t, err, ErrOwnerProof)
		})
	}
	refused("expired", boot, evidence, keys, c.ValidUntil)
	refused("issued in the future", boot, evidence, keys, now.Add(-OwnerClockSkew-time.Second))
	refused("unknown key", boot, evidence, registryOf(pub), now)
	refused("wrong purpose", boot, signed(t, PurposeStoredReceipt, issuerKey, statement), keys, now)
	refused("signed by the owner itself", boot, signed(t, PurposeKeyEndorsement, private, statement), keys, now)
	long := OwnerEndorsement{Boot: boot, PublicKey: pub, IssuedAt: now, ValidUntil: now.Add(OwnerLifetime + time.Second)}
	overlong, err := ownerBytes(long)
	require.NoError(t, err)
	refused("longer than the lifetime", boot, signed(t, PurposeKeyEndorsement, issuerKey, overlong), keys, now)
	altered := bytes.Clone(evidence)
	altered[len(altered)-2] ^= 1
	refused("altered", boot, altered, keys, now)
	for name, change := range map[string]func(*OwnerBoot){
		"instance": func(b *OwnerBoot) { b.Instance = "other" }, "namespace": func(b *OwnerBoot) { b.Namespace = "other" },
		"account": func(b *OwnerBoot) { b.AccountUID = "other" }, "pod": func(b *OwnerBoot) { b.PodUID = "other" },
		"area": func(b *OwnerBoot) { b.Area = CommandDelivery }, "release": func(b *OwnerBoot) { b.Release = "v3" },
		"image": func(b *OwnerBoot) { b.ImageDigest = "sha256:def" }, "container": func(b *OwnerBoot) { b.ContainerID = "restart" },
		"start": func(b *OwnerBoot) { b.StartedAt = now }, "key": func(b *OwnerBoot) { b.KeyID = ActivationKeyID(issuer) },
	} {
		live := boot
		change(&live)
		refused("another "+name, live, evidence, keys, now)
	}
	// A verifier whose clock runs a little behind the issuer's still accepts it.
	_, err = VerifyOwnerEndorsement(boot, evidence, keys, now.Add(-time.Second))
	require.NoError(t, err)

	// Text moved from one field into the next is another statement, not the same bytes.
	moved := boot
	moved.PodName, moved.PodUID = boot.PodName+"u", boot.PodUID[1:]
	a, err := ownerBytes(boot)
	require.NoError(t, err)
	b, err := ownerBytes(moved)
	require.NoError(t, err)
	require.NotEqual(t, a, b)

	for _, bad := range [][]byte{
		append([]byte(`{"Extra":0,`), statement[1:]...), append([]byte(`{"Boot":{},`), statement[1:]...),
		bytes.Replace(statement, []byte("PodUID"), []byte("podUID"), 1), append(bytes.Clone(statement), ' '),
	} {
		refused("ambiguous form", boot, signed(t, PurposeKeyEndorsement, issuerKey, bad), keys, now)
	}

	for name, mutate := range map[string]func(*OwnerBoot, *ed25519.PublicKey, *time.Time){
		"no instance":          func(b *OwnerBoot, _ *ed25519.PublicKey, _ *time.Time) { b.Instance = "" },
		"no owner area":        func(b *OwnerBoot, _ *ed25519.PublicKey, _ *time.Time) { b.Area = UserManagement },
		"key of another boot":  func(_ *OwnerBoot, p *ed25519.PublicKey, _ *time.Time) { *p = issuer },
		"starts in the future": func(b *OwnerBoot, _ *ed25519.PublicKey, _ *time.Time) { b.StartedAt = now.Add(time.Second) },
		"projection has ended": func(_ *OwnerBoot, _ *ed25519.PublicKey, at *time.Time) { *at = now },
	} {
		t.Run("not endorsed: "+name, func(t *testing.T) {
			bad, key, until := boot, pub, now.Add(time.Minute)
			mutate(&bad, &key, &until)
			_, err := EndorseOwner(bad, key, now, until)
			require.ErrorIs(t, err, ErrOwnerProof)
		})
	}
}

func TestOwnerProcessExchange(t *testing.T) {
	issuer, issuerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	t.Setenv("DC_OWNER_POD_NAME", "")
	t.Setenv("DC_POD_UID", "uid")
	process := NewOwner(nil, DeviceManagement)
	restarted := NewOwner(nil, DeviceManagement)
	require.NotEqual(t, process.hello.PublicKey, restarted.hello.PublicKey)
	process.hello.PodName, process.instance = "writer", "acme"
	now := time.Now().UTC()
	boot := testOwnerBoot(process.hello.PublicKey, now.Add(-time.Minute))
	serve := func(b OwnerBoot, result func(evidence []byte) (int, OwnerResult)) error {
		ch := OwnerChallenge{Nonce: "single-use", Boot: b}
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS == nil || r.Header.Get("Authorization") != "Bearer projection" {
				w.WriteHeader(403)
				return
			}
			if r.URL.Path == "/challenge" {
				raw, _ := ownerBytes(ch)
				_, _ = w.Write(raw)
				return
			}
			var a OwnerAnswer
			if r.URL.Path != "/endorse" || json.NewDecoder(r.Body).Decode(&a) != nil || a.Nonce != ch.Nonce || !ch.Verify(process.hello.PublicKey, a.Proof) {
				w.WriteHeader(403)
				return
			}
			statement, err := EndorseOwner(b, process.hello.PublicKey, now, now.Add(time.Minute))
			if err != nil {
				w.WriteHeader(500)
				return
			}
			evidence, _ := SignActivationEvidence(PurposeKeyEndorsement, issuerKey, statement)
			code, out := result(evidence)
			raw, _ := ownerBytes(out)
			w.WriteHeader(code)
			_, _ = w.Write(raw)
		}))
		defer server.Close()
		return process.exchange(t.Context(), server.Client(), server.URL, "projection")
	}
	issued := func(evidence []byte) (int, OwnerResult) {
		return 200, OwnerResult{Issuer: issuer, Endorsement: evidence}
	}
	for name, b := range map[string]func(*OwnerBoot){
		"instance": func(b *OwnerBoot) { b.Instance = "other" }, "area": func(b *OwnerBoot) { b.Area = CommandDelivery },
		"pod": func(b *OwnerBoot) { b.PodUID = "other" }, "key": func(b *OwnerBoot) { b.KeyID = ActivationKeyID(issuer) },
		"pod name": func(b *OwnerBoot) { b.PodName = "other" },
	} {
		other := boot
		b(&other)
		require.ErrorIs(t, serve(other, issued), ErrOwnerProof, "the boot of another %s", name)
	}
	require.ErrorIs(t, serve(boot, func([]byte) (int, OwnerResult) { return 503, OwnerResult{} }), ErrOwnerIssuer)
	require.ErrorIs(t, serve(boot, func([]byte) (int, OwnerResult) { return 500, OwnerResult{} }), errRefused)
	require.ErrorIs(t, serve(boot, func(e []byte) (int, OwnerResult) {
		return 200, OwnerResult{Issuer: process.hello.PublicKey, Endorsement: e}
	}), ErrOwnerProof, "a key that did not sign it")
	// A wrong container in an answer that never verifies must not become the one to compare with.
	wrong := boot
	wrong.ContainerID = "wrong"
	require.ErrorIs(t, serve(wrong, func([]byte) (int, OwnerResult) { return 200, OwnerResult{Issuer: issuer} }), ErrOwnerProof)
	require.ErrorIs(t, serve(wrong, func([]byte) (int, OwnerResult) { return 403, OwnerResult{} }), errRefused)
	_, err = process.Endorsement(time.Now())
	require.ErrorIs(t, err, ErrOwnerProof)

	require.NoError(t, serve(boot, issued))
	evidence, err := process.Endorsement(time.Now())
	require.NoError(t, err)
	_, err = VerifyOwnerEndorsement(boot, evidence, registryOf(issuer), time.Now())
	require.NoError(t, err)
	_, err = process.Endorsement(now.Add(time.Minute))
	require.ErrorIs(t, err, ErrOwnerProof, "an endorsement ends without a renewal")

	// An upgrade that keeps this image digest leaves the container running under a new release.
	upgraded := boot
	upgraded.Release = "v3"
	require.NoError(t, serve(upgraded, issued))
	evidence, err = process.Endorsement(time.Now())
	require.NoError(t, err)
	_, err = VerifyOwnerEndorsement(upgraded, evidence, registryOf(issuer), time.Now())
	require.NoError(t, err)

	boot.ContainerID = "second"
	require.ErrorIs(t, serve(boot, issued), ErrOwnerProof, "one process key never moves to another container")
}

func TestOwnerStartsAndStopsWithoutItsProjection(t *testing.T) {
	var none *OwnerProcess
	require.NoError(t, none.Start(t.Context()))
	require.NoError(t, none.Stop(t.Context()))
	t.Setenv("DC_POD_UID", "uid")
	for _, pod := range []string{"", "dm"} {
		t.Setenv("DC_OWNER_POD_NAME", pod)
		p := NewOwner(&core.Microservice{InstanceId: "acme", FunctionalArea: DeviceManagement}, DeviceManagement)
		require.Equal(t, pod != "", p.task != nil)
		require.NoError(t, p.Start(t.Context()))
		_, err := p.Endorsement(time.Now())
		require.ErrorIs(t, err, ErrOwnerProof)
		require.NoError(t, p.Stop(t.Context()))
	}
}

func TestPublisherContainer(t *testing.T) {
	id := strings.Repeat("a", 64)
	leaf := "/kubepods.slice/pod.slice/cri-containerd-" + id + ".scope"
	for data, want := range map[string]string{
		"0::" + leaf + "\n":                           "containerd://" + id,
		"2:cpu:" + leaf + "\n1:memory:" + leaf + "\n": "containerd://" + id,
		"0::/crio-" + id + ".scope":                   "cri-o://" + id,
		"0::/docker-" + id + ".scope":                 "docker://" + id,
		"":                                            "", "0::/": "", "0::" + leaf + "/child": "", "0::/docker-ab.scope": "",
		"1:cpu:" + leaf + "\n2:memory:" + strings.Replace(leaf, id, strings.Repeat("b", 64), 1): "",
	} {
		got, err := publisherContainer(data)
		require.Equal(t, want, got, data)
		require.Equal(t, want == "", err != nil, data)
	}
}

func TestPublisherExchange(t *testing.T) {
	t.Setenv("DC_OWNER_POD_NAME", "")
	for _, fault := range []string{"", "pinned", "pin missing", "pin unexpected", "pin unexpected at bind", "pin malformed", "pin changed", "wrong pod", "process start", "stale status", "identical stale reads", "future status", "node", "node uid", "container", "start", "key", "namespace", "external", "changed", "refused", "nonce", "area", "instance"} {
		t.Run(fault, func(t *testing.T) {
			p := NewOwner(nil, CommandDelivery)
			p.hello.PodName, p.hello.PodUID, p.instance = "writer", "uid", "acme"
			b := testOwnerBoot(p.hello.PublicKey, time.Now().UTC().Add(-time.Second))
			b.Area = CommandDelivery
			started := b.StartedAt.Add(time.Millisecond).Truncate(time.Microsecond)
			c := PublisherChallenge{Nonce: "fresh", Boot: b, NodeName: "node", NodeUID: "uid", ProcessStartedAt: started}
			host := "dc-nats.ns"
			requireBrokers := fault == "pinned" || fault == "pin missing" || fault == "pin malformed" || fault == "pin changed"
			switch fault {
			case "pinned", "pin unexpected", "pin changed":
				raw, err := ownerBytes(BrokerGeneration{StatefulSetUID: "set", Generation: 1, Revision: "rev", Ordinals: []BrokerOrdinal{
					{PodUID: "uid", ContainerID: "container", ServerID: "nats", ContainerStartedAt: b.StartedAt},
				}})
				require.NoError(t, err)
				c.Brokers = BrokerPin(raw)
			case "pin malformed":
				c.Brokers = "{}"
			case "process start":
				c.ProcessStartedAt = started.Add(time.Second)
			case "identical stale reads":
				c.Boot.ContainerID = "predecessor"
			case "stale status":
				c.Boot.StartedAt = b.StartedAt.Add(-time.Minute)
			case "future status":
				c.Boot.StartedAt = b.StartedAt.Add(time.Minute)
			case "wrong pod":
				c.Boot.PodUID = "new"
			case "node":
				c.NodeName = "other"
			case "node uid":
				c.NodeUID = ""
			case "key":
				c.Boot.KeyID = "other"
			case "area":
				c.Boot.Area = DeviceManagement
			case "instance":
				c.Boot.Instance = "other"
			case "start":
				c.Boot.StartedAt = time.Time{}
			case "container":
				c.Boot.ContainerID = ""
			case "nonce":
				c.Nonce = ""
			case "namespace":
				host = "dc-nats.other"
			case "external":
				host = "dc-nats.ns,external"
			}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				result := c
				if r.URL.Path == "/publisher/challenge" {
					body, _ := io.ReadAll(r.Body)
					var h PublisherHello
					if DecodeEnrolment(body, &h) != nil || !h.ProcessStartedAt.Equal(started) || h.PodUID != "uid" {
						w.WriteHeader(403)
						return
					}
				} else {
					var a OwnerAnswer
					if r.URL.Path != "/publisher/bind" || json.NewDecoder(r.Body).Decode(&a) != nil || a.Nonce != c.Nonce || !c.Verify(p.hello.PublicKey, a.Proof) || fault == "refused" {
						w.WriteHeader(403)
						return
					}
					if fault == "pin changed" {
						result.Brokers = ""
					}
					if fault == "pin unexpected at bind" {
						result.Brokers = "{}"
					}
					if fault == "changed" {
						result.NodeUID = "new"
					}
				}
				raw, _ := ownerBytes(result)
				_, _ = w.Write(raw)
			}))
			defer srv.Close()
			pin, err := p.publisherExchange(t.Context(), srv.Client(), srv.URL, "token", "node", host, b.ContainerID, started.Add(time.Nanosecond), requireBrokers)
			if fault != "" && fault != "pinned" {
				require.Error(t, err)
				if fault == "pin unexpected" || fault == "pin unexpected at bind" {
					require.ErrorIs(t, err, errExchange)
				}
				require.Empty(t, pin)
				require.Empty(t, p.boot)
				return
			}
			require.NoError(t, err)
			require.Equal(t, PublisherIdentity{NodeUID: "uid", ContainerID: b.ContainerID, ContainerStartedAt: b.StartedAt, ProcessStartedAt: started, Brokers: c.Brokers}, pin)
			require.Equal(t, b, p.boot)
			_, err = p.Endorsement(time.Now())
			require.Error(t, err)
		})
	}
}

// The list is the answer of this very request, or there is none.
func TestLookBrokersNeverReturnsAnEarlierList(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	p := &OwnerProcess{hello: OwnerHello{Area: DeviceManagement, PodName: "dm", PodUID: "uid", PublicKey: pub}}
	raw, err := ownerBytes(BrokerGeneration{StatefulSetUID: "s", Generation: 1, Revision: "r",
		Ordinals: []BrokerOrdinal{{PodUID: "p", ContainerID: "c", ServerID: "N1", ContainerStartedAt: time.Now().UTC()}}})
	require.NoError(t, err)
	answer := func(pin BrokerPin) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { data, _ := ownerBytes(BrokerAnswer{pin}); _, _ = w.Write(data) }
	}
	status := func(code int) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { w.WriteHeader(code) }
	}
	calls := 0
	answers := []func(http.ResponseWriter){answer(BrokerPin(raw)), status(403), status(404), status(429), status(503), answer(""), answer("{}")}
	var path, auth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		calls++
		answers[calls-1](w)
	}))
	defer srv.Close()
	for i := range answers {
		got, err := p.lookBrokers(t.Context(), srv.Client(), srv.URL, "token")
		require.Equal(t, i+1, calls)
		require.Equal(t, BrokersPath, path)
		require.Equal(t, "Bearer token", auth)
		if i == 0 {
			require.NoError(t, err)
			require.Equal(t, BrokerPin(raw), got)
			continue
		}
		require.Error(t, err, i)
		require.Empty(t, got, i)
	}
	_, err = p.LookBrokers(t.Context())
	require.ErrorIs(t, err, ErrOwnerProof, "enforcement is compiled off")
}

func TestPublisherStartWaitsForItsReviewer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		require.NoError(t, retryPublisher(t.Context(), func(context.Context) error {
			if calls++; calls < 3 {
				return errRefused // the kubelet has not reported the container yet
			}
			return nil
		}))
		require.Equal(t, 3, calls)

		began := time.Now()
		require.ErrorIs(t, retryPublisher(t.Context(), func(context.Context) error { return ErrOwnerProof }), ErrOwnerProof)
		require.Equal(t, publisherBudget, time.Since(began), "a refusal that lasts must still stop the start")

		calls = 0
		require.ErrorIs(t, retryPublisher(t.Context(), func(context.Context) error { calls++; return errProjection }), errProjection)
		require.Equal(t, 1, calls)

		ctx, cancel := context.WithCancel(t.Context())
		began = time.Now()
		require.ErrorIs(t, retryPublisher(ctx, func(context.Context) error { cancel(); return errExchange }), errExchange)
		require.Zero(t, time.Since(began), "a shutdown must not wait for the budget")
	})
}

func TestPublisherProjectionCannotFallBack(t *testing.T) {
	t.Setenv("DC_OWNER_POD_NAME", "cd")
	t.Setenv("DC_POD_UID", "uid")
	p := NewOwner(&core.Microservice{FunctionalArea: CommandDelivery}, CommandDelivery)
	for _, fault := range []string{"key", "area", "owner", "name", "uid", "node", "port", "missing projection"} {
		t.Run(fault, func(t *testing.T) {
			ms := &core.Microservice{FunctionalArea: CommandDelivery, BrokerBootID: p.KeyID()}
			ms.InstanceConfiguration.Infrastructure.Nats.Port = 4222
			pod, uid, node := "cd", "uid", "node"
			p.hello.Area = CommandDelivery
			switch fault {
			case "key":
				ms.BrokerBootID = "other"
			case "area":
				ms.FunctionalArea = DeviceManagement
			case "owner":
				p.hello.Area = DeviceManagement
			case "name":
				pod = "other"
			case "uid":
				uid = "other"
			case "node":
				node = ""
			case "port":
				ms.InstanceConfiguration.Infrastructure.Nats.Port = 4223
			}
			pin, err := p.PinPublisher(t.Context(), ms, pod, uid, node)
			require.Empty(t, pin)
			if fault == "missing projection" {
				require.ErrorIs(t, err, errProjection)
			} else {
				require.ErrorIs(t, err, ErrOwnerProof)
			}
		})
	}
}

func TestPublisherEndIsItsOwn(t *testing.T) {
	second := time.Date(2026, 1, 1, 0, 0, 5, 0, time.UTC)
	for started, own := range map[time.Time]map[time.Duration]bool{
		// The previous container ended in this second or before it, and its fraction is dropped.
		second:                             {-time.Second: false, 0: false, time.Second: true},
		second.Add(900 * time.Millisecond): {0: false, time.Second: true},
	} {
		p := PublisherIdentity{NodeUID: "node", ContainerID: "c", ContainerStartedAt: second, ProcessStartedAt: started}
		for after, want := range own {
			require.Equal(t, want, p.Ended(second.Add(after)), "started %s, ended %s later", started, after)
		}
		p.ProcessStartedAt = time.Time{}
		require.False(t, p.Complete())
		require.False(t, p.Ended(second.Add(time.Hour)), "no start, no comparison")
	}
}
