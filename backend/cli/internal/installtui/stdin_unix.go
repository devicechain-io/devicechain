// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package installtui

import (
	"io"
	"os"
)

// Keep gatedFile a cancelreader.File, including Name. Bubble Tea v2.2 cancels its
// input loop before closing its reader, then opens a second reader to drain pending
// terminal replies. Both waits must be interruptible: on a silent terminal the drain
// would otherwise block Run forever, before the presenter can call stopProgram.
func programFile(g *stdinGate, f *os.File) (io.Reader, error) {
	if err := g.startCancelable(f); err != nil {
		return nil, err
	}
	return gatedFile{g: g, f: f}, nil
}
