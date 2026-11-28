// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"math"
	"sync"
	"time"

	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventlimit"
	"github.com/rs/zerolog/log"
)

// DefaultDeviceShareBuckets is the most devices a DeviceShare tracks at once. A device is tracked
// only while its bucket is short of full (a full bucket is indistinguishable from none, so the
// sweep drops it), which at any realistic rate means only the devices sending right now: a device
// that sent one message is full again within one share-interval (a couple of milliseconds at the
// platform default). So the cap is reached only by a fleet of this many devices all pressing at
// once on one replica, and it bounds the table at a few tens of megabytes whatever happens.
const DefaultDeviceShareBuckets = 100_000

// deviceShareSweepInterval is how often, at most, the table is scanned for full buckets. The scan
// is linear, so it runs on an admission that finds the interval elapsed, never on every one.
const deviceShareSweepInterval = time.Second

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
// a device publishing on its own subject, so a device cannot charge another device's share; for a
// gateway it is the child the authenticated gateway names, so each child has a share of its own.
// A message with no device token is not metered here (the tenant ceiling still applies).
//
// # The clock
//
// A bucket is charged on the broker's append time, never at pod time, for the reason the tenant
// gate is (RateGate): after an outage the capture stream drains a backlog at fetch speed, and
// metered at now that drain would look like every device bursting at once. On the append-time
// timeline a device within its share is admitted in full and one above it is shed by the amount it
// exceeded. The bucket's clock never runs backwards (a backwards step is charged at the latest time
// it has seen) and never ahead of now, as core.TenantRateLimiter's does.
//
// # Memory
//
// The table is bounded twice. A bucket that has refilled to full is dropped by the sweep, which
// changes nothing (a new bucket starts full). And past maxBuckets a device with no bucket is NOT
// metered here and is counted (onUntracked): it falls through to the tenant ceiling, which is
// exactly the behaviour before this share existed, never to unmetered.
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

	mu        sync.Mutex
	buckets   map[deviceShareKey]*deviceShareBucket
	lastSweep time.Time
	lastLog   time.Time
	unlogged  int
}

type deviceShareKey struct{ tenant, device string }

// deviceShareBucket is one device's token bucket: tokens at mark (the latest time on the device's
// timeline it was charged at), and fullAt, the WALL time by which it will have refilled if nothing
// charges it again, which is what the sweep reads.
type deviceShareBucket struct {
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
		buckets:    make(map[deviceShareKey]*deviceShareBucket),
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
// now) fit its share, and charges them when they do. A denied charge spends nothing. A nil share,
// an empty tenant or device, and a non-positive n admit and charge nothing, as does a tenant whose
// ceiling admits nothing anywhere (the tenant gate sheds that on its own).
func (s *DeviceShare) AllowN(tenant, device string, when time.Time, n int) bool {
	if s == nil || tenant == "" || device == "" || n <= 0 {
		return true
	}
	c := s.ceiling(tenant)
	if c.RatePerSecond <= 0 || c.Burst <= 0 {
		return true
	}
	rate := c.RatePerSecond * s.fraction
	burst := math.Max(math.Floor(float64(c.Burst)*s.fraction), s.minBurst)

	s.mu.Lock()
	now := s.now()
	s.sweepLocked(now)
	key := deviceShareKey{tenant, device}
	b := s.buckets[key]
	at := when
	if at.IsZero() {
		at = now
	}
	if b == nil {
		if len(s.buckets) >= s.maxBuckets {
			s.mu.Unlock()
			if s.onUntracked != nil {
				s.onUntracked()
			}
			return true
		}
		if at.After(now) {
			at = now
		}
		b = &deviceShareBucket{tokens: burst, mark: at}
		s.buckets[key] = b
	} else {
		if at.Before(b.mark) {
			at = b.mark
		}
		if at.After(now) {
			at = now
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
	b.fullAt = now.Add(time.Duration((burst - b.tokens) / rate * float64(time.Second)))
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
			log.Warn().Str("tenant", tenant).Str("device", device).Int("othersShedSinceLastLine", suppressed).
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
	return len(s.buckets)
}

// sweepLocked drops every bucket that has refilled to full, at most once per sweep interval. The
// caller must hold s.mu.
func (s *DeviceShare) sweepLocked(now time.Time) {
	if now.Sub(s.lastSweep) < deviceShareSweepInterval {
		return
	}
	s.lastSweep = now
	for k, b := range s.buckets {
		if !now.Before(b.fullAt) {
			delete(s.buckets, k)
		}
	}
}

// DeviceShares is the per-device allowance on both stages of the capture path: Messages before
// decode, Readings after it. Either may be nil, and a nil *DeviceShares meters nothing.
type DeviceShares struct {
	Messages *DeviceShare
	Readings *DeviceShare
}

func (d *DeviceShares) allowMessage(tenant, device string, when time.Time) bool {
	if d == nil {
		return true
	}
	return d.Messages.AllowN(tenant, device, when, 1)
}

func (d *DeviceShares) allowReadings(tenant, device string, when time.Time, readings int) bool {
	if d == nil {
		return true
	}
	return d.Readings.AllowN(tenant, device, when, readings)
}
