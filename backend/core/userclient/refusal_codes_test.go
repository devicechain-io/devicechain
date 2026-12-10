// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package userclient

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// servedCodePattern finds a code assigned the ways the services assign one: a Code
// constant or field, or a "code" entry in an extensions map.
var servedCodePattern = regexp.MustCompile(`(Code[A-Za-z]*\s*(string\s*)?=\s*|"code"\s*:\s*|[Cc]ode:\s*)"([A-Z][A-Z0-9]*_[A-Z0-9_]+)"`)

// A code a service starts to emit must be listed, or dcctl prints the generic refusal
// for it. This reads the services' and core's source, which is outside this package:
// run it with -count=1, as CI does.
func TestEveryServedCodeIsKnown(t *testing.T) {
	var missing []string
	seen := map[string]bool{}
	scanned := 0
	for _, root := range []string{"..", filepath.Join("..", "..", "services")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			for _, m := range servedCodePattern.FindAllStringSubmatch(string(src), -1) {
				if code := m[3]; !knownRefusalCodes[code] && !seen[code] {
					seen[code] = true
					missing = append(missing, code+" ("+filepath.ToSlash(path)+")")
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", root, err)
		}
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d files; the scan is not reaching the services", scanned)
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("add these served codes to knownRefusalCodes:\n%s", strings.Join(missing, "\n"))
	}
}
