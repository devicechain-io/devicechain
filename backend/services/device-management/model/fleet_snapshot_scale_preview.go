// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// EnvSnapshotScalePreview is the process opt-in for 100k snapshot bulk changes. It is
// read from the environment, never from the shared configuration document, so a pod of
// an earlier release still parses everything it is given. The chart sets it, together
// with the pod inventory credential the census needs, when fleetSnapshotScalePreview is
// enabled. With it unset (the default) or "false", nothing below runs, the planner stays
// at its legacy cap and snapshot activation stays closed.
const EnvSnapshotScalePreview = "DC_FLEET_SNAPSHOT_SCALE_PREVIEW"

// SnapshotScalePreviewEnabled reads the opt-in. Any value but "", "false" or "true"
// refuses to start, so a typo never decides the question either way.
func SnapshotScalePreviewEnabled(getenv func(string) string) (bool, error) {
	switch getenv(EnvSnapshotScalePreview) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false", EnvSnapshotScalePreview)
	}
}

const (
	// SnapshotScaleCensusPeriod is how often each replica takes the writer census.
	SnapshotScaleCensusPeriod = 5 * time.Second
	// A census must stay clean this long before it activates anything, so a pod that
	// was only just created has time to appear in the inventory.
	snapshotScaleSettle = 30 * time.Second
	// One inventory read may take this long. A slower answer describes a cluster that
	// may already have changed, so it counts as a failed census.
	snapshotScaleReadBound = 2 * time.Second
	// A passed census is good for this long, counted from when its read STARTED, not
	// when it answered. Two clean censuses further apart than this are not one unbroken
	// run: a pod could have come and gone between them, so the settle period restarts.
	// A census that stops running (stuck read, stopped task) withdraws activation by
	// expiry, never by an explicit step.
	snapshotScaleLease = 2 * SnapshotScaleCensusPeriod
)

// SnapshotScalePod is one device-management pod as the census sees it: the pod's UID, the
// image its device-management container was given, the image digest it is actually running
// (empty until the container has started), whether that container was given the opt-in
// and whether the pod has finished for good.
type SnapshotScalePod struct {
	UID      string
	Image    string
	ImageID  string
	OptedIn  bool
	Finished bool
}

// SnapshotScaleInventory lists every device-management pod of the instance, whatever its
// release. main.go supplies one backed by the Kubernetes API.
type SnapshotScaleInventory func(context.Context) ([]SnapshotScalePod, error)

// snapshotScaleCensus opens snapshot activation on an opted-in install once every
// device-management pod runs this replica's own image digest, and has for
// snapshotScaleSettle. A pod of an earlier release cannot carry a snapshot change, so a
// census that sees one, cannot find this replica, or cannot read the inventory keeps
// activation closed.
type snapshotScaleCensus struct {
	self       string
	inventory  SnapshotScaleInventory
	now        func() time.Time
	mu         sync.Mutex
	cleanSince time.Time // start of the first read of the current clean run
	lastClean  time.Time // start of the latest clean read
	// lease holds the deadline and generation together (fleet_snapshot_lease.go).
	// Readers close it once it expires; only observe, under mu, renews or opens it.
	lease snapshotLeaseCell
	// published is the lease this census last stored. When the cell no longer holds
	// it (a reader closed it at expiry), the clean run it extended is over.
	published *snapshotLease
}

// observe judges one census whose read started at started. A failed or slow read, a
// missing self, a pod of another image or digest, a pod without the opt-in, or a pod whose
// digest is not known yet withdraws activation and restarts the settle period. So does a
// gap: a clean read that started more than a lease after the previous one, or one that
// answers after the lease it would renew has already run out.
func (c *snapshotScaleCensus) observe(started time.Time, pods []SnapshotScalePod, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	cur := c.lease.current(now)
	if c.published != nil && cur != c.published {
		// Activation lapsed (or was closed) before this answer arrived. Whatever the
		// answer, a guard taken before the lapse must not come back to life.
		c.closeLocked()
		cur = c.lease.current(now)
	}
	if err != nil || now.Sub(started) > snapshotScaleReadBound || !snapshotScaleClean(c.self, pods) {
		c.closeLocked()
		return
	}
	if !c.lastClean.IsZero() && started.Sub(c.lastClean) > snapshotScaleLease {
		c.closeLocked()
		cur = c.lease.current(now)
	}
	if c.cleanSince.IsZero() {
		c.cleanSince = started
	}
	c.lastClean = started
	if started.Sub(c.cleanSince) < snapshotScaleSettle {
		return
	}
	// Renew only from the very lease judged live above, or open from a closed one, judged
	// again on a fresh clock reading: this goroutine may have stalled since the first.
	at := c.now()
	if at.Sub(started) > snapshotScaleReadBound {
		c.closeLocked()
		return
	}
	if c.published = c.lease.publish(cur, at, started.Add(snapshotScaleLease)); c.published == nil {
		c.closeLocked()
	}
}

func (c *snapshotScaleCensus) closeLocked() {
	c.cleanSince, c.lastClean = time.Time{}, time.Time{}
	c.published = nil
	c.lease.close()
}

func snapshotScaleClean(self string, pods []SnapshotScalePod) bool {
	var own *SnapshotScalePod
	for i := range pods {
		if self != "" && pods[i].UID == self {
			own = &pods[i]
		}
	}
	if own == nil || own.Finished || own.Image == "" || !strings.Contains(own.ImageID, "@sha256:") {
		return false
	}
	for _, p := range pods {
		// A finished pod runs nothing. Every other one, starting, running or terminating,
		// may still write, so it must be this very build, opted in the same way: a pod of
		// the same build without the opt-in counts permits the earlier way.
		if p.Finished {
			continue
		}
		if !p.OptedIn || p.Image != own.Image || p.ImageID != own.ImageID {
			return false
		}
	}
	return true
}

func (c *snapshotScaleCensus) activated() bool {
	_, ok := c.snapshotLease()
	return ok
}

func (c *snapshotScaleCensus) snapshotLease() (snapshotLease, bool) {
	if c == nil {
		return snapshotLease{}, false
	}
	cur := c.lease.current(c.now())
	return *cur, cur.open
}

func (c *snapshotScaleCensus) holdsSnapshotLease(l snapshotLease) bool {
	return c != nil && c.lease.holds(l, c.now())
}

// guard returns a check that stays true only while activation is open in the
// generation it was taken in. A census that closed in between, even one that has
// since reopened, fails it.
func (c *snapshotScaleCensus) guard() func() bool {
	l, ok := c.snapshotLease()
	return func() bool { return ok && c.holdsSnapshotLease(l) }
}

func (c *snapshotScaleCensus) withdraw() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
}

// EnableSnapshotScalePreview installs the census and the scale pacer on an opted-in
// replica. self is this pod's UID. Call it once, before the bulk-change driver is built.
func (api *Api) EnableSnapshotScalePreview(self string, inventory SnapshotScaleInventory) {
	api.snapshotScale = &snapshotScaleCensus{self: self, inventory: inventory, now: time.Now}
	api.fleetDriver.scale = true
}

// SnapshotScalePreview reports whether this replica opted in.
func (api *Api) SnapshotScalePreview() bool { return api != nil && api.snapshotScale != nil }

// RunSnapshotScaleCensus takes one census. It returns the read error so the periodic
// task counts it, after withdrawing activation.
func (api *Api) RunSnapshotScaleCensus(ctx context.Context) error {
	c := api.snapshotScale
	if c == nil || c.inventory == nil {
		return errors.New("snapshot scale census is not enabled")
	}
	started := c.now()
	readCtx, cancel := context.WithTimeout(ctx, snapshotScaleReadBound)
	defer cancel()
	pods, err := c.inventory(readCtx)
	c.observe(started, pods, err)
	return err
}

// WithdrawSnapshotScale closes activation at once, for shutdown.
func (api *Api) WithdrawSnapshotScale() { api.snapshotScale.withdraw() }
