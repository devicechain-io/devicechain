// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidencekeys

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/secrets"
)

type memoryStore struct {
	secrets.SecretStore
	mu           sync.Mutex
	rows         map[secrets.SecretRef][]byte
	failRegistry bool
}

type memoryTx struct {
	secrets.SecretStore
	rows         map[secrets.SecretRef][]byte
	failRegistry bool
}

func (s *memoryStore) WithLock(_ context.Context, tenant, key string, fn func(secrets.SecretStore) error) error {
	if tenant != "" || key != "bulk-change-evidence" {
		return errors.New("wrong lock namespace")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx := &memoryTx{rows: maps.Clone(s.rows), failRegistry: s.failRegistry}
	if err := fn(tx); err != nil {
		return err
	}
	s.rows = tx.rows
	return nil
}

func (s *memoryTx) Resolve(_ context.Context, ref secrets.SecretRef) ([]byte, error) {
	value, ok := s.rows[ref]
	if !ok {
		return nil, secrets.ErrSecretNotFound
	}
	return bytes.Clone(value), nil
}

func (s *memoryTx) Put(_ context.Context, ref secrets.SecretRef, value []byte) error {
	if s.failRegistry && ref == registryRef {
		return errors.New("registry write failed")
	}
	s.rows[ref] = bytes.Clone(value)
	return nil
}

func (s *memoryTx) Delete(_ context.Context, ref secrets.SecretRef) error {
	delete(s.rows, ref)
	return nil
}

func TestProvisionAndRotateAcrossReplicas(t *testing.T) {
	ctx := context.Background()
	store := &memoryStore{rows: make(map[secrets.SecretRef][]byte)}
	a, b := New(store), New(store)
	if len(store.rows) != 0 {
		t.Fatal("startup provisioned evidence keys")
	}
	var wg sync.WaitGroup
	var first, second []byte
	wg.Go(func() {
		var err error
		first, err = a.TrustBundle(ctx)
		if err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		var err error
		second, err = b.TrustBundle(ctx)
		if err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if !bytes.Equal(first, second) || len(store.rows) != 2 {
		t.Fatalf("replicas did not adopt one issuer and seed, rows=%d", len(store.rows))
	}
	initial, err := a.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := a.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	same, err := b.Prepare(ctx)
	if err != nil || same != pending {
		t.Fatalf("pending key = %q, %v, want %q", same, err, pending)
	}
	published, err := b.TrustBundle(ctx)
	if err != nil || !bytes.Contains(published, []byte(pending)) {
		t.Fatalf("pending key must be published before activation: %v", err)
	}
	if err := b.Activate(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if err := a.Activate(ctx, pending); err != nil {
		t.Fatal(err)
	}
	after, err := New(store).read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.IssuerID != initial.IssuerID || len(after.Keys) != 2 ||
		after.Keys[0].State != retired || after.Keys[1].State != active {
		t.Fatalf("incorrect restored registry: %+v", after)
	}
	if _, present := store.rows[seedRef(initial.Keys[0].KeyID)]; present {
		t.Fatal("retired seed retained")
	}
	if err := a.Revoke(ctx, initial.Keys[0].KeyID); err != nil {
		t.Fatal(err)
	}
	if err := a.Revoke(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if _, present := store.rows[seedRef(pending)]; present {
		t.Fatal("revoked seed retained")
	}
	bundle, err := b.TrustBundle(ctx)
	if err != nil || !bytes.Contains(bundle, []byte(initial.Keys[0].KeyID)) {
		t.Fatalf("revoked public key lost: %v", err)
	}
	if _, err := bulkevidence.ParseTrust(bytes.NewReader(bundle)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sign(ctx, bulkevidence.BodySummary{IssuerID: initial.IssuerID}); err == nil {
		t.Fatal("signing after revoking the active key succeeded")
	}
}

func TestSigningRaceRetiredIntervalAndRevocation(t *testing.T) {
	ctx := context.Background()
	store := &memoryStore{rows: make(map[secrets.SecretRef][]byte)}
	a, b := New(store), New(store)
	issuer, err := a.Issuer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	summary, body, m := pinnedSummary(t, issuer)
	expected := bulkevidence.Expected{IssuerID: issuer, TenantID: m.TenantID, ChangeToken: m.ChangeToken}
	first, err := a.Sign(ctx, summary)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := a.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next, err := b.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var concurrent [8][]byte
	var race sync.WaitGroup
	for i := range concurrent {
		race.Go(func() {
			var err error
			concurrent[i], err = a.Sign(ctx, summary)
			if err != nil {
				t.Error(err)
			}
		})
	}
	race.Go(func() {
		if err := b.Activate(ctx, next); err != nil {
			t.Error(err)
		}
	})
	race.Wait()
	newest, err := b.Sign(ctx, summary)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(trailer []byte) error {
		raw, err := New(store).TrustBundle(ctx)
		if err != nil {
			return err
		}
		trust, err := bulkevidence.ParseTrust(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		_, err = bulkevidence.Verify(io.MultiReader(strings.NewReader(body), bytes.NewReader(trailer)), trust, expected)
		return err
	}
	for _, signed := range append(concurrent[:], first, newest) {
		if err := verify(signed); err != nil {
			t.Fatalf("rotation invalidated an issued signature: %v", err)
		}
	}
	if err := b.Revoke(ctx, initial.Keys[0].KeyID); err != nil {
		t.Fatal(err)
	}
	if err := verify(first); !errors.Is(err, bulkevidence.ErrTrust) {
		t.Fatalf("signature from revoked key: %v", err)
	}
	if err := verify(newest); err != nil {
		t.Fatalf("revocation invalidated a different key: %v", err)
	}
}

func TestRegistryWriteFailureRollsBackSeed(t *testing.T) {
	ctx := context.Background()
	store := &memoryStore{rows: make(map[secrets.SecretRef][]byte), failRegistry: true}
	k := New(store)
	if _, err := k.TrustBundle(ctx); err == nil || len(store.rows) != 0 {
		t.Fatalf("failed provisioning left rows: %d, %v", len(store.rows), err)
	}
	store.failRegistry = false
	r, err := k.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kid, err := k.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store.failRegistry = true
	if err := k.Activate(ctx, kid); err == nil {
		t.Fatal("activation succeeded despite registry failure")
	}
	if _, ok := store.rows[seedRef(r.Keys[0].KeyID)]; !ok {
		t.Fatal("failed rotation deleted the active seed")
	}
}

func TestSigningFailsClosedOnInvalidSeedOrStore(t *testing.T) {
	ctx := context.Background()
	store := &memoryStore{rows: make(map[secrets.SecretRef][]byte)}
	k := New(store)
	r, err := k.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	summary, _, _ := pinnedSummary(t, r.IssuerID)
	ref := seedRef(r.Keys[0].KeyID)
	if _, err := k.Sign(ctx, summary); err != nil {
		t.Fatalf("the positive control must sign: %v", err)
	}
	foreign := summary
	foreign.IssuerID = "another-instance"
	if signature, err := k.Sign(ctx, foreign); err == nil || len(signature) != 0 {
		t.Fatal("a body captured for another issuer was signed")
	}
	// A well-formed seed that is not the registry's key, a short seed, and none.
	for _, seed := range [][]byte{bytes.Repeat([]byte{7}, 32), make([]byte, 16), nil} {
		store.rows[ref] = seed
		if seed == nil {
			delete(store.rows, ref)
		}
		if signature, err := k.Sign(ctx, summary); err == nil || len(signature) != 0 {
			t.Fatal("invalid seed produced a signature")
		}
	}
	if _, err := New(nil).TrustBundle(ctx); err == nil {
		t.Fatal("unavailable store accepted")
	}
}

func TestKeyTimestampAdvancesPastPreviousSignature(t *testing.T) {
	future := timestamp(time.Now().Add(time.Hour))
	r := registry{LastSignedAt: &future}
	if got := r.nextTimestamp(); got <= future {
		t.Fatalf("timestamp %s must advance past %s", got, future)
	}
}

// pinnedSummary rebinds the core package's pinned v1 body to issuer, so a
// signature over it is well-formed and only the key decides the outcome.
func pinnedSummary(t *testing.T, issuer string) (bulkevidence.BodySummary, string, bulkevidence.Manifest) {
	t.Helper()
	vector, err := os.ReadFile("../../../core/bulkevidence/golden_test.go")
	if err != nil {
		t.Fatal(err)
	}
	_, wire, ok := strings.Cut(string(vector), "const goldenBundle = `")
	body, tail, okTrailer := strings.Cut(wire, "{\"manifest\":")
	if !ok || !okTrailer {
		t.Fatal("missing pinned evidence fixture")
	}
	trailer, _, _ := strings.Cut("{\"manifest\":"+tail, "\n")
	var pinned bulkevidence.Trailer
	if err := json.Unmarshal([]byte(trailer), &pinned); err != nil {
		t.Fatal(err)
	}
	body = strings.ReplaceAll(body, "instance-1", issuer)
	m := pinned.Manifest
	summary := bulkevidence.BodySummary{IssuerID: issuer, TenantID: m.TenantID, ChangeToken: m.ChangeToken,
		CapturedAt: m.CapturedAt, Counts: m.Counts, BodyBytes: int64(len(body)), BodySHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))}
	return summary, body, m
}
