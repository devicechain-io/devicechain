// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
)

// areaCredentialDir is where an area-bound area finds its own mint credential. A variable only so a
// test can point it at a temporary directory; nothing else assigns it.
var areaCredentialDir = auth.AreaMintCredentialDir

// areaBoundNearMiss reports the bound name (auth.IsBoundCaller) that subject is a misspelling of: a
// subject that is NOT an exact bound caller but becomes one once lowered and trimmed ("Automation",
// " fleet-manager"). Such a subject is neither shape a client knows how to mint for. It is not
// bound, so it would mint through the shared secret, and the issuer would then hand out a token for
// a bound caller's name spelled another way. New and Peers refuse it instead.
func areaBoundNearMiss(subject string) (string, bool) {
	if auth.IsBoundCaller(subject) {
		return "", false
	}
	folded := strings.ToLower(strings.TrimSpace(subject))
	return folded, auth.IsBoundCaller(folded)
}

// readAreaCredential reads an area-bound credential, on every mint so a rotated one is used as soon
// as the kubelet updates the mounted file. An error names the PATH and never the content.
func readAreaCredential(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("svcclient: the area-bound mint credential is not readable at %s: %w", path, err)
	}
	c := strings.TrimSpace(string(b))
	if len(c) < auth.MinAreaCredentialLen {
		return "", fmt.Errorf("svcclient: the area-bound mint credential at %s is shorter than %d characters", path, auth.MinAreaCredentialLen)
	}
	return c, nil
}

// ErrNoTenantPlane is returned by Query for a bound service caller, which calls no tenant's plane.
var ErrNoTenantPlane = errors.New("svcclient: a bound service caller has no tenant plane; use Token")

// ErrNotATokenSource is returned by Token for any caller that is not a bound service caller. A peer
// service's token is used only inside Query, which sends it with the tenant it is for; handing it out
// raw would let it travel anywhere.
var ErrNotATokenSource = errors.New("svcclient: only a bound service caller is handed its token")

// Token returns a current service token for a bound service caller (auth.IsBoundServiceCaller), for
// a client of its own that calls an identity-plane operation with no tenant. It is the same cached,
// single-flighted token Query would use, minted at the bound endpoint with the caller's mounted
// credential and refreshed before it expires. Any other caller gets ErrNotATokenSource and nothing
// is minted.
func (c *Client) Token(ctx context.Context) (string, error) {
	if !auth.IsBoundServiceCaller(c.subject) {
		return "", ErrNotATokenSource
	}
	return c.serviceToken(ctx)
}
