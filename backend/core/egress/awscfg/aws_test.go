// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package awscfg

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/egress"
)

func TestAWSExplicitCredentials(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "ambient")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret")
	cfg, _ := New(egress.NewGuard(nil), "region", "explicit", "secret", nil, 8)
	cred, err := cfg.Credentials.Retrieve(t.Context())
	require.NoError(t, err)
	require.Equal(t, "explicit", cred.AccessKeyID)
	require.Equal(t, "secret", cred.SecretAccessKey)
	require.Empty(t, cred.SessionToken)
}
