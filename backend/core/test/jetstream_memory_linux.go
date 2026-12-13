// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import "syscall"

// memoryStoreRootPath is the memory-backed filesystem a Linux machine mounts for shared
// memory.
const memoryStoreRootPath = "/dev/shm"

// tmpfsMagic is the f_type statfs reports for a tmpfs mount (TMPFS_MAGIC in linux/magic.h).
const tmpfsMagic = 0x01021994

// memoryStoreRoot returns memoryStoreRootPath when it is a tmpfs mount with at least
// memoryStoreMinFree bytes free, and "" otherwise.
func memoryStoreRoot() string {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(memoryStoreRootPath, &fs); err != nil {
		return ""
	}
	if int64(fs.Type) != tmpfsMagic {
		return ""
	}
	if fs.Bavail*uint64(fs.Bsize) < memoryStoreMinFree {
		return ""
	}
	return memoryStoreRootPath
}
