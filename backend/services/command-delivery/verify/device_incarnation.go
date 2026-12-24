// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/unitswap"
)

const enqueueDeviceIdentities = `query($deviceTokens: [String!]!) {
  devicesByToken(tokens: $deviceTokens) { token id }
}`

// Read identities BEFORE validation: ids only grow, so this identity is never newer
// than the device later validation saw. Recreation between reads stamps the OLD id,
// which the deletion floor refuses; that is the safe direction.
func readEnqueueIdentities(ctx context.Context, tokens []string, query func(context.Context, string, map[string]any, any) error) (map[string]uint64, error) {
	var queryErr error
	fetch := func(ctx context.Context, chunk []string) (deviceidentity.Answer, error) {
		out := deviceidentity.Answer{OmittedAreAbsent: true}
		queryErr = query(ctx, enqueueDeviceIdentities, map[string]any{"deviceTokens": chunk}, &out)
		return out, queryErr
	}
	identities, err := deviceidentity.Lookup(ctx, tokens, fetch, false)
	if queryErr != nil {
		return nil, queryErr
	}
	if err != nil {
		return nil, fmt.Errorf("verify: %w", err)
	}
	ids := make(map[string]uint64, len(identities))
	for token, identity := range identities {
		ids[token] = identity.ID
	}
	return ids, nil
}

// commandTargetUnit receives explicit identity fields from the owner snapshot.
type commandTargetUnit struct {
	Tenant     string
	DeviceID   string
	Generation string
	Anchors    []string
	Since      *string
}

func (u *commandTargetUnit) resolve(tenant string) (unitswap.ResolvedUnit, error) {
	if u == nil || u.Tenant != tenant || u.Anchors == nil {
		return unitswap.ResolvedUnit{}, unitswap.ErrUnavailable
	}
	id, err := deviceidentity.ParseID(u.DeviceID)
	if err != nil {
		return unitswap.ResolvedUnit{}, err
	}
	generation, err := strconv.ParseUint(u.Generation, 10, min(strconv.IntSize, 63))
	if err != nil || uint64(uint(id)) != id {
		return unitswap.ResolvedUnit{}, unitswap.ErrUnavailable
	}
	out := unitswap.ResolvedUnit{Tenant: tenant, DeviceID: uint(id), Generation: uint(generation), Anchors: u.Anchors}
	if u.Since != nil {
		if out.Since, err = time.Parse(time.RFC3339Nano, *u.Since); err != nil {
			return unitswap.ResolvedUnit{}, unitswap.ErrUnavailable
		}
	}
	return out, nil
}
