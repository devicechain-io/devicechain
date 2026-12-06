// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStreamRestoreCLIOptIn(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing"))
	for _, tc := range []struct {
		name, enabled, want string
		flags               []string
	}{
		{"off by default", "", "--only object-store", []string{"--apply"}},
		{"stream plan without a blob mount", "1", "--from is required", []string{"--plan"}},
		{"apply requires a local backup", "1", "--from is required", []string{"--apply"}},
		{"foreign", "1", "streams refuse --force-foreign", []string{"--apply", "--force-foreign"}},
		{"overwrite", "1", "streams refuse --overwrite-target", []string{"--apply", "--overwrite-target"}},
		{"caller supplied broker", "1", "streams use the held broker", []string{"--apply", "--nats-url", "nats://localhost:4222"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DCCTL_EXPERIMENTAL_STREAM_RESTORE", tc.enabled)
			cmd := newRestoreCmd()
			cmd.SetArgs(append([]string{"sample", "--only", "streams"}, tc.flags...))
			require.ErrorContains(t, cmd.Execute(), tc.want)
		})
	}
}
