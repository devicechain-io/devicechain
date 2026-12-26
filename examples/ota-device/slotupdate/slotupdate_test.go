// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package slotupdate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"devicechain.io/examples/ota-device/internal/boot"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o755))
}

func image(t *testing.T, root, slot string) string {
	t.Helper()
	b, err := os.ReadFile(boot.ImagePath(root, slot))
	require.NoError(t, err)
	return string(b)
}

func TestSeedSlots(t *testing.T) {
	root, base := t.TempDir(), filepath.Join(t.TempDir(), "agent")
	write(t, base, "v1")
	seed := func(want bool) {
		t.Helper()
		got, err := SeedSlots(root, base)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	confirmed := func() string {
		t.Helper()
		st, _, err := boot.Load(root)
		require.NoError(t, err)
		return st.Confirmed
	}
	seed(true)
	assert.Equal(t, "v1", image(t, root, boot.SlotA))

	// An update that took over is kept across a restart of the same installed program.
	write(t, boot.ImagePath(root, boot.SlotB), "v2")
	require.NoError(t, boot.Save(root, boot.State{Confirmed: boot.SlotB}))
	seed(false)
	assert.Equal(t, boot.SlotB, confirmed())

	// Another program installed by hand wins over the slots, and the update's record stays.
	write(t, filepath.Join(root, "attempt.json"), "{}")
	write(t, base, "v3")
	seed(true)
	assert.Equal(t, boot.SlotA, confirmed())
	assert.Equal(t, "v3", image(t, root, boot.SlotA))
	assert.FileExists(t, filepath.Join(root, "attempt.json"))

	// Slots that cannot be used are made again from the installed program.
	require.NoError(t, os.Remove(boot.ImagePath(root, boot.SlotA)))
	seed(true)
	write(t, boot.StatePath(root), "not json")
	write(t, boot.StatePath(root)+".good", "not json")
	seed(true)
	assert.Equal(t, boot.SlotA, confirmed())
}
