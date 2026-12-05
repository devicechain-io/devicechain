// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package affinity holds device-state's single-writer projection affinity: the fixed routing of
// a device to a bucket, and the PostgreSQL fence that lets exactly one writer mutate a bucket's
// devices at a time across every replica.
//
// Nothing here is reachable while projection.deviceAffinity is off, which is the default; the
// switch still refuses on at startup until the fenced bucket writers are wired.
package affinity

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/messaging"
)

const (
	// RoutingVersion names the hash, its byte encoding and BucketCount together. Changing any of
	// them moves devices between buckets, so it is a new version with its own drain and cutover,
	// never an edit to this one.
	RoutingVersion = 1
	// BucketCount is the number of buckets in routing v1.
	BucketCount = messaging.ProjectionBucketCount
)

// ErrUnroutable is returned for a tenant or device token that routing v1 does not accept.
var ErrUnroutable = errors.New("affinity: unroutable device key")

// Bucket returns the routing-v1 bucket of (tenant, token): the low four bits of the SHA-256 of
// routingKey, i.e. the final digest byte masked with 0x0F. The tenant comes from the validated
// subject and the token from the admitted member; pod count, writer count, shard group and
// incarnation are deliberately not inputs, so a device's bucket never moves while v1 is in force.
//
// An empty value or one that is not valid UTF-8 is refused rather than hashed: every real key
// has both parts, and a key that does not cannot be routed consistently by a relay and a writer
// that validated it differently.
func Bucket(tenant, token string) (int, error) {
	if tenant == "" || token == "" {
		return 0, fmt.Errorf("%w: tenant and device token must both be set", ErrUnroutable)
	}
	if !utf8.ValidString(tenant) || !utf8.ValidString(token) {
		return 0, fmt.Errorf("%w: tenant and device token must be valid UTF-8", ErrUnroutable)
	}
	sum := sha256.Sum256(routingKey(tenant, token))
	return int(sum[len(sum)-1] & (BucketCount - 1)), nil
}

// routingKey is the exact byte encoding routing v1 hashes: each part's UTF-8 bytes prefixed by
// their length as an unsigned 32-bit big-endian integer. The prefixes keep the boundary between
// tenant and token fixed, so ("ab","c") and ("a","bc") are different keys.
func routingKey(tenant, token string) []byte {
	key := make([]byte, 0, 8+len(tenant)+len(token))
	key = binary.BigEndian.AppendUint32(key, uint32(len(tenant)))
	key = append(key, tenant...)
	key = binary.BigEndian.AppendUint32(key, uint32(len(token)))
	return append(key, token...)
}
