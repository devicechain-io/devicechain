// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/webhooksig"
)

const signingBase = webhooksig.ReservedPrefix + "audit-stream"

func signingRef(name string) secrets.SecretRef {
	return secrets.SecretRef{Scope: secrets.ScopeInstance, Name: name}
}

func signingSlots(ctx context.Context, store secrets.SecretStore) ([]string, error) {
	keys, err := webhooksig.ResolveKeys(ctx, signingBase, func(ctx context.Context, name string) (string, error) {
		value, err := store.Resolve(ctx, signingRef(name))
		return string(value), err
	})
	if err != nil {
		return nil, ErrSigning
	}
	return keys, nil
}

// Rotate starts an overlap. Return the new value once, after commit.
func (m Manager) Rotate(ctx context.Context, revision int64) (string, error) {
	return m.install(ctx, revision, nil)
}

func (m Manager) install(ctx context.Context, revision int64, destination *Destination) (string, error) {
	key, err := webhooksig.GenerateSecret()
	if err != nil {
		return "", ErrSigning
	}
	err = m.edit(ctx, revision, destination, func(store secrets.SecretStore) error {
		current, previous := webhooksig.KeyNames(signingBase)
		if destination == nil {
			keys, err := signingSlots(ctx, store)
			if err != nil || len(keys) != 1 {
				return ErrSigning
			}
			if err := store.Put(ctx, signingRef(previous), []byte(keys[0])); err != nil {
				return err
			}
		} else if err := store.Delete(ctx, signingRef(previous)); err != nil {
			return err
		}
		return store.Put(ctx, signingRef(current), []byte(key))
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

// RevokePrevious ends the overlap, including when the old envelope is unreadable.
func (m Manager) RevokePrevious(ctx context.Context, revision int64) error {
	return m.edit(ctx, revision, nil, func(store secrets.SecretStore) error {
		_, previous := webhooksig.KeyNames(signingBase)
		return store.Delete(ctx, signingRef(previous))
	})
}
