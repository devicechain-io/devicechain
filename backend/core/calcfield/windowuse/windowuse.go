// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package windowuse recognises window.avg in the text of a calculated metric's formula. It is
// apart from calcfield so that dcctl can ask without linking the formula compiler.
//
// Pattern-exempt: one question about one formula language, asked by device-management and dcctl.
package windowuse

import "regexp"

var (
	// quoted is what can hold any text: a metric key, a window length or a comment.
	quoted = regexp.MustCompile(`"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|//[^\n]*`)
	call   = regexp.MustCompile(`\bwindow\s*\.\s*avg\s*\(`)
)

// In reports whether the formula calls window.avg. It needs no profile, and it answers for a
// draft that does not compile yet. It never misses a call the compiler accepts.
func In(expression string) bool {
	return call.MatchString(quoted.ReplaceAllString(expression, `""`))
}
