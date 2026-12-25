// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A shared /home is often 0711: the user can enter it and not list it.
func TestEnrollmentFileBelowAnUnlistableDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home := filepath.Join(root, "shared", "home")
	require.NoError(t, os.MkdirAll(home, 0700))
	file := filepath.Join(home, "temporary")
	require.NoError(t, os.WriteFile(file, []byte(rand.Text()), 0600))
	shared := filepath.Dir(home)
	require.NoError(t, os.Chmod(shared, 0100))
	t.Cleanup(func() { _ = os.Chmod(shared, 0700) })
	if d, err := os.Open(shared); err == nil {
		d.Close()
		t.Skip("this user can list any directory")
	}
	f := openEnrollmentFile(file, false)
	require.NotNil(t, f)
	require.NoError(t, f.Close())
}
