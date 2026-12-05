// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
)

func TestFenceLoginsAreProvisionedOutsidePodValues(t *testing.T) {
	st := &State{Instance: "pg", EnabledAreas: []string{"user-management"}}
	serving, err := instanceConnectionNeed(st)
	require.NoError(t, err)
	provisioned, err := relationalProvisioningNeed(st)
	require.NoError(t, err)
	require.Equal(t, serving.total()+2, provisioned.total())

	secretValues := areaDatabaseSecretValues(st)
	for _, key := range []string{rolloutfence.OwnerLoginKey, rolloutfence.OperatorLoginKey} {
		require.Contains(t, provisioned.Areas, areaLimit{Area: key, Limit: 1})
		require.NotContains(t, secretValues, key)
		require.NoError(t, validateAreaRoleName(st.Instance, key))
		require.NoError(t, validateAreaRoleName(strings.Repeat("a", maxInstanceNameLen), key))
		name := rolloutfence.LoginRoleName(st.Instance, key)
		require.Contains(t, areaLoginNames(st.Instance), name)
		require.Equal(t, st.Instance, instanceOfLogin(name))
	}
}
