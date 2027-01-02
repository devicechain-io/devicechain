// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package diagnostics

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCrashHeader(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values []string
	}{
		{"missing", nil}, {"empty", []string{"Bearer "}}, {"wrong scheme", []string{"Basic fixture"}},
		{"ambiguous", []string{"Bearer fixture", "Bearer other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("PUT", "/?access_token=fixture", nil)
			for _, value := range tc.values {
				r.Header.Add("Authorization", value)
			}
			_, ok := crashBearer(r.Header)
			require.False(t, ok)
		})
	}
	r := httptest.NewRequest("PUT", "/", nil)
	r.Header.Set("Authorization", "Bearer fixture")
	proof, ok := crashBearer(r.Header)
	require.True(t, ok)
	require.Equal(t, "fixture", proof)
}
