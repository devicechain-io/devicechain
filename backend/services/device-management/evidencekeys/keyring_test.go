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
	var firstIssuer, secondIssuer string
	wg.Go(func() {
		var err error
		firstIssuer, err = a.Initialize(ctx)
		if err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		var err error
		secondIssuer, err = b.Initialize(ctx)
		if err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if firstIssuer == "" || firstIssuer != secondIssuer || len(store.rows) != 2 {
		t.Fatalf("replicas did not adopt one issuer and seed, rows=%d", len(store.rows))
	}
	first, err := a.TrustBundle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.TrustBundle(ctx)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("replicas publish different trust: %v", err)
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
	issuer, err := a.Initialize(ctx)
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
	if _, err := k.Initialize(ctx); err == nil || len(store.rows) != 0 {
		t.Fatalf("failed provisioning left rows: %d, %v", len(store.rows), err)
	}
	store.failRegistry = false
	if _, err := k.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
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
	if _, err := k.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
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

// Only Initialize creates an issuer. Every other entry point, the tenant-facing reads
// above all, answers ErrNotInitialized on an empty store and writes nothing.
func TestNothingButInitializeProvisions(t *testing.T) {
	ctx := context.Background()
	store := &memoryStore{rows: make(map[secrets.SecretRef][]byte)}
	k := New(store)
	for name, call := range map[string]func() error{
		"issuer":   func() error { _, err := k.Issuer(ctx); return err },
		"trust":    func() error { _, err := k.TrustBundle(ctx); return err },
		"sign":     func() error { _, err := k.Sign(ctx, bulkevidence.BodySummary{IssuerID: "x"}); return err },
		"prepare":  func() error { _, err := k.Prepare(ctx); return err },
		"activate": func() error { return k.Activate(ctx, "sha256:00") },
		"revoke":   func() error { return k.Revoke(ctx, "sha256:00") },
	} {
		if err := call(); !errors.Is(err, ErrNotInitialized) {
			t.Errorf("%s on an empty store = %v, want ErrNotInitialized", name, err)
		}
		if len(store.rows) != 0 {
			t.Fatalf("%s provisioned %d rows", name, len(store.rows))
		}
	}
	// The positive control: the explicit action does provision, and then the reads work.
	issuer, err := k.Initialize(ctx)
	if err != nil || issuer == "" || len(store.rows) != 2 {
		t.Fatalf("Initialize = %q, %v, rows=%d", issuer, err, len(store.rows))
	}
	if again, err := k.Initialize(ctx); err != nil || again != issuer || len(store.rows) != 2 {
		t.Fatalf("a second Initialize = %q, %v, rows=%d; want the same issuer and no new key", again, err, len(store.rows))
	}
	if got, err := k.Issuer(ctx); err != nil || got != issuer {
		t.Fatalf("Issuer after Initialize = %q, %v", got, err)
	}
}

// A registry that breaks a lifecycle invariant was not written by this code (a restore that
// lost a write, a hand edit). Every reader refuses it, Initialize included, instead of
// publishing trust or signing from it.
func TestAnInvalidRegistryIsRefusedEverywhere(t *testing.T) {
	ctx := context.Background()
	stamp := timestamp(time.Now())
	key := func(kid, state string, activated, retiredAt, revokedAt bool) keyRecord {
		r := keyRecord{publicKey: publicKey{KeyID: kid, PublicKey: "AA"}, State: state, CreatedAt: stamp}
		if activated {
			r.ActivatedAt = &stamp
		}
		if retiredAt {
			r.RetiredAt = &stamp
		}
		if revokedAt {
			r.RevokedAt = &stamp
		}
		return r
	}
	for name, keys := range map[string][]keyRecord{
		"two active":             {key("a", active, true, false, false), key("b", active, true, false, false)},
		"two pending":            {key("a", active, true, false, false), key("b", pending, false, false, false), key("c", pending, false, false, false)},
		"active never activated": {key("a", active, false, false, false)},
		"retired never retired":  {key("a", retired, true, false, false)},
		"revoked never revoked":  {key("a", revoked, true, true, false)},
		"pending already used":   {key("a", pending, true, false, false)},
		"duplicate key ID":       {key("a", active, true, false, false), key("a", retired, true, true, false)},
		"unknown state":          {key("a", "SUSPENDED", true, false, false)},
		"no keys":                {},
	} {
		t.Run(name, func(t *testing.T) {
			store := &memoryStore{rows: make(map[secrets.SecretRef][]byte)}
			tx := &memoryTx{rows: store.rows}
			if err := saveRegistry(ctx, tx, &registry{IssuerID: "issuer", Keys: keys}); err != nil {
				t.Fatal(err)
			}
			k := New(store)
			for call, run := range map[string]func() error{
				"initialize": func() error { _, err := k.Initialize(ctx); return err },
				"issuer":     func() error { _, err := k.Issuer(ctx); return err },
				"trust":      func() error { _, err := k.TrustBundle(ctx); return err },
				"sign":       func() error { _, err := k.Sign(ctx, bulkevidence.BodySummary{IssuerID: "issuer"}); return err },
			} {
				if err := run(); !errors.Is(err, ErrInvalidRegistry) {
					t.Errorf("%s = %v, want ErrInvalidRegistry", call, err)
				}
			}
		})
	}
	// The positive control: the same shape with one active key reads.
	store := &memoryStore{rows: make(map[secrets.SecretRef][]byte)}
	if err := saveRegistry(ctx, &memoryTx{rows: store.rows}, &registry{IssuerID: "issuer",
		Keys: []keyRecord{key("a", active, true, false, false), key("b", retired, true, true, false), key("c", revoked, false, false, true)}}); err != nil {
		t.Fatal(err)
	}
	if issuer, err := New(store).Issuer(ctx); err != nil || issuer != "issuer" {
		t.Fatalf("a valid registry was refused: %q, %v", issuer, err)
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
