// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"strings"
	"testing"
)

func TestSpecV1RejectsSemanticTargets(t *testing.T) {
	src := loadVectors(t).Specs[0].Input
	if _, err := Parse([]byte(src)); err != nil {
		t.Fatalf("existing group vector: %v", err)
	}
	for _, field := range []string{`"inArea":"district-4"`, `"areaToken":"district-4"`, `"selector":"inArea(\"district-4\")"`, `"capability":"lighting:dimLevel"`, `"evidenceDigest":"sha256:deadbeef"`} {
		candidate := strings.Replace(src, `"groupToken"`, field+`,"groupToken"`, 1)
		if candidate == src {
			t.Fatal("expected a group token in the input vector")
		}
		if _, err := Parse([]byte(candidate)); err == nil {
			t.Errorf("spec v1 accepted a group target with %s", field)
		}
	}
}
