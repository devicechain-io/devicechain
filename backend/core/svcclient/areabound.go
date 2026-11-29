// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"fmt"
	"os"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
)

// areaCredentialDir is where an area-bound area finds its own mint credential. A variable only so a
// test can point it at a temporary directory; nothing else assigns it.
var areaCredentialDir = auth.AreaMintCredentialDir

// areaBoundNearMiss reports the area-bound name that subject is a misspelling of: a subject that is
// NOT an exact area-bound caller but becomes one once lowered and trimmed ("Automation",
// " automation"). Such a subject is neither shape a client knows how to mint for. It is not
// area-bound, so it would mint through the shared secret, and the issuer would then hand out a
// token for an area-bound area's name spelled another way. New and Peers refuse it instead.
func areaBoundNearMiss(subject string) (string, bool) {
	if auth.IsAreaBoundCaller(subject) {
		return "", false
	}
	folded := strings.ToLower(strings.TrimSpace(subject))
	return folded, auth.IsAreaBoundCaller(folded)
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
