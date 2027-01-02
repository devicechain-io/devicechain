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

// Rotate starts an overlap or replaces a lost, untested current key.
// Return the new value once, after commit.
func (m Manager) Rotate(ctx context.Context, revision int64) (string, error) {
	return m.install(ctx, revision, nil)
}

func (m Manager) install(ctx context.Context, revision int64, destination *Destination) (string, error) {
	key, err := webhooksig.GenerateSecret()
	if err != nil {
		return "", ErrSigning
	}
	operation := "audit_stream_rotate"
	if destination != nil {
		operation = "audit_stream_bind"
	}
	err = m.edit(ctx, revision, operation, destination, func(store secrets.SecretStore, tested bool) error {
		current, previous := webhooksig.KeyNames(signingBase)
		if destination == nil {
			keys, err := signingSlots(ctx, store)
			if err != nil || (len(keys) == 2 && tested) {
				return ErrSigning
			}
			if len(keys) == 1 {
				if err := store.Put(ctx, signingRef(previous), []byte(keys[0])); err != nil {
					return err
				}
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

// RevokePrevious ends the overlap only after the current revision passed a test.
func (m Manager) RevokePrevious(ctx context.Context, revision int64) error {
	return m.edit(ctx, revision, "audit_stream_revoke", nil, func(store secrets.SecretStore, tested bool) error {
		if !tested {
			return ErrSigning
		}
		_, previous := webhooksig.KeyNames(signingBase)
		return store.Delete(ctx, signingRef(previous))
	})
}
