// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package bootstrap

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cred "github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

func TestEnrollmentPrivateFiles(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	temp := filepath.Join(dir, "temporary")
	require.NoError(t, os.WriteFile(temp, []byte(rand.Text()), 0600))
	require.Nil(t, openEnrollmentFile(temp, true))
	o := ProviderEnrollment{TemporaryFile: temp}
	ui := enrollmentUI{terminal: io.Discard}
	for _, name := range []string{"seed", "recovery"} {
		o.SeedFile, o.RecoveryFile = "", ""
		if name == "seed" {
			o.SeedFile = temp
		} else {
			o.RecoveryFile = temp
		}
		require.ErrorIs(t, o.enroll(t.Context(), enrollmentClient{}, ui), errEnrollFiles)
	}
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(temp, link))
	require.Nil(t, openEnrollmentFile(link, true))
	require.Nil(t, openEnrollmentFile(link, false))
	alias := filepath.Join(dir, "alias")
	require.NoError(t, os.Symlink(dir, alias))
	require.Nil(t, openEnrollmentFile(filepath.Join(alias, "new"), true))
	require.NoError(t, os.Chmod(temp, 0644))
	require.Nil(t, openEnrollmentFile(temp, false))
	require.NoError(t, os.Chmod(temp, 0600))
	require.NoError(t, os.Link(temp, filepath.Join(dir, "hard")))
	require.Nil(t, openEnrollmentFile(temp, false))
}

func TestEnrollmentConfirm(t *testing.T) {
	op, handler, temp := enrollmentHandler(t)
	c := testEnrollmentClient(t, handler)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	o := ProviderEnrollment{Subject: op.First, TemporaryFile: filepath.Join(dir, "temp"),
		SeedFile: filepath.Join(dir, "seed"), RecoveryFile: filepath.Join(dir, "recovery")}
	require.NoError(t, os.WriteFile(o.TemporaryFile, []byte(temp+"\r\n"), 0400))
	var terminal bytes.Buffer
	password := rand.Text()
	step := 0
	ui := enrollmentUI{terminal: &terminal, read: func() ([]byte, error) {
		step++
		if step < 3 {
			return []byte(password), nil
		}
		key, err := os.ReadFile(o.SeedFile)
		require.NoError(t, err)
		seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimSpace(string(key)))
		require.NoError(t, err)
		return []byte(cred.GenerateTOTP(seed, time.Now())), nil
	}}
	require.NoError(t, o.enroll(t.Context(), c, ui))
	require.Equal(t, 3, step)
	require.NotContains(t, terminal.String(), password)
	require.NotContains(t, terminal.String(), temp)
	for path, count := range map[string]int{o.SeedFile: 1, o.RecoveryFile: identity.MfaRecoveryCodeCount} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0600), info.Mode().Perm())
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		values := strings.Fields(string(raw))
		require.Len(t, values, count)
		for _, v := range values {
			require.NotContains(t, terminal.String(), v)
		}
	}
	require.NoError(t, op.Resolve(t.Context(), op.First, true, true, func(string) error { return nil }))
}
