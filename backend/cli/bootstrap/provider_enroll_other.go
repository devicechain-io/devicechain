// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package bootstrap

import "os"

// Windows permission bits cannot attest to the ACL. Keep the terminal
// path available, but never accept file custody without that guarantee.
func protectEnrollment() bool                  { return true }
func openEnrollmentFile(string, bool) *os.File { return nil }
func privateEnrollmentFile(*os.File) bool      { return false }
