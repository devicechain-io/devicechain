// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestReleaseNoteAnchorIsRegisteredAndRendered(t *testing.T) {
	source, err := os.ReadFile("../../../docs/src/theme/MDXComponents/index.tsx")
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		name, pattern string
	}{
		{"use the Docusaurus broken-link collector", `import\s+useBrokenLinks\s+from\s+['"]@docusaurus/useBrokenLinks['"]`},
		{"register the fragment and render the same empty target", `(?s)function\s+ReleaseNoteAnchor\b.*?\{\s*(?://[^\n]*\n\s*)*useBrokenLinks\(\)\.collectAnchor\(id\)\s*;?\s*return\s+<span\s+id=\{id\}\s*/>\s*;?\s*\}`},
		{"extend the default MDX component scope", `export\s+default\s+\{\s*\.\.\.MDXComponents\s*,\s*ReleaseNoteAnchor\s*,?\s*\}`},
	} {
		if !regexp.MustCompile(check.pattern).Match(source) {
			t.Errorf("ReleaseNoteAnchor must %s", check.name)
		}
	}
}

func TestDocsBuildUsesTheColdBuildHeap(t *testing.T) {
	source, err := os.ReadFile("../../../docs/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Scripts map[string]string
	}
	if err := json.Unmarshal(source, &manifest); err != nil {
		t.Fatal(err)
	}
	heap := 0
	for _, f := range strings.Fields(manifest.Scripts["build"]) {
		if v, ok := strings.CutPrefix(f, "--max-old-space-size="); ok {
			heap, _ = strconv.Atoi(v)
		}
	}
	if heap < 6144 {
		t.Fatalf("docs build must configure at least a 6 GiB Node heap, got %q", manifest.Scripts["build"])
	}
}
