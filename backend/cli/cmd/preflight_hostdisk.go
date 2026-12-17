// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devicechain-io/dcctl/internal/installplain"
)

// A volume query may still be inside the OS after its caller stops waiting.
// Leave one query outstanding at most, including across preflight rechecks.
var hostDiskSlot = make(chan struct{}, 1)

// Thresholds mirror the Linux data-root check: 40Gi is what images plus database
// volumes want. Below it is a warning here (the VM disk is sparse and the host
// volume is only a proxy for it); well below is a failure.
const (
	hostDiskWarnGi = 40
	hostDiskFailGi = 20
)

// checkHostDisk reports free space on the volume holding path. free is a seam so a
// test can present any amount without a disk.
func checkHostDisk(d *doctor, path string, free func(string) (uint64, error)) {
	d.section(installplain.SectionDisk)
	ctx := d.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	type space struct {
		path  string
		bytes uint64
	}
	disk, err := within(ctx, hostCommandTimeout, func(context.Context) (space, error) {
		select {
		case hostDiskSlot <- struct{}{}:
			defer func() { <-hostDiskSlot }()
		default:
			return space{}, errors.New("a previous host disk check is still running")
		}
		probe := path
		for probe != "" {
			if _, err := os.Stat(probe); err == nil {
				break
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				break
			}
			probe = parent
		}
		b, err := free(probe)
		return space{probe, b}, err
	})
	if err != nil {
		d.warn(fmt.Sprintf("could not read free space for %s: %v", path, err), "check free disk space manually; the install needs >= 40Gi for images + database volumes")
		return
	}
	gi := int64(disk.bytes / (1 << 30))
	switch {
	case gi >= hostDiskWarnGi:
		d.pass(fmt.Sprintf("host free on %s: %dGi", disk.path, gi))
	case gi >= hostDiskFailGi:
		d.warn(fmt.Sprintf("host free on %s: %dGi (low)", disk.path, gi),
			"free up space; need >= 40Gi for images + DB volumes (Docker Desktop's disk image grows on this volume)")
	default:
		d.fail(fmt.Sprintf("host free on %s: %dGi (low)", disk.path, gi),
			"free up space; need >= 40Gi for images + DB volumes (Docker Desktop's disk image grows on this volume)")
	}
}
