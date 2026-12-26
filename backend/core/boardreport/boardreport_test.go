// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package boardreport

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPermissionInputAcceptsOnlyTheCanonicalForm(t *testing.T) {
	id := uuid.NewString()
	if !(PermissionInput{ID: id}).Valid() {
		t.Fatal("an issued id was refused")
	}
	for _, bad := range []string{"", "x", strings.ToUpper("a" + id[1:]), "{" + id + "}", "urn:uuid:" + id, strings.ReplaceAll(id, "-", "")} {
		if (PermissionInput{ID: bad}).Valid() {
			t.Errorf("%q was accepted", bad)
		}
	}
}
