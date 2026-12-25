// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"gorm.io/gorm"
)

const (
	// A failed key waits at most this many ticks behind healthy ones before it goes first once.
	failedTurnWait = 4
	// A failure this old says nothing about the key any more.
	failedTurnMemory = int(time.Minute / dispatchFloorInterval)
)

// tenantPass advances a shard's cursor over the completed prefix of each
// page, including failed turns and those owned by a peer. Resume a turn
// cut short by the pass deadline unless it was first: that tenant already
// had the whole pass. Thus even a pass of all stalls advances at least once.
type tenantPass struct {
	after    *string
	advanced bool
}

func (p *tenantPass) advance(page []string, over int) {
	if !p.advanced {
		over = max(over, 1)
	}
	if over > 0 {
		*p.after = page[over-1]
		p.advanced = true
	}
}

// failedTurns remembers failed questions within a tenant. Tenant order
// itself depends only on the shard cursor, never on this expiring history.
type failedTurns struct {
	tick int
	at   map[string]int
}

func (f *failedTurns) next() {
	f.tick++
	maps.DeleteFunc(f.at, func(_ string, at int) bool { return f.tick-at > failedTurnMemory })
}

// rank gives each key its place. Equal places keep the caller's order. A failed key goes
// behind every other, the longest waiting first. One that the others have left no time for
// goes to the front, one a tick, so that it cannot wait for ever either.
func (f *failedTurns) rank(keys []string) func(a, b string) int {
	longest := ""
	for _, key := range keys {
		if at := f.at[key]; at != 0 && (longest == "" || at < f.at[longest]) {
			longest = key
		}
	}
	waited := longest != "" && f.tick-f.at[longest] > failedTurnWait
	place := func(key string) int {
		if waited && key == longest {
			return -1
		}
		return f.at[key]
	}
	return func(a, b string) int { return cmp.Compare(place(a), place(b)) }
}

// record keeps a failure for the rest of its tick: a tenant has one turn for each page.
func (f *failedTurns) record(key string, failed bool) {
	if failed {
		if f.at == nil {
			f.at = make(map[string]int)
		}
		f.at[key] = f.tick
	} else if !f.failedNow(key) {
		delete(f.at, key)
	}
}

func (f *failedTurns) failedNow(key string) bool {
	at, found := f.at[key]
	return found && at == f.tick
}

// claimDispatchKeys returns the keys that this replica may work on until tx ends. The claims
// are advisory locks that are only ever tried, so they block no writer and no purge.
// The keys are the only rows of the scan. A filter next to the lock would not do: PostgreSQL
// may evaluate the lock first, and would then claim rows that were not asked for.
// A frozen replica holds its claims until PostgreSQL ends its idle transaction. The server's
// own limit of a minute is far longer than evidence lasts, so a claim has one tick.
func claimDispatchKeys(tx *gorm.DB, namespace string, keys []string) ([]string, error) {
	if tx.Dialector.Name() != "postgres" {
		return keys, nil
	}
	if err := tx.Exec("SET LOCAL idle_in_transaction_session_timeout = '1s'").Error; err != nil {
		return nil, err
	}
	list, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	var claimed []string
	if err := tx.Raw(`SELECT key FROM json_array_elements_text(CAST(? AS json)) AS asked(key)
		WHERE pg_try_advisory_xact_lock(hashtextextended(CAST(? AS text) || key, 0))`,
		string(list), namespace).Scan(&claimed).Error; err != nil {
		return nil, err
	}
	// The scan promises no order. Keep the caller's.
	return slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return !slices.Contains(claimed, key) }), nil
}
