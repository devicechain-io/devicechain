// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"net"
	"time"
)

// Sample is what a driver read for one point of its source. At is when that read completed. A read
// that failed carries Err, and then Value is never looked at.
type Sample struct {
	Point int
	Value float64
	At    time.Time
	Err   error
}

// Emit takes the samples of one round of reading. After an error the driver returns: what could
// not be kept is lost and counted, never offered a second time.
type Emit func(samples []Sample) error

// Driver reads one source until ctx ends or the connection fails. The supervisor runs it again
// after an error, with a growing delay, so a driver has no retry loop of its own.
type Driver func(ctx context.Context, src Source, dial Dial, emit Emit) error

// Dial opens the one connection a worker may have. It takes no address: the site's settings hold
// it, and neither the plan nor the driver can name another.
type Dial func(ctx context.Context) (net.Conn, error)
