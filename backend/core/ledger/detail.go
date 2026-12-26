// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"strings"
	"unicode/utf8"
)

// MaxDetailBytes is the most of another party's words an operation line keeps.
const MaxDetailBytes = 512

// TruncateDetail cuts s to MaxDetailBytes on a character boundary. The service that reports a detail
// cuts it too, so that a page of long device errors stays inside one response.
func TruncateDetail(s string) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= MaxDetailBytes {
		return s
	}
	end := MaxDetailBytes
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
