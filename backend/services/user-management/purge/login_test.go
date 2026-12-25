// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Every broken projection stops the start. None falls back to the service's own login.
func TestOpenLoginRefusesAMissingOrForeignLogin(t *testing.T) {
	db := &rdb.RdbManager{Microservice: &core.Microservice{InstanceId: "acme", FunctionalArea: "user-management"}}
	for name, env := range map[string]map[string]string{
		"neither":          {},
		"no password":      {EnvLoginUser: "acme_tenant-purge"},
		"no user":          {EnvLoginPassword: "pw"},
		"the shared login": {EnvLoginUser: "acme", EnvLoginPassword: "pw"},
		"another instance": {EnvLoginUser: "other_tenant-purge", EnvLoginPassword: "pw"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := OpenLogin(db, func(k string) string { return env[k] })
			require.ErrorContains(t, err, "Refusing to start")
			require.Nil(t, got)
		})
	}
}
