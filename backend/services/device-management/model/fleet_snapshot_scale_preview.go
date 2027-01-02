// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EnvSnapshotScalePreview is the process opt-in for 100k snapshot bulk changes. It is
// read from the environment, never from the shared configuration document, so a pod of
// an earlier release still parses everything it is given. The chart sets it, together
// with the pod inventory credential the census needs, when fleetSnapshotScalePreview is
// enabled. With it unset (the default) or "false", the planner stays
// at its legacy cap and snapshot activation stays closed.
const EnvSnapshotScalePreview = "DC_FLEET_SNAPSHOT_SCALE_PREVIEW"

// SnapshotScalePreviewEnabled reads the opt-in. Any value but "", "false" or "true"
// refuses to start, so a typo never decides the question either way.
func SnapshotScalePreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, EnvSnapshotScalePreview)
}

// ConfigureFleetStriping controls only new reservations. Enable this only
// after every replica runs this release. Each striped reservation reads the pod
// inventory again before it commits to the format, but a read is not a fence: a
// predecessor pod that starts after it, or a predecessor process that still has
// database access without a pod, is not seen. It would read zero from the
// legacy counters of a striped operation.
func (api *Api) ConfigureFleetStriping(getenv func(string) string) error {
	enabled, err := fleetPreviewEnabled(getenv, "DC_FLEET_STRIPED_ACCOUNTING")
	api.stripeNewPlans = enabled
	return err
}

func fleetPreviewEnabled(getenv func(string) string, key string) (bool, error) {
	switch getenv(key) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false", key)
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
// (empty until the container has started), which previews that container opted into
// and whether the pod has finished for good.
type SnapshotScalePod struct {
	UID       string
	Image     string
	ImageID   string
	OptedIn   bool // snapshot bulk changes
	Buildings bool // building writes
	Finished  bool
}

// SnapshotScaleInventory lists every device-management pod of the instance, whatever its
// release. main.go supplies one backed by the Kubernetes API.
type SnapshotScaleInventory func(context.Context) ([]SnapshotScalePod, error)

// snapshotScaleCensus grants a lease for one preview after every active
// device-management writer has run this replica's image digest with that
// preview enabled for snapshotScaleSettle. Missing or stale evidence fails closed.
type snapshotScaleCensus struct {
	self       string
	buildings  bool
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
	// members is the membership of the clean read that last opened or renewed the
	// lease, in that lease's generation. It only schedules work (fleetScaleMode pins
	// it to a pass); the lease alone grants authority.
	members atomic.Pointer[snapshotScaleMembers]
}

// snapshotScaleMembers is one clean census's participating replicas: the distinct UIDs
// of every pod that is not finished, this replica's own included, sorted. A pod may be
// listed once per writer container; every container was validated before it is folded.
type snapshotScaleMembers struct {
	gen  uint64
	self string
	uids []string
}

func (m *snapshotScaleMembers) ConvergedPods() (string, []string, bool) {
	return m.self, m.uids, true
}

// snapshotScaleMembership folds a clean read into its participating pod UIDs, or nil
// when a pod has no UID: an unusable view leaves selection on the whole wave.
func snapshotScaleMembership(self string, pods []SnapshotScalePod) []string {
	var uids []string
	for _, p := range pods {
		if p.Finished {
			continue
		}
		if p.UID == "" {
			return nil
		}
		uids = append(uids, p.UID)
	}
	slices.Sort(uids)
	uids = slices.Compact(uids)
	if !slices.Contains(uids, self) {
		return nil
	}
	return uids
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
	if err != nil || now.Sub(started) > snapshotScaleReadBound || !c.clean(pods) {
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
	// The membership is built before the final clock reading, so the sort it costs never
	// sits between that reading and the publish it judges.
	uids := snapshotScaleMembership(c.self, pods)
	// Renew only from the very lease judged live above, or open from a closed one, judged
	// again on a fresh clock reading: this goroutine may have stalled since the first.
	at := c.now()
	if at.Sub(started) > snapshotScaleReadBound {
		c.closeLocked()
		return
	}
	// The membership is stored before the lease it belongs to, in the generation
	// publish keeps: a pass that sees the lease open finds its own read's members,
	// and a publish that fails closes into a new generation that ignores them.
	if uids != nil {
		c.members.Store(&snapshotScaleMembers{gen: cur.gen, self: c.self, uids: uids})
	} else {
		c.members.Store(nil)
	}
	if c.published = c.lease.publish(cur, at, started.Add(snapshotScaleLease)); c.published == nil {
		c.closeLocked()
	}
}

// postingMembers returns the membership stored for lease l's generation, or nil.
func (c *snapshotScaleCensus) postingMembers(l snapshotLease) fleetPostingInventory {
	if m := c.members.Load(); m != nil && m.gen == l.gen {
		return m
	}
	return nil
}

func (c *snapshotScaleCensus) closeLocked() {
	c.cleanSince, c.lastClean = time.Time{}, time.Time{}
	c.published = nil
	c.members.Store(nil)
	c.lease.close()
}

func (c *snapshotScaleCensus) clean(pods []SnapshotScalePod) bool {
	var own *SnapshotScalePod
	for i := range pods {
		if c.self != "" && pods[i].UID == c.self {
			own = &pods[i]
		}
	}
	if own == nil || own.Finished || own.Image == "" || !strings.Contains(own.ImageID, "@sha256:") {
		return false
	}
	for _, p := range pods {
		// A finished pod runs nothing. Every other one, starting, running or terminating,
		// may still write, so it must be this build with this preview enabled.
		if p.Finished {
			continue
		}
		optedIn := p.OptedIn
		if c.buildings {
			optedIn = p.Buildings
		}
		if !optedIn || p.Image != own.Image || p.ImageID != own.ImageID {
			return false
		}
	}
	return true
}

// confirm reads the inventory again, now, and reports whether activation still stands
// against it. The lease alone may rest on a read up to snapshotScaleLease old. It never
// opens or renews anything, so it cannot disturb the periodic census; a read that sees
// another build withdraws activation at once. A read that failed decides only the caller:
// a cancelled request must not close activation for everyone.
func (c *snapshotScaleCensus) confirm(ctx context.Context) bool {
	if c == nil || c.inventory == nil {
		return false
	}
	started := c.now()
	readCtx, cancel := context.WithTimeout(ctx, snapshotScaleReadBound)
	defer cancel()
	pods, err := c.inventory(readCtx)
	if err != nil || c.now().Sub(started) > snapshotScaleReadBound {
		return false
	}
	if !c.clean(pods) {
		c.withdraw()
		return false
	}
	return c.activated()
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

// EnableBuildingCensus uses the same inventory and lease rules without
// installing a bulk-change participant or changing the driver's cadence.
func (api *Api) EnableBuildingCensus(self string, inventory SnapshotScaleInventory) {
	api.buildingCensus = &snapshotScaleCensus{self: self, inventory: inventory, now: time.Now, buildings: true}
}

// WriterCensusEnabled controls the periodic task shared by the two previews.
func (api *Api) WriterCensusEnabled() bool {
	return api != nil && (api.snapshotScale != nil || api.buildingCensus != nil)
}

// SnapshotScalePreview reports whether this replica opted in.
func (api *Api) SnapshotScalePreview() bool { return api != nil && api.snapshotScale != nil }

// RunSnapshotScaleCensus takes one census. It returns the read error so the periodic
// task counts it, after withdrawing activation.
func (api *Api) RunSnapshotScaleCensus(ctx context.Context) error {
	// Both consumers use the same Kubernetes read. Keep independent clean
	// runs so a replica opting in to one preview cannot qualify the other.
	c := api.snapshotScale
	if c == nil {
		c = api.buildingCensus
	}
	if c == nil || c.inventory == nil {
		return errors.New("writer census is not enabled")
	}
	started := c.now()
	readCtx, cancel := context.WithTimeout(ctx, snapshotScaleReadBound)
	defer cancel()
	pods, err := c.inventory(readCtx)
	if api.snapshotScale != nil {
		api.snapshotScale.observe(started, pods, err)
	}
	if api.buildingCensus != nil {
		api.buildingCensus.observe(started, pods, err)
	}
	return err
}

// WithdrawSnapshotScale closes activation at once, for shutdown.
func (api *Api) WithdrawSnapshotScale() {
	api.snapshotScale.withdraw()
	api.buildingCensus.withdraw()
}
