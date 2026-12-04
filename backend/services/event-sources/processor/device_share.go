// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"fmt"
	"math"
	"sync"
	"time"

	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventlimit"
	"github.com/rs/zerolog/log"
)

// DefaultDeviceShareBuckets is the most devices a DeviceShare tracks at once. A device is tracked
// only while one of its buckets is short of full (a full bucket is indistinguishable from none, so
// the sweep drops it), which at any realistic rate means only the devices sending right now: a
// device that sent one message is full again within one share-interval (a couple of milliseconds at
// the platform default). So the cap is reached only by a fleet of this many devices all pressing at
// once on one replica, and it bounds the table at a few tens of megabytes whatever happens.
const DefaultDeviceShareBuckets = 100_000

// deviceShareSweepInterval is how often, at most, the table is scanned for full buckets. The scan
// is linear, so it runs on an admission that finds the interval elapsed, never on every one.
const deviceShareSweepInterval = time.Second

// deviceShareReorderMargin is how far past a backlog bucket's refill time its stream's append time
// must be before the sweep drops it. The message stage reads a stream in append order, but the
// reading stage charges from concurrent decode workers, so a device's next reading charge may carry
// an append time a little older than the latest one charged on its stream.
const deviceShareReorderMargin = time.Second

// deviceShareBacklogIdle is how long, on the WALL clock, a backlog bucket must go uncharged before
// the sweep may drop it, on top of having refilled on its own timeline. A stream's newest charge is
// not a watermark (see DeviceShare), so this is what keeps a device's bucket in place while one of
// its older charges may still be in flight: a decode worker waiting on a plan lookup or a full
// queue. It is far above either bound, and it holds only a device that is draining a backlog.
const deviceShareBacklogIdle = time.Minute

// DefaultDeviceShareGatewayChildren is the most children of ONE gateway a DeviceShare tracks a share
// of their own for at once. A gateway names its children itself and they are verified only later,
// so without a cap one gateway naming new tokens could fill the whole table and leave every new
// device of every tenant metered at its tenant ceiling alone. Past the cap, a further child of that
// gateway is metered on one overflow share for the gateway, never left unmetered.
const DefaultDeviceShareGatewayChildren = 10_000

// deviceShareLogEvery is how often, at most, a share logs the device it shed. The metric counts
// every shed; the log line exists to name one, so an operator can find the device behind a rising
// counter without the metric carrying a device label.
const deviceShareLogEvery = 10 * time.Second

// DeviceShare is a per-(tenant, device) allowance metered IN FRONT OF the tenant's ingest ceiling
// on the platform-broker capture path, so one device cannot spend its whole tenant's allowance.
//
// Without it the tenant bucket is the only meter, and it is shared: a single device sending at
// line rate keeps the bucket empty, and every OTHER device of that tenant then has its captured
// telemetry shed — permanently, since a shed capture message is acked away. With it, a device is
// admitted at most fraction × the tenant's ceiling (rate and burst both), so its overage is shed
// against ITSELF and the rest of the ceiling stays available to the rest of the fleet. A device
// within its share is charged exactly as before, on the tenant bucket.
//
// # The key
//
// The device is the token the capture SUBJECT addresses (deviceFromSubject): broker-authorized for
// a device publishing on its own subject, so a device cannot charge another device's share. For a
// gateway it is the child the authenticated gateway names, so each child has a share of its own,
// and that share is keyed by the GATEWAY AND the child (AllowGatewayN).
//
// 🔴 A GATEWAY'S CHILD IS NOT YET VERIFIED HERE. The broker confines a gateway to its own
// namespace, but which child tokens it may name is checked later, in device-management, after this
// share has charged. Keyed by the child alone, one gateway's traffic naming a child would draw on
// the share of the device of that token wherever it really sends from (directly, or behind another
// gateway). Keyed by (gateway, child), a gateway draws only on shares in its own namespace, which
// the broker did authorize; verifying first would put a device-management round trip in front of
// every gateway message. And because a gateway chooses its children's tokens, the table holds at
// most maxGatewayChildren shares of its own per gateway; a further child is metered on the gateway's
// one overflow share (the key with no device), so one gateway can neither fill the table for every
// other device nor escape its shares by naming new tokens. A message with no device token is not
// metered here (the tenant ceiling still applies).
//
// # The clock
//
// A charge is routed the way the tenant gate routes it (MeterAt). A message no older than the
// share's cover (burst / rate, at most BacklogThreshold) is LIVE: it is charged at now on the
// device's live bucket, which both streams share, so a device spreading its current traffic over
// the capture stream and the message store is held to one allowance. An older message is BACKLOG:
// it is charged on the broker's append time, on a bucket of the stream it was read from. After an
// outage a stream drains a backlog at fetch speed; metered at now that drain would look like every
// device bursting at once, while on the append-time timeline a device within its share is admitted
// in full and one above it is shed by the amount it exceeded.
//
// 🔴 A BACKLOG BUCKET IS PER STREAM, because the streams drain independently. On one stream a
// device's messages arrive in append order; across two they do not, and a mark shared by both
// would be moved to now by one stream's fresh message and then charge the other stream's older
// backlog at that mark, with nothing accrued for the backlog's real spacing, shedding traffic that
// was sent within the share. So no two timelines share a mark, as in core.LagCreditMeter, and the
// price is the one that meter pays: while a stream drains a backlog, the device's live traffic and
// that backlog each have an allowance of their own. That needs a platform lag beyond the cover,
// which a device cannot steer. A bucket's clock never runs backwards (a backwards step is charged
// at the latest time it has seen) and never ahead of now, as core.TenantRateLimiter's does.
//
// # Memory
//
// The table is bounded twice. A bucket that has refilled to full is dropped by the sweep, which
// changes nothing (a new bucket starts full), and a device left with no bucket leaves the table.
// And past maxBuckets a device with no entry is NOT metered here and is counted (onUntracked): it
// falls through to the tenant ceiling, which is exactly the behaviour before this share existed,
// never to unmetered. One gateway holds at most maxGatewayChildren entries for its children (plus
// its overflow share), so no single publisher can push every other new device to that fallback.
//
// 🔴 "Refilled" is judged on the bucket's OWN timeline. A live bucket's is the wall clock. A
// backlog bucket's is its stream's append time, read as the latest append time charged on that
// stream (streamAt) less deviceShareReorderMargin. Judged on the wall clock instead, a drain that
// paused for longer than the refill time would drop an exhausted backlog bucket its own timeline had
// not refilled, and hand the device a fresh burst for the next stretch of a dense backlog.
//
// 🔴 streamAt IS NOT A WATERMARK. It is the newest charge that completed, and charges complete out
// of order: the reading stage charges from concurrent decode workers, one of which may hold an old
// message (a plan lookup, a full queue) while the others charge newer ones, of other devices and
// other tenants. So "refilled on its timeline" cannot prove that none of the device's own older
// charges is still to come, and a bucket dropped on that alone would hand such a late charge a
// fresh burst. A backlog bucket is therefore also kept until it has gone deviceShareBacklogIdle
// uncharged on the wall clock, and the decision to drop it reads only that device's bucket, never
// another device's progress: a late charge within that time meets the bucket exactly as it was.
// What is left is a charge held in flight for longer than that after the device's latest charge,
// which meets a fresh bucket: one burst, for a message the platform held, not one a device can
// cause to be held.
//
// # The residual
//
// A charge is taken from the device's share BEFORE the tenant's ceiling is asked, and is not
// returned when the tenant's ceiling then sheds the message. So while its tenant is over its own
// ceiling a device spends its share on messages that are shed anyway, and may then be shed at its
// share a little sooner than it would otherwise be. That errs towards shedding the device that is
// sending, never towards admitting more than either ceiling allows.
//
// The share is the fraction of the tenant's ceiling as resolved by ceiling, read on every charge,
// so a tier change retunes every device's share with no restart.
type DeviceShare struct {
	fraction float64
	minBurst float64
	ceiling  core.TenantCeilingResolver
	now      func() time.Time

	maxBuckets         int
	maxGatewayChildren int
	onShed             func(tenant, device string)
	onUntracked        func()

	mu      sync.Mutex
	devices map[deviceShareKey]*deviceShareEntry
	// children is, per (tenant, gateway), how many of that gateway's children hold an entry of
	// their own (its overflow entry not counted): what maxGatewayChildren bounds.
	children map[deviceShareKey]int
	// streamAt is, per stream, the latest append time charged on it (never ahead of now): the
	// timeline that stream's backlog buckets refill on, which the sweep reads.
	streamAt  [deviceShareStreams]time.Time
	lastSweep time.Time
	lastLog   time.Time
	unlogged  int
}

// deviceShareKey is a share's owner: a device on its own subject (gateway ""), or a child as one
// gateway names it on its own namespace. A key with a gateway and no device is that gateway's
// overflow share (see maxGatewayChildren); a device on its own subject always has a token.
type deviceShareKey struct{ tenant, gateway, device string }

// A device's buckets: its live bucket, then one backlog bucket per stream (1 + the stream).
const (
	deviceShareLive    = 0
	deviceSharePreview = ingestStreams
	deviceShareStreams = ingestStreams + 1
	deviceShareLanes   = 1 + deviceShareStreams
)

// deviceShareEntry is one device's buckets. A bucket not in use is the zero value.
type deviceShareEntry struct {
	lanes [deviceShareLanes]deviceShareBucket
}

// deviceShareBucket is one token bucket: tokens at mark (the latest time on the bucket's timeline
// it was charged at), and fullAt, the time ON THAT SAME TIMELINE by which it will have refilled if
// nothing charges it again, which is what the sweep reads.
type deviceShareBucket struct {
	used   bool
	tokens float64
	mark   time.Time
	fullAt time.Time
	// chargedAt is the wall time of the bucket's latest charge, admitted or not.
	chargedAt time.Time
}

// DeviceShareOption configures a DeviceShare at construction.
type DeviceShareOption func(*DeviceShare)

// WithDeviceShareClock replaces time.Now, for tests that must not let the wall clock accrue tokens.
func WithDeviceShareClock(now func() time.Time) DeviceShareOption {
	return func(s *DeviceShare) {
		if now != nil {
			s.now = now
		}
	}
}

// WithDeviceShareBuckets replaces DefaultDeviceShareBuckets. A non-positive value is ignored.
func WithDeviceShareBuckets(n int) DeviceShareOption {
	return func(s *DeviceShare) {
		if n > 0 {
			s.maxBuckets = n
		}
	}
}

// WithDeviceShareGatewayChildren replaces DefaultDeviceShareGatewayChildren. A non-positive value
// is ignored.
func WithDeviceShareGatewayChildren(n int) DeviceShareOption {
	return func(s *DeviceShare) {
		if n > 0 {
			s.maxGatewayChildren = n
		}
	}
}

// WithDeviceShareShed is called once per message this share sheds, with the tenant and the device.
// It is where the caller counts the shed; the share itself logs the device at a bounded rate.
func WithDeviceShareShed(f func(tenant, device string)) DeviceShareOption {
	return func(s *DeviceShare) { s.onShed = f }
}

// WithDeviceShareUntracked is called once per charge the share could not track because the table
// was full (the charge falls through to the tenant ceiling).
func WithDeviceShareUntracked(f func()) DeviceShareOption {
	return func(s *DeviceShare) { s.onUntracked = f }
}

// NewDeviceShare builds a share of fraction × the ceiling resolve returns. fraction must be in
// (0, 1); the configuration refuses anything else, and 1 (a device may use its tenant's whole
// ceiling) means no share at all, which the caller expresses by building none. minBurst floors the
// share's burst so the largest single charge the stage makes still fits an idle bucket: 1 for the
// message stage, eventlimit.MaxReadingsPerEvent for the reading stage (see NewReadingDeviceShare).
// An out-of-range fraction or a nil resolver panics: a share that cannot say what a device may
// spend cannot meter one.
func NewDeviceShare(fraction float64, minBurst int, resolve core.TenantCeilingResolver, opts ...DeviceShareOption) *DeviceShare {
	if resolve == nil || math.IsNaN(fraction) || fraction <= 0 || fraction >= 1 {
		panic("processor.NewDeviceShare: a ceiling resolver and a fraction in (0, 1) are required")
	}
	s := &DeviceShare{
		fraction:           fraction,
		minBurst:           float64(max(minBurst, 1)),
		ceiling:            resolve,
		now:                time.Now,
		maxBuckets:         DefaultDeviceShareBuckets,
		maxGatewayChildren: DefaultDeviceShareGatewayChildren,
		devices:            make(map[deviceShareKey]*deviceShareEntry),
		children:           make(map[deviceShareKey]int),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// NewReadingDeviceShare is NewDeviceShare for the reading stage: over a READING ceiling, with the
// burst floored at the most readings one event may carry, so a device's single full event always
// fits its idle share whatever the fraction.
func NewReadingDeviceShare(fraction float64, resolve core.TenantCeilingResolver, opts ...DeviceShareOption) *DeviceShare {
	return NewDeviceShare(fraction, eventlimit.MaxReadingsPerEvent, resolve, opts...)
}

// AllowN reports whether n units the device sent at `when` (the broker append time; zero means
// now), read from stream (StreamCapture or StreamStore), fit its share, and charges them when they
// do. A denied charge spends nothing. A nil share, an empty tenant or device, and a non-positive n
// admit and charge nothing, as does a tenant whose ceiling admits nothing anywhere (the tenant gate
// sheds that on its own). A stream that is not a reader stream is a wiring error and panics.
func (s *DeviceShare) AllowN(tenant, device string, stream int, when time.Time, n int) bool {
	return s.AllowGatewayN(tenant, "", device, stream, when, n)
}

// AllowGatewayN is AllowN for a child a gateway names on its own namespace: the share charged is
// that gateway's child's, never the share of a device of the same token sending directly or behind
// another gateway. An empty gateway is AllowN.
func (s *DeviceShare) AllowGatewayN(tenant, gateway, device string, stream int, when time.Time, n int) bool {
	if s == nil || tenant == "" || device == "" || n <= 0 {
		return true
	}
	if stream < 0 || stream >= deviceShareStreams {
		panic(fmt.Sprintf("processor.DeviceShare.AllowN: %d is not a reader stream", stream))
	}
	c := s.ceiling(tenant)
	rate := c.RatePerSecond * s.fraction
	burst := math.Max(math.Floor(float64(c.Burst)*s.fraction), s.minBurst)

	s.mu.Lock()
	now := s.now()
	if !when.IsZero() {
		// The stream's own timeline advances on every charge read from it, metered or not.
		at := when
		if at.After(now) {
			at = now
		}
		if at.After(s.streamAt[stream]) {
			s.streamAt[stream] = at
		}
	}
	if c.RatePerSecond <= 0 || c.Burst <= 0 {
		s.mu.Unlock()
		return true
	}
	s.sweepLocked(now)
	// Live or backlog, as MeterAt decides it for the tenant: older than the share's cover is backlog.
	lane, at := deviceShareLive, now
	cover := time.Duration(burst / rate * float64(time.Second))
	if cover > BacklogThreshold {
		cover = BacklogThreshold
	}
	if !when.IsZero() && now.Sub(when) > cover {
		lane, at = 1+stream, when
	}
	key := deviceShareKey{tenant, gateway, device}
	e := s.devices[key]
	if e == nil && gateway != "" && s.children[deviceShareKey{tenant: tenant, gateway: gateway}] >= s.maxGatewayChildren {
		// The gateway already holds its cap of children's shares: this child is metered on the
		// gateway's overflow share.
		key = deviceShareKey{tenant: tenant, gateway: gateway}
		e = s.devices[key]
	}
	if e == nil {
		if len(s.devices) >= s.maxBuckets {
			s.mu.Unlock()
			if s.onUntracked != nil {
				s.onUntracked()
			}
			return true
		}
		e = &deviceShareEntry{}
		s.devices[key] = e
		if key.gateway != "" && key.device != "" {
			s.children[deviceShareKey{tenant: tenant, gateway: gateway}]++
		}
	}
	b := &e.lanes[lane]
	if !b.used {
		*b = deviceShareBucket{used: true, tokens: burst, mark: at}
	} else {
		if at.Before(b.mark) {
			at = b.mark
		}
		if elapsed := at.Sub(b.mark).Seconds(); elapsed > 0 {
			b.tokens += elapsed * rate
		}
		b.tokens = math.Min(b.tokens, burst)
		b.mark = at
	}
	ok := b.tokens >= float64(n)
	if ok {
		b.tokens -= float64(n)
	}
	b.fullAt = b.mark.Add(time.Duration((burst - b.tokens) / rate * float64(time.Second)))
	b.chargedAt = now
	var logIt bool
	var suppressed int
	if !ok {
		if now.Sub(s.lastLog) >= deviceShareLogEvery {
			logIt, suppressed = true, s.unlogged
			s.lastLog, s.unlogged = now, 0
		} else {
			s.unlogged++
		}
	}
	s.mu.Unlock()

	if !ok {
		if logIt {
			log.Warn().Str("tenant", tenant).Str("gateway", gateway).Str("device", device).Int("othersShedSinceLastLine", suppressed).
				Float64("shareRatePerSecond", rate).
				Msg("Shed a device's traffic above its share of the tenant's ingest ceiling; the rest of the tenant's devices are unaffected.")
		}
		if s.onShed != nil {
			s.onShed(tenant, device)
		}
	}
	return ok
}

// Tracked is how many devices the share currently holds a bucket for.
func (s *DeviceShare) Tracked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.devices)
}

// sweepLocked drops every bucket that has refilled to full on its own timeline, and every device
// left with none, at most once per sweep interval. The caller must hold s.mu.
func (s *DeviceShare) sweepLocked(now time.Time) {
	if now.Sub(s.lastSweep) < deviceShareSweepInterval {
		return
	}
	s.lastSweep = now
	for k, e := range s.devices {
		inUse := false
		for lane := range e.lanes {
			b := &e.lanes[lane]
			if !b.used {
				continue
			}
			var refilled bool
			if lane == deviceShareLive {
				refilled = !now.Before(b.fullAt)
			} else {
				refilled = s.streamAt[lane-1].Sub(b.fullAt) >= deviceShareReorderMargin &&
					now.Sub(b.chargedAt) >= deviceShareBacklogIdle
			}
			if refilled {
				*b = deviceShareBucket{}
			} else {
				inUse = true
			}
		}
		if !inUse {
			delete(s.devices, k)
			if k.gateway != "" && k.device != "" {
				ns := deviceShareKey{tenant: k.tenant, gateway: k.gateway}
				if s.children[ns] <= 1 {
					delete(s.children, ns)
				} else {
					s.children[ns]--
				}
			}
		}
	}
}

// DeviceShares is the per-device allowance on both stages of the capture path: Messages before
// decode, Readings after it. Either may be nil, and a nil *DeviceShares meters nothing.
type DeviceShares struct {
	Messages *DeviceShare
	Readings *DeviceShare
}

func (d *DeviceShares) allowMessage(tenant, gateway, device string, stream int, when time.Time) bool {
	if d == nil {
		return true
	}
	return d.Messages.AllowGatewayN(tenant, gateway, device, stream, when, 1)
}

func (d *DeviceShares) allowReadings(tenant, gateway, device string, stream int, when time.Time, readings int) bool {
	if d == nil {
		return true
	}
	return d.Readings.AllowGatewayN(tenant, gateway, device, stream, when, readings)
}
