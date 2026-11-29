// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"fmt"
	"strings"
)

// MaxWriterBytes bounds a Stamp's writer reference. A stored subject is at most 320 bytes and the
// longest prefix is ten, so a legitimate writer never reaches it.
const MaxWriterBytes = 512

// The writer-reference prefixes, a closed set.
const (
	// WriterPrincipalPrefix names a principal by the sign-in name its token carries.
	WriterPrincipalPrefix = "principal:"
	// WriterServicePrefix names a platform service by its service-token subject.
	WriterServicePrefix = "service:"
	// WriterFleetOpPrefix names the fleet operation whose posting made the write.
	WriterFleetOpPrefix = "fleetop:"
)

// ErrInvalidStamp is wrapped by every Stamp.Validate refusal.
var ErrInvalidStamp = errors.New("invalid origin stamp")

// Stamp is what a writer records beside an effect: the class it arrived under and a reference to
// whoever or whatever wrote it.
type Stamp struct {
	Class  Class
	Writer string
}

// Validate refuses a stamp a writer must not record: the zero stamp, an invalid class, an empty or
// over-long writer, or a writer whose prefix is not in the closed set or that names nothing after
// its prefix. A writer that cannot build a valid stamp fails the write; it never records a guess.
func (s Stamp) Validate() error {
	if s == (Stamp{}) {
		return fmt.Errorf("%w: zero stamp", ErrInvalidStamp)
	}
	if !s.Class.Valid() {
		return fmt.Errorf("%w: class %q is not an origin class", ErrInvalidStamp, s.Class)
	}
	if s.Writer == "" {
		return fmt.Errorf("%w: empty writer", ErrInvalidStamp)
	}
	if len(s.Writer) > MaxWriterBytes {
		return fmt.Errorf("%w: writer is %d bytes, over %d", ErrInvalidStamp, len(s.Writer), MaxWriterBytes)
	}
	for _, p := range []string{WriterPrincipalPrefix, WriterServicePrefix, WriterFleetOpPrefix} {
		if rest, ok := strings.CutPrefix(s.Writer, p); ok {
			if rest == "" {
				return fmt.Errorf("%w: writer %q names nothing", ErrInvalidStamp, s.Writer)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: writer has no known prefix", ErrInvalidStamp)
}
