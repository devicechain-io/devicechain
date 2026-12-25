// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestParseFleetDBConfigRewritesSimpleProtocol(t *testing.T) {
	const dsn = "postgres://fleet_provider@localhost/fleet?default_query_exec_mode="
	config, err := parseFleetDBConfig(dsn + "simple_protocol")
	require.NoError(t, err)
	require.Equal(t, pgx.QueryExecModeExec, config.DefaultQueryExecMode)

	config, err = parseFleetDBConfig(dsn + "cache_statement")
	require.NoError(t, err)
	require.Equal(t, pgx.QueryExecModeCacheStatement, config.DefaultQueryExecMode)
}

func TestLoadAdoptionKeysWarnsWhenEmpty(t *testing.T) {
	var logs bytes.Buffer
	writer := log.Writer()
	t.Cleanup(func() { log.SetOutput(writer) })
	log.SetOutput(&logs)

	for _, raw := range []string{"", "{}"} {
		t.Setenv("DC_PROVIDER_ADOPTION_KEYS", raw)
		logs.Reset()
		keys, err := loadAdoptionKeys()
		require.NoError(t, err)
		require.Empty(t, keys)
		require.Contains(t, logs.String(), "WARNING: adoption-keys.json is missing or empty")
	}

	t.Setenv("DC_PROVIDER_ADOPTION_KEYS", `{"project-a":"`+strings.Repeat("AB", 32)+`"}`)
	logs.Reset()
	keys, err := loadAdoptionKeys()
	require.NoError(t, err)
	require.Contains(t, keys, "project-a")
	require.Empty(t, logs.String())
}

func TestParseAdoptionKeys(t *testing.T) {
	keys, err := parseAdoptionKeys("")
	require.NoError(t, err, "an overlapping deployment may omit the keys")
	require.Empty(t, keys)
	key := strings.Repeat("AB", 32)
	keys, err = parseAdoptionKeys(`{"project-a":"` + key + `"}`)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"project-a": key}, keys, "the verifier hashes the exact secret spelling")
	for _, raw := range []string{
		`null`,
		`{"project-a":"abcd"}`,
		`{"project-a":"` + key + `x"}`,
		`{" ":"` + key + `"}`,
		`{"project-a":"` + key + `","project-a":"` + key + `"}`,
	} {
		_, err := parseAdoptionKeys(raw)
		require.Error(t, err)
	}
}

func TestStartReadersRejectsInvalidConfigurationAtomically(t *testing.T) {
	const valid = `{"project":"p","clusterId":"a","kubeconfig":"one"}`
	build := func(target clusterReader, _ *runtime.Scheme) (client.Reader, error) {
		if target.Kubeconfig == "bad" {
			return nil, errors.New("invalid kubeconfig")
		}
		return nil, nil
	}
	for name, raw := range map[string]string{
		"null":             `null`,
		"unknown field":    `[{"project":"p","clusterId":"a","kubeconfig":"one","typo":1}]`,
		"duplicate key":    `[{"project":"q","project":"p","clusterId":"a","kubeconfig":"one"}]`,
		"blank project":    `[{"project":" ","clusterId":"a","kubeconfig":"one"}]`,
		"blank cluster":    `[{"project":"p","clusterId":" ","kubeconfig":"one"}]`,
		"blank kubeconfig": `[{"project":"p","clusterId":"a","kubeconfig":" "}]`,
		"missing field":    `[` + valid + `,{"project":"p","clusterId":"b"}]`,
		"bad kubeconfig":   `[` + valid + `,{"project":"p","clusterId":"b","kubeconfig":"bad"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "readers.json")
			require.NoError(t, os.WriteFile(path, []byte(raw), 0600))
			launched := 0
			err := startReaders(path, build, func(clusterReader, client.Reader) { launched++ })
			require.Error(t, err)
			require.Zero(t, launched)
		})
	}

	var launched []clusterReader
	launch := func(target clusterReader, _ client.Reader) { launched = append(launched, target) }
	require.NoError(t, startReaders("", build, launch))
	require.Empty(t, launched)
	path := filepath.Join(t.TempDir(), "readers.json")
	require.NoError(t, os.WriteFile(path, []byte(`[`+valid+`]`), 0600))
	require.NoError(t, startReaders(path, build, launch))
	require.Equal(t, []clusterReader{{Project: "p", ClusterID: "a", Kubeconfig: "one"}}, launched)
}

func TestBootstrapCannotActivateStaticKeyTrust(t *testing.T) {
	t.Setenv("DC_PROVIDER_ISSUER", "https://login.example")
	t.Setenv("DC_PROVIDER_RELEASE", "v2.0.0")
	t.Setenv("DC_PROVIDER_DB_DSN", "postgres://runtime@localhost/fleet")
	t.Setenv("DC_PROVIDER_TLS_CERT", "cert")
	t.Setenv("DC_PROVIDER_TLS_KEY", "key")
	t.Setenv("DC_PROVIDER_AUTH_PUBLIC_KEY", filepath.Join(t.TempDir(), "public.pem"))
	require.NoError(t, os.WriteFile(os.Getenv("DC_PROVIDER_AUTH_PUBLIC_KEY"), []byte("pending-provider-identity"), 0600))
	require.ErrorContains(t, serve(serverRuntime{}), "browser sign-in and key trust")
}

// A console setting without DC_PROVIDER_ORIGIN must not fall back to the
// bearer-only provider: the operator meant to switch the console on.
func TestPartialConsoleConfigurationIsRefused(t *testing.T) {
	for _, name := range []string{"DC_PROVIDER_SESSION_KEY", "DC_PROVIDER_PREVIOUS_KEY", "DC_PROVIDER_STANDING", "DC_PROVIDER_OIDC_CLIENT_ID", "DC_PROVIDER_EXTERNAL_ISSUER", "DC_PROVIDER_EXTERNAL_CLIENT_ID"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "x")
			t.Setenv("DC_PROVIDER_AUTH_PUBLIC_KEY", filepath.Join(t.TempDir(), "absent.pem"))
			_, err := apiValidator()
			require.ErrorContains(t, err, "partial console configuration")
		})
	}
}
