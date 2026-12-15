// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package deviceidentity validates identity answers from device-management.
//
// # Pattern
//
// Need: a service asks device-management for the ids (and optionally the
// incarnation creation times) of a set of device tokens, and must not act on an
// answer it did not ask for or cannot read.
//
// Helper: [Lookup] with an injected [FetchChunk] that runs the caller's own
// scoped query for one bounded chunk; [ParseID] and [ValidateID] for an id read
// on its own. Lookup refuses a missing list, an empty, duplicate or unrequested
// token, an id that is not a positive signed bigint, and (when asked) a
// malformed createdAt, and returns no partial map on any error.
//
// Replaces: decoding devicesByToken into a pointer-to-slice, a nil check, a
// per-row json.Unmarshal of the id string, strconv.ParseUint with the 0 and
// MaxInt64 range check, and a map keyed by whatever token came back.
//
// Example: command-delivery's verify.DisabledSource.DeviceIncarnations, which
// pages with slices.Chunk and calls Lookup once per chunk.
//
// Not for: deciding that a device was deleted. Lookup only reports what the
// owner answered; a deletion decision keeps its own local predicate (device-state's
// orphan repair requires exact equality and must not become a shared rule). Set
// [Answer.OmittedAreAbsent] only for a source that omits nonexistent devices
// authoritatively; left false, an omission fails the lookup.
package deviceidentity

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

// Identity is a live device incarnation. CreatedAt is populated when requested.
type Identity struct {
	ID        uint64
	CreatedAt time.Time
}

// ValidateID checks the positive range of the backing signed bigint.
func ValidateID(id uint64) error {
	if id == 0 || id > math.MaxInt64 {
		return fmt.Errorf("invalid device id %d", id)
	}
	return nil
}

// ParseID parses a decimal device ID without accepting signs or whitespace.
func ParseID(raw string) (uint64, error) {
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, err
	}
	if err := ValidateID(id); err != nil {
		return 0, err
	}
	return id, nil
}

// Row holds the fields selected by the caller. The ID must be a JSON string.
type Row struct {
	Token     string          `json:"token"`
	ID        json.RawMessage `json:"id"`
	CreatedAt string          `json:"createdAt"`
}

// Answer describes one query result. Only a source that authoritatively
// omits nonexistent devices may set OmittedAreAbsent. A nil list always fails.
type Answer struct {
	Rows             []Row `json:"devicesByToken"`
	OmittedAreAbsent bool  `json:"-"`
}

// FetchChunk performs one caller-scoped query for a bounded set of tokens.
type FetchChunk func(context.Context, []string) (Answer, error)

// Lookup validates a single request chunk. Nothing is returned on error,
// even if earlier rows were valid.
func Lookup(ctx context.Context, tokens []string, fetch FetchChunk, requireCreatedAt bool) (map[string]Identity, error) {
	answer, err := fetch(ctx, tokens)
	if err != nil {
		return nil, err
	}
	if answer.Rows == nil {
		return nil, fmt.Errorf("device-management returned no device identities")
	}
	requested := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		requested[token] = true
	}
	ids := make(map[string]Identity, len(answer.Rows))
	for _, row := range answer.Rows {
		if row.Token == "" || !requested[row.Token] {
			return nil, fmt.Errorf("device-management returned unexpected or duplicate token %q", row.Token)
		}
		delete(requested, row.Token)
		var raw string
		if err := json.Unmarshal(row.ID, &raw); err != nil {
			return nil, fmt.Errorf("device-management returned no valid identity for %q", row.Token)
		}
		id, err := ParseID(raw)
		if err != nil {
			return nil, fmt.Errorf("device-management returned no valid identity for %q", row.Token)
		}
		identity := Identity{ID: id}
		if requireCreatedAt {
			identity.CreatedAt, err = time.Parse(time.RFC3339, row.CreatedAt)
			if err != nil {
				return nil, fmt.Errorf("device-management returned invalid createdAt for %q: %w", row.Token, err)
			}
		}
		ids[row.Token] = identity
	}
	if len(requested) != 0 && !answer.OmittedAreAbsent {
		return nil, fmt.Errorf("device-management omitted %d requested device identities", len(requested))
	}
	return ids, nil
}
