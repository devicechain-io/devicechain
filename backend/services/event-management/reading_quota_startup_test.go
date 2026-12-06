// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestMountedReplayCeilingRequiresTheCurrentAuthorityDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "acme.json")
	resolve := mountedReplayCeiling(dir)
	acme := core.WithTenant(t.Context(), "acme")
	other := core.WithTenant(t.Context(), "other")
	require.Equal(t, model.ReplayQuotaCeiling{}, resolve(acme, "acme"))
	write := func(body string) { require.NoError(t, os.WriteFile(path, []byte(body), 0600)) }
	write(`{"Version":2,"RatePerSecond":1,"Burst":5}`)
	require.Equal(t, model.ReplayQuotaCeiling{Version: 2, RatePerSecond: 1, Burst: 5}, resolve(acme, "acme"))
	require.Equal(t, model.ReplayQuotaCeiling{}, resolve(other, "acme"))
	write(`{"Version":3,"RatePerSecond":0,"Burst":0}`)
	require.Equal(t, model.ReplayQuotaCeiling{Version: 3}, resolve(acme, "acme"))
	write(`{"RatePerSecond":1,"Burst":5}`)
	require.Equal(t, model.ReplayQuotaCeiling{}, resolve(acme, "acme"))
	require.NoError(t, os.Remove(path))
	require.Equal(t, model.ReplayQuotaCeiling{}, resolve(acme, "acme"))
}
