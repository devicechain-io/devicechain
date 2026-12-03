// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestMQTT5PreviewProvisionsOnlyWhenEnabledAndReusesCredentials(t *testing.T) {
	ctx := t.Context()
	st := &State{Instance: "prod", InstanceUID: "instance-uid", Values: map[string]string{
		"natsCalloutIssuerPublic": "issuer-public",
		"natsCalloutXKeyPublic":   "responder-public",
		"natsCA":                  "broker-ca",
		areaLoginsEnabledValue:    "true",
	}}
	client := fake.NewSimpleClientset()
	orig := lookupDeployedBrokerHashes
	t.Cleanup(func() { lookupDeployedBrokerHashes = orig })
	var deployed natsauth.DeployedHashes
	lookupDeployedBrokerHashes = func(context.Context, string, string, string) natsauth.DeployedHashes {
		return deployed
	}
	require.NoError(t, prepareMQTT5Preview(ctx, client, st))
	require.Empty(t, client.Actions())
	require.NotContains(t, loginsBcryptByUser(st), natsauth.MQTT5FrontendUser)

	dir := t.TempDir()
	readPermissions := func() string {
		t.Helper()
		require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
		raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
		require.NoError(t, err)
		return string(raw)
	}
	require.NotContains(t, readPermissions(), natsauth.MQTT5FrontendUser)

	st.ValuesOverlay = map[string]interface{}{"mqtt5Preview": map[string]interface{}{"enabled": true}}
	require.NoError(t, ValidateValuesOverlay(st.ValuesOverlay))
	require.NoError(t, prepareMQTT5Preview(ctx, client, st))
	require.NoError(t, writeMQTT5PreviewSecret(ctx, client, st))
	settleStringDataLikeAnAPIServer(t, client)
	first := st.mqtt5Preview
	require.NotNil(t, first)
	require.NotEmpty(t, first.login.Password)
	require.NotEmpty(t, first.seed)
	require.Contains(t, readPermissions(), natsauth.MQTT5FrontendUser)
	require.Equal(t, first.login.PasswordBcrypt, loginsBcryptByUser(st)[first.login.User])
	require.Contains(t, strings.Join(infraVars(st), "\n"), natsauth.MQTT5FrontendUser)
	for _, value := range []string{first.login.Password, first.seed} {
		if strings.Contains(strings.Join(infraVars(st), "\n"), value) {
			t.Fatal("secret value passed to OpenTofu")
		}
	}

	deployed.Logins = map[string]string{first.login.User: first.login.PasswordBcrypt}
	st.mqtt5Preview = nil
	require.NoError(t, prepareMQTT5Preview(ctx, client, st))
	if *first != *st.mqtt5Preview {
		t.Fatal("retry replaced a listener credential or its bcrypt hash")
	}

	st.ValuesOverlay = nil
	require.NoError(t, prepareMQTT5Preview(ctx, client, st))
	require.NotContains(t, readPermissions(), natsauth.MQTT5FrontendUser)
	require.NotContains(t, loginsBcryptByUser(st), natsauth.MQTT5FrontendUser)
}

func TestMQTT5PreviewSecretErrorsDoNotExposeCredentials(t *testing.T) {
	const password = "preview-password-sentinel"
	const seed = "preview-seed-sentinel"
	st := &State{Instance: "prod", InstanceUID: "instance-uid",
		ValuesOverlay: map[string]interface{}{"mqtt5Preview": map[string]interface{}{"enabled": true}},
		mqtt5Preview: &mqtt5PreviewCredentials{
			login: natsauth.Login{User: natsauth.MQTT5FrontendUser, Password: password},
			seed:  seed,
		},
	}
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("upstream echoed " + password + " and " + seed)
	})
	var err error
	stdout, stderr := captureStdoutAndStderr(t, func() {
		err = runStreamed("applying infrastructure stack (OpenTofu)", "infrastructure stack", func() error {
			return writeMQTT5PreviewSecret(t.Context(), client, st)
		})
	})
	require.Error(t, err)
	for _, output := range []string{err.Error(), stdout, stderr} {
		if strings.Contains(output, password) || strings.Contains(output, seed) {
			t.Fatal("provisioning leaked a credential into dcctl output")
		}
	}
}
