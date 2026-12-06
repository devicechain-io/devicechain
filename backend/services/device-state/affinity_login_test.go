// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	mscfg "github.com/devicechain-io/dc-microservice/config"
)

func TestDocLoginRefusesCaseVariantUsernameKeys(t *testing.T) {
	doc := mscfg.DatastoreConfiguration{Configuration: map[string]any{
		"Username": "excluded",
		"username": "legacy",
	}}
	if got := docLogin(doc); got != "" {
		t.Fatalf("ambiguous relational login resolved to %q", got)
	}
	delete(doc.Configuration, "username")
	if got := docLogin(doc); got != "excluded" {
		t.Fatalf("single case-variant key resolved to %q", got)
	}
}
