// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix && !linux

package proctree

import "context"

// CanSweep is false here (macOS and the other Unixes): see Options.Sweep, which RunWith
// refuses with ErrSweepUnsupported rather than run unswept.
//
// Why there is no sweep to build: the Linux one rests on a child subreaper and on pidfds.
// Without a subreaper, a descendant that leaves the process group and the session is
// adopted by launchd and is no longer anyone's descendant to find; without pidfds, a pid
// found by its environment can be reused before it is signalled, and the package never
// signals a pid that may have been reused. Both would be needed.
const CanSweep = false

// sweep is never reached here (RunWith refuses Sweep first); it says it could not look.
func sweep(context.Context, string) bool { return false }
