// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
)

const (
	registry = "ghcr.io/devicechain-io"
	release  = "v1.15.0"
	commit   = "0123456789abcdef0123456789abcdef01234567"
)

func digest(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// imagesDir lays out what release.yml hands the generator: ref-<area>/ref.txt as the images job
// recorded it (trailing newline included) and ref-<area>/index.json as read back from ghcr.
func imagesDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, area := range rolloutfence.ReplayManifestAreas() {
		idx, err := json.Marshal(map[string]any{
			"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json",
			"manifests": []any{
				map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "digest": digest(area + "/amd64"),
					"platform": map[string]any{"os": "linux", "architecture": "amd64"}},
				map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "digest": digest(area + "/arm64"),
					"platform": map[string]any{"os": "linux", "architecture": "arm64", "variant": "v8"}},
			},
		})
		require.NoError(t, err)
		sub := filepath.Join(dir, "ref-"+area)
		require.NoError(t, os.MkdirAll(sub, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(sub, "index.json"), idx, 0o644))
		ref := fmt.Sprintf("%s/%s@%s\n", registry, area, rolloutfence.ReplayManifestSHA256(idx))
		require.NoError(t, os.WriteFile(filepath.Join(sub, "ref.txt"), []byte(ref), 0o644))
	}
	return dir
}

func TestGenerateWritesTheManifestAndPrintsItsHash(t *testing.T) {
	dir := imagesDir(t)
	out := filepath.Join(t.TempDir(), "replay-manifest.json")
	var stdout bytes.Buffer
	require.NoError(t, run([]string{"generate", "--release", release, "--commit", commit, "--registry", registry,
		"--platforms", "linux/amd64,linux/arm64", "--images", dir, "--out", out}, &stdout))
	raw, err := os.ReadFile(out)
	require.NoError(t, err)
	m, err := rolloutfence.ParseReplayManifest(raw)
	require.NoError(t, err)
	require.Equal(t, release, m.Release)
	// stdout is the hash alone, which the workflow passes on and the reviewer approves.
	require.Equal(t, rolloutfence.ReplayManifestSHA256(raw)+"\n", stdout.String())
}

func TestGenerateRefusesAMissingArea(t *testing.T) {
	dir := imagesDir(t)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "ref-lwm2m-ingest")))
	out := filepath.Join(t.TempDir(), "replay-manifest.json")
	err := run([]string{"generate", "--release", release, "--commit", commit, "--registry", registry,
		"--platforms", "linux/amd64,linux/arm64", "--images", dir, "--out", out}, &bytes.Buffer{})
	require.ErrorContains(t, err, "lwm2m-ingest")
	require.NoFileExists(t, out)
}

func TestAreasAreTheManifestAreas(t *testing.T) {
	var stdout bytes.Buffer
	require.NoError(t, run([]string{"areas"}, &stdout))
	require.Equal(t, strings.Join(rolloutfence.ReplayManifestAreas(), "\n")+"\n", stdout.String())
}

func TestArgumentRefusals(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "usage"},
		{[]string{"sign"}, "unknown command"},
		{[]string{"generate", "--release", release}, "--commit is required"},
		{[]string{"check", "--manifest", "m"}, "is required"},
		{[]string{"check", "--manifest", "m", "--publication", "p", "--approval", "a", "--trusted-root", "t",
			"--repo", "o/n", "--release", release}, "check does not read --approval"},
		{[]string{"verify", "--manifest", "m", "--publication", "p", "--trusted-root", "t",
			"--repo", "o/n", "--release", release}, "--approval is required"},
		{[]string{"verify", "--manifest", "m", "--publication", "p", "--approval", "a", "--trusted-root", "t",
			"--repo", "o/n", "--release", release, "--publisher", "x"}, "together"},
		{[]string{"trusted-root"}, "--out is required"},
	} {
		err := run(c.args, &bytes.Buffer{})
		require.ErrorContains(t, err, c.want, "%v", c.args)
	}
}
