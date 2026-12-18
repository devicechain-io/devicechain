// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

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
