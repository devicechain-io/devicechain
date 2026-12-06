// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package evidencekeys

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/test/secretstest"
)

func TestPostgresReplicasProvisionAndRotateOnce(t *testing.T) {
	_, stores := secretstest.Stores(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	replicas := [2]*Keyring{New(stores[0]), New(stores[1])}
	acrossReplicas := func(op func(*Keyring) (string, error)) [2]string {
		t.Helper()
		var outcomes [2]string
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, replica := range replicas {
			wg.Go(func() {
				<-start
				value, err := op(replica)
				if err != nil {
					t.Error(err)
				}
				outcomes[i] = value
			})
		}
		close(start)
		wg.Wait()
		if outcomes[0] == "" || outcomes[0] != outcomes[1] {
			t.Fatalf("replica outcomes differ: %v", outcomes)
		}
		return outcomes
	}
	issuer := acrossReplicas(func(k *Keyring) (string, error) { return k.Initialize(ctx) })[0]
	kid := acrossReplicas(func(k *Keyring) (string, error) { return k.Prepare(ctx) })[0]
	acrossReplicas(func(k *Keyring) (string, error) { return kid, k.Activate(ctx, kid) })
	final, err := New(stores[0]).read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if final.IssuerID != issuer || len(final.Keys) != 2 ||
		final.Keys[0].State != retired || final.Keys[1].State != active {
		t.Fatalf("wrong committed rotation: %+v", final)
	}
	if _, err := stores[1].Resolve(ctx, seedRef(final.Keys[0].KeyID)); !errors.Is(err, secrets.ErrSecretNotFound) {
		t.Fatalf("retired seed is still available: %v", err)
	}
}
