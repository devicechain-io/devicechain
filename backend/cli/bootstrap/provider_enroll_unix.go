// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package bootstrap

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Walk the directories by descriptor. Lstat followed by Open would permit
// a link swap, and O_NOFOLLOW on just the final name misses linked parents.
func openEnrollmentFile(path string, create bool) *os.File {
	dir, name := filepath.Split(path)
	start := "."
	if filepath.IsAbs(path) {
		start = "/"
	}
	const directory = unix.O_DIRECTORY | enrollmentSearch | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(start, directory, 0)
	if err != nil {
		return nil
	}
	for part := range strings.SplitSeq(dir, "/") {
		if part == "" || part == "." {
			continue
		}
		next, err := unix.Openat(fd, part, directory, 0)
		unix.Close(fd)
		if err != nil {
			return nil
		}
		fd = next
	}
	defer unix.Close(fd)
	flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if create {
		flags |= unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL
	} else {
		flags |= unix.O_RDONLY
	}
	raw, err := unix.Openat(fd, name, flags, 0600)
	if err != nil {
		return nil
	}
	f := os.NewFile(uintptr(raw), path)
	if !privateEnrollmentFile(f) {
		f.Close()
		return nil
	}
	return f
}

func privateEnrollmentFile(f *os.File) bool {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 ||
		st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 && st.Mode&07777 != 0400 {
		return false
	}
	info, err := os.Lstat(f.Name())
	opened, statErr := f.Stat()
	return err == nil && statErr == nil && os.SameFile(info, opened)
}
