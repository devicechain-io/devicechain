// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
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
	refused("issued in the future", boot, evidence, keys, now.Add(-ownerClockSkew-time.Second))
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
