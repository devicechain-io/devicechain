// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package occupancy

// TrackedTenants is how many tenants the ledger's directory holds.
func TrackedTenants(l *Ledger) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.tenants)
}

// TenantKey is the store key of a tenant's document.
func TenantKey(name string) string { return tenantKey(name) }

// SetLookedUp installs the hook lock calls between fetching a tenant's entry and locking
// it. Install it before the ledger is shared between goroutines.
func SetLookedUp(l *Ledger, fn func(name string)) { l.lookedUp = fn }
