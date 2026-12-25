// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestFenceLoginsAreProvisionedOutsidePodValues(t *testing.T) {
	st := &State{Instance: "pg", InstanceUID: "fence-test-uid", EnabledAreas: []string{"user-management"}}
	serving, err := instanceConnectionNeed(st)
	require.NoError(t, err)
	provisioned, err := relationalProvisioningNeed(st)
	require.NoError(t, err)
	require.Equal(t, serving.total()+3+tenantPurgeConnections, provisioned.total())
	require.NotContains(t, provisioned.Areas, areaLimit{Area: rolloutfence.OwnerRoleKey, Limit: 1})
	require.Contains(t, provisioned.Areas, areaLimit{Area: rolloutfence.OperatorLoginKey, Limit: 2})
	require.Contains(t, provisioned.Areas, areaLimit{Area: rolloutfence.RegistrarLoginKey, Limit: 1})
	require.Contains(t, provisioned.Areas, areaLimit{Area: tenantPurgeLogin, Limit: tenantPurgeConnections})
	typed := fake.NewSimpleClientset()
	_, err = ensureAreaDatabaseSecrets(t.Context(), typed, st, provisioned.Areas)
	require.NoError(t, err)
	secrets := typed.CoreV1().Secrets(InstanceNamespace(st.Instance))
	_, err = secrets.Get(t.Context(), areaDatabaseSecretName(st.Instance, rolloutfence.OwnerRoleKey), metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "%v", err)

	secretValues := areaDatabaseSecretValues(st)
	for _, key := range []string{rolloutfence.OwnerRoleKey, rolloutfence.OperatorLoginKey, rolloutfence.RegistrarLoginKey, tenantPurgeLogin} {
		if key != tenantPurgeLogin {
			require.NotContains(t, secretValues, key)
		}
		require.NoError(t, validateAreaRoleName(st.Instance, key))
		require.NoError(t, validateAreaRoleName(strings.Repeat("a", maxInstanceNameLen), key))
		name := rolloutfence.LoginRoleName(st.Instance, key)
		require.Contains(t, areaLoginNames(st.Instance), name)
		require.Equal(t, st.Instance, instanceOfLogin(name))
	}
}
