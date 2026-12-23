// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"context"
	"fmt"
	"sync"
)

type Point string

const (
	BeforeReservation Point = "before-reservation"
	AfterReservation  Point = "after-reservation"
	AfterBegin        Point = "after-begin"
	AtWire            Point = "at-wire"
	BeforeSettlement  Point = "before-settlement"
)

// Mark addresses one attempt, including a re-pull of the same command. For
// HTTP the attempt key can identify a poll and its batch.
type Mark struct {
	Site    Site
	Attempt string
	Point   Point
}

// Pause is armed for one mark. Repeated arrivals at the selected mark fail
// the caller even after Release, so an unintended retry cannot pass silently.
type Pause struct {
	mark    Mark
	reached chan struct{}
	release chan struct{}
	arrive  sync.Once
	resume  sync.Once
}

func Arm(mark Mark) (*Pause, error) {
	switch mark.Point {
	case BeforeReservation, AfterReservation, AfterBegin, AtWire, BeforeSettlement:
	default:
		return nil, fmt.Errorf("invalid pause point %q", mark.Point)
	}
	if !mark.Site.valid() || mark.Attempt == "" {
		return nil, fmt.Errorf("invalid pause target %+v", mark)
	}
	return newPause(mark), nil
}

// ArmCheckpoint arms a process-local checkpoint. Use the same point in Hit.
func ArmCheckpoint(point Point) *Pause {
	return newPause(Mark{Point: point})
}

func newPause(mark Mark) *Pause {
	return &Pause{mark: mark, reached: make(chan struct{}), release: make(chan struct{})}
}

// Hit runs inline at the site. The caller must stop on error, including when
// a crash simulation cancels the attempt while it is paused.
func (p *Pause) Hit(ctx context.Context, mark Mark) error {
	if err := ctx.Err(); err != nil || mark != p.mark {
		return err
	}
	arrived := false
	p.arrive.Do(func() {
		arrived = true
		close(p.reached)
	})
	if !arrived {
		return fmt.Errorf("repeated pause arrival at %+v", mark)
	}
	select {
	case <-p.release:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Pause) Wait(ctx context.Context) error {
	select {
	case <-p.reached:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release permits the operation to continue after the controller observed the mark.
func (p *Pause) Release() error {
	select {
	case <-p.reached:
		p.resume.Do(func() { close(p.release) })
		return nil
	default:
		return fmt.Errorf("pause has not reached %+v", p.mark)
	}
}
