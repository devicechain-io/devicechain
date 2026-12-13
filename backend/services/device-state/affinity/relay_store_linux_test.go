// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"os"
	"syscall"
	"testing"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/stretchr/testify/require"
)

// Keep metadata fsyncs (including the R3 placement probe) off the busy CI
// disk. These brokers write only a few records. JetStreamMaxStore accounts
// for the much larger stream reservations even on a small container tmpfs.
func relayStoreDir(t *testing.T) string {
	t.Helper()
	const tmpfsMagic = 0x01021994
	const root = "/dev/shm"
	var fs syscall.Statfs_t
	if syscall.Statfs(root, &fs) == nil && fs.Type == tmpfsMagic && fs.Bavail*uint64(fs.Bsize) >= 32<<20 {
		if dir, err := os.MkdirTemp(root, "relay-"); err == nil {
			t.Cleanup(func() { require.NoError(t, dctest.RemoveJetStreamStoreDir(dir)) })
			return dir
		}
	}
	return dctest.JetStreamStoreDir(t)
}
