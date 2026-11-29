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
// an append time a little older than the latest one charged on its stream. The margin only keeps
// such a charge on its backlog bucket; correctness does not rest on it, since a charge later than
// any margin is metered on the live bucket, never on a fresh burst (see sweptTo).
const deviceShareReorderMargin = time.Second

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
// every gateway message. A message with no device token is not metered here (the tenant ceiling
// still applies).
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
// never to unmetered.
//
// 🔴 "Refilled" is judged on the bucket's OWN timeline. A live bucket's is the wall clock. A
// backlog bucket's is its stream's append time, read as the latest append time charged on that
// stream (streamAt) less deviceShareReorderMargin. Judged on the wall clock instead, a drain that
// paused for longer than the refill time would drop an exhausted backlog bucket its own timeline had
// not refilled, and hand the device a fresh burst for the next stretch of a dense backlog.
//
// 🔴 streamAt IS NOT A WATERMARK. It is the newest charge that completed, and charges complete out
// of order: the reading stage charges from concurrent decode workers, one of which may hold an old
// message (a plan lookup, a full queue) while the others charge newer ones. So the sweep cannot
// prove that no charge older than a dropped bucket's refill time is still to come, and correctness
// does not rest on the margin. The sweep records, per stream, the latest refill time of a backlog
// bucket it dropped (sweptTo). A charge that would START a backlog bucket at an append time before
// that may be one a dropped bucket owed, so it is charged on the device's LIVE bucket instead, at
// now, which the sweep drops only once the wall clock has refilled it. A late charge therefore never
// gets a fresh backlog burst, and the device stays held to the two allowances described under The
// clock. A charge at or after sweptTo is safe on a fresh bucket: any bucket the sweep dropped had
// refilled by then on its own timeline.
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

	maxBuckets  int
	onShed      func(tenant, device string)
	onUntracked func()

	mu      sync.Mutex
	devices map[deviceShareKey]*deviceShareEntry
	// streamAt is, per stream, the latest append time charged on it (never ahead of now): the
	// timeline that stream's backlog buckets refill on, which the sweep reads.
	streamAt [ingestStreams]time.Time
	// sweptTo is, per stream, the latest refill time (fullAt) of a backlog bucket the sweep has
	// dropped: a new backlog bucket started before it may be one the sweep dropped.
	sweptTo   [ingestStreams]time.Time
	lastSweep time.Time
	lastLog   time.Time
	unlogged  int
}

// deviceShareKey is a share's owner: a device on its own subject (gateway ""), or a child as one
// gateway names it on its own namespace.
type deviceShareKey struct{ tenant, gateway, device string }

// A device's buckets: its live bucket, then one backlog bucket per stream (1 + the stream).
const (
	deviceShareLive  = 0
	deviceShareLanes = 1 + ingestStreams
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
		fraction:   fraction,
		minBurst:   float64(max(minBurst, 1)),
		ceiling:    resolve,
		now:        time.Now,
		maxBuckets: DefaultDeviceShareBuckets,
		devices:    make(map[deviceShareKey]*deviceShareEntry),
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
	if stream < 0 || stream >= ingestStreams {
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
	}
	if lane != deviceShareLive && !e.lanes[lane].used && at.Before(s.sweptTo[stream]) {
		// The backlog bucket would start before a refill time the sweep has already dropped, so it
		// may be the bucket dropped: meter the charge on the live bucket, never on a fresh burst.
		lane, at = deviceShareLive, now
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
				refilled = s.streamAt[lane-1].Sub(b.fullAt) >= deviceShareReorderMargin
			}
			if refilled {
				if lane != deviceShareLive && b.fullAt.After(s.sweptTo[lane-1]) {
					s.sweptTo[lane-1] = b.fullAt
				}
				*b = deviceShareBucket{}
			} else {
				inUse = true
			}
		}
		if !inUse {
			delete(s.devices, k)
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
