// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// The coordinator and its stores are both built on the purge's own login. Either one built on
// RdbManager would erase tenants on the service's pool, with nothing at run time to show it.
func TestTheTenantPurgeIsBuiltOnItsOwnLogin(t *testing.T) {
	src, err := os.ReadFile("main.go")
	require.NoError(t, err)
	require.Regexp(t, `purge\.NewCoordinator\(Microservice, newIAMStore\(\), purgeDatabase,\s+purge\.DefaultStores\(purgeDatabase, `, string(src))
	require.Len(t, regexp.MustCompile(`\bpurgeDatabase\b`).FindAll(src, -1), 4,
		"the login is opened, given its closer, handed to the coordinator and its stores, and to nothing else")
}
