// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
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
