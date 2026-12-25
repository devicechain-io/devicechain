// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

const (
	pullTTL = 15 * time.Second
	// pullCacheMax bounds the cache. When it is reached it is dropped whole, which costs one
	// burst of questions and needs no eviction order.
	pullCacheMax = 20000
	// pullChunk bounds how many devices one question names; device-management refuses more
	// than 2000.
	pullChunk = 500
)

// deviceAnswers asks device-management one question about many devices, in chunks, and
// remembers every answer for pullTTL, keyed by tenant and device. The delivery sweep asks about
// every device of every batch, and these facts change only when an operator edits them.
type deviceAnswers[V any] struct {
	now   func() time.Time
	mu    sync.Mutex
	known map[deviceKey]deviceAnswer[V]
}

type deviceKey struct{ tenant, device string }

type deviceAnswer[V any] struct {
	value   V
	expires time.Time
}

func newDeviceAnswers[V any]() deviceAnswers[V] {
	return deviceAnswers[V]{now: time.Now, known: make(map[deviceKey]deviceAnswer[V])}
}

// remember stores one answer.
func (a *deviceAnswers[V]) remember(tenant, device string, value V) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.known[deviceKey{tenant, device}] = deviceAnswer[V]{value: value, expires: a.now().Add(pullTTL)}
}

// lookup answers for every device, or for those decided before the first failed chunk, together
// with its error. ask returns what it was told; a device it leaves out has the zero answer.
func (a *deviceAnswers[V]) lookup(ctx context.Context, devices []string,
	ask func(ctx context.Context, tenant string, chunk []string) (map[string]V, error)) (map[string]V, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("verify: no tenant in context")
	}
	out := make(map[string]V, len(devices))
	var missing []string
	now := a.now()
	a.mu.Lock()
	for _, d := range devices {
		if hit, found := a.known[deviceKey{tenant, d}]; found && now.Before(hit.expires) {
			out[d] = hit.value
			continue
		}
		missing = append(missing, d)
	}
	a.mu.Unlock()
	for start := 0; start < len(missing); start += pullChunk {
		chunk := missing[start:min(start+pullChunk, len(missing))]
		told, err := ask(ctx, tenant, chunk)
		if err != nil {
			return out, err
		}
		a.mu.Lock()
		if len(a.known)+len(chunk) > pullCacheMax {
			a.known = make(map[deviceKey]deviceAnswer[V])
		}
		for _, d := range chunk {
			a.known[deviceKey{tenant, d}] = deviceAnswer[V]{value: told[d], expires: now.Add(pullTTL)}
			out[d] = told[d]
		}
		a.mu.Unlock()
	}
	return out, nil
}
