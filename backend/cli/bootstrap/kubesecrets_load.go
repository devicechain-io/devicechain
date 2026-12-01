// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

// Like the preflight load gate, this bounds the wait, not the filesystem call.
// A stalled stat/open/read keeps its admission until the worker actually returns;
// retries fail immediately instead of accumulating blocked workers.
type kubeSecretLoader struct {
	slot   chan struct{}
	budget time.Duration
	read   func(*clientcmd.ClientConfigLoadingRules) ([]credential, error)
}

var kubeSecretLoads = kubeSecretLoader{
	slot: make(chan struct{}, 1), budget: 15 * time.Second, read: kubeconfigSecrets,
}

var errKubeSecretLoadBusy = errors.New("a previous kubeconfig credential load is still running")

func (l *kubeSecretLoader) load(ctx context.Context, rules *clientcmd.ClientConfigLoadingRules) ([]credential, error) {
	ctx, cancel := context.WithTimeout(ctx, l.budget)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The worker owns these snapshots even if its caller stops waiting.
	slot, read := l.slot, l.read
	select {
	case slot <- struct{}{}:
	default:
		return nil, errKubeSecretLoadBusy
	}
	type result struct {
		creds []credential
		err   error
	}
	done := make(chan result, 1)
	go func() {
		r := func() result {
			defer func() { <-slot }()
			creds, err := read(rules)
			return result{creds, err}
		}()
		done <- r
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		// A completion racing cancellation must not admit an interrupted install.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return r.creds, r.err
	}
}
