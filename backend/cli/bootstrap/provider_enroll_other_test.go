// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package bootstrap

import (
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// No file is read, created or written where its access list cannot be judged, and nothing is
// sent before that is known: the client here has no connection to use.
func TestEnrollmentRefusesFilesHere(t *testing.T) {
	temporary := filepath.Join(t.TempDir(), "temporary")
	require.NoError(t, os.WriteFile(temporary, []byte(rand.Text()), 0600))
	output := filepath.Join(t.TempDir(), "output")
	ui := enrollmentUI{terminal: io.Discard, read: func() ([]byte, error) { return []byte(rand.Text()), nil }}
	for _, o := range []ProviderEnrollment{{TemporaryFile: temporary}, {SeedFile: output}, {RecoveryFile: output}} {
		require.ErrorIs(t, o.enroll(t.Context(), enrollmentClient{}, ui), errEnrollFiles)
	}
	require.NoFileExists(t, output)
}
