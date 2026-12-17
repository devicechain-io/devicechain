// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package cmd

import (
	"os"

	"github.com/devicechain-io/dcctl/internal/installplain"
)

// checkSystem runs the host diagnostics that are meaningful off Linux. The kernel,
// cgroup and WSL checks rely on Linux /proc and statfs semantics and are skipped,
// but disk headroom is not: on Windows and macOS the Docker data root lives inside
// Docker Desktop's VM, so the check is the host volume that holds the VM disk image
// and dcctl's own state, plus whatever Docker itself will report.
func checkSystem(d *doctor, _ string, _ bool) {
	d.section(installplain.SectionSystem)
	d.info("kernel/cgroup/WSL diagnostics skipped on a non-Linux host (they apply to the Linux engine)")
	checkHostDisk(d, hostStatePath(), freeBytes)
	checkDockerDiskUsage(d)
}

// hostStatePath is the directory dcctl keeps its state under (or its home, when
// that does not exist yet), which is also a fair proxy for the volume Docker
// Desktop's disk image sits on.
func hostStatePath() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return dir
	}
	if dir, err := os.UserHomeDir(); err == nil {
		return dir
	}
	return os.TempDir()
}
