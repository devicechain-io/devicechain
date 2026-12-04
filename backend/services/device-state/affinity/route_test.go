// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

// The vectors were computed outside Go (Python's hashlib and struct, in the lane notes), so the
// test does not check the implementation against itself. A change to any of them is a change to
// routing v1, which moves devices between buckets on a live instance: that is a new routing
// version with its own drain, never an edit here.
func TestRoutingV1Vectors(t *testing.T) {
	for _, v := range []struct {
		tenant, token, encoding string
		bucket                  int
	}{
		{"acme", "dev-1", "0000000461636d65000000056465762d31", 15},
		{"acme", "dev-2", "0000000461636d65000000056465762d32", 11},
		{"t", "d", "00000001740000000164", 9},
		{"ab", "c", "0000000261620000000163", 7},
		{"a", "bc", "0000000161000000026263", 13},
		{"tenant-ü", "设备-7", "0000000974656e616e742dc3bc00000008e8aebee5a4872d37", 4},
	} {
		require.Equal(t, v.encoding, hex.EncodeToString(routingKey(v.tenant, v.token)), "%q/%q", v.tenant, v.token)
		got, err := Bucket(v.tenant, v.token)
		require.NoError(t, err)
		require.Equal(t, v.bucket, got, "%q/%q", v.tenant, v.token)
	}
}

// The length prefixes are what keep a tenant/token boundary from sliding: without them
// ("ab","c") and ("a","bc") are the same bytes, so two different devices could never be told
// apart by the hash, and a tenant could choose tokens that land beside another tenant's.
func TestRoutingKeyKeepsTheBoundary(t *testing.T) {
	require.NotEqual(t, routingKey("ab", "c"), routingKey("a", "bc"))
	require.NotEqual(t, routingKey("acme", ""), routingKey("", "acme"))
}

func TestBucketRefusesWhatCannotBeRouted(t *testing.T) {
	for _, c := range []struct{ tenant, token string }{
		{"", "dev"}, {"acme", ""}, {"acme", "\xff\xfe"}, {"\xc3", "dev"},
	} {
		_, err := Bucket(c.tenant, c.token)
		require.Error(t, err, "%q/%q", c.tenant, c.token)
	}
}

// Every bucket is reachable and none is starved on an ordinary fleet: 10,000 devices over seven
// tenants put between 4% and 8% in each of the 16 buckets (6.25% is even).
func TestBucketSpreadsAFleet(t *testing.T) {
	counts := make([]int, BucketCount)
	for i := 0; i < 10000; i++ {
		b, err := Bucket("tenant-"+itoa(i%7), "dev-"+itoa(i))
		require.NoError(t, err)
		require.GreaterOrEqual(t, b, 0)
		require.Less(t, b, BucketCount)
		counts[b]++
	}
	for b, n := range counts {
		require.Greater(t, n, 400, "bucket %d", b)
		require.Less(t, n, 800, "bucket %d", b)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [20]byte
	n := len(buf)
	for ; i > 0; i /= 10 {
		n--
		buf[n] = byte('0' + i%10)
	}
	return string(buf[n:])
}
