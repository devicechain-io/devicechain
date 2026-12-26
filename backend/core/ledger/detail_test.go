// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateDetail(t *testing.T) {
	for in, want := range map[string]int{"": 0, "short": 5, strings.Repeat("a", 600): 512, "a" + strings.Repeat("\u00e9", 400): 511, "bad\xff": 3} {
		got := TruncateDetail(in)
		if len(got) != want || !utf8.ValidString(got) {
			t.Errorf("TruncateDetail(%.10q) is %d bytes, want %d", in, len(got), want)
		}
	}
}
