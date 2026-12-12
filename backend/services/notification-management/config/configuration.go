// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
)

// MaxDurationSeconds is the largest whole number of seconds a time.Duration can hold;
// a larger value overflows when converted.
const MaxDurationSeconds = int(math.MaxInt64 / int64(time.Second))

// NotificationManagementConfiguration is the typed config for the notification
// service (ADR-017): the alarm→human last mile. The durable consumer over the
// alarm-events envelope (ADR-041) drives delivery; the persisted per-tenant
// notification configuration (channels + their write-only secrets, routing
// policies) is served from RDB. This struct is the ADR-022 decision-1 typed-config
// surface (defaults + fail-closed validation) the dispatcher (N.C) and the
// escalation scheduler (N.D) hang their tunables off, so the wiring never changes
// shape.
type NotificationManagementConfiguration struct {
	RdbConfiguration config.MicroserviceDatastoreConfiguration

	// DeliverySeconds bounds a single channel delivery ATTEMPT (one SMTP send or one
	// webhook POST): the adapter runs on a background context (drain-on-shutdown), so a
	// hung endpoint must not stall graceful shutdown. Unset (0) defaults to 10s.
	//
	// 🔴 IT DOES NOT BOUND THE DISPATCH, and this comment used to say it did. One channel
	// costs DeliveryAttempts of these plus the backoffs between them, and an alarm's
	// dispatch walks every channel its tenant's policies matched, one after another — so
	// the whole-dispatch time is that per-channel figure times however many channels
	// matched, which no tunable here caps. Two slow-but-alive channels was already enough
	// to run past the consumer's AckWait, which redelivered the message to a second worker
	// that started again from channel one and paged the same human twice.
	//
	// What keeps the dispatch inside AckWait is a DEADLINE on the dispatch itself
	// (processor.dispatchBudget, derived from messaging.AckWait), not this number. The
	// arithmetic tying the two together is pinned by a test rather than asserted here, so
	// a change to either fails loudly: see processor.perChannelWorstCase and
	// TestDispatchBudgetFitsUnderAckWait.
	DeliverySeconds int
	// DeliveryAttempts is how many times the dispatcher tries a single channel before
	// giving up on it (the adapter owns its own retry, ADR-017 Notifier contract).
	// Unset (0) defaults to 3; a value of 1 disables in-dispatch retry.
	DeliveryAttempts int
	// StateRetentionSeconds is how long a RESOLVED per-alarm NotificationState row is
	// kept before the retention sweep prunes it. Escalation is settled once an alarm is
	// acknowledged OR cleared — either stamp makes the row resolved — so the row is only
	// kept for a grace window; pruning stops the per-alarm state from asymptotically
	// becoming an alarm index in the wrong service (the ADR-041 history-home concern).
	// Unset (0) defaults to 7d.
	StateRetentionSeconds int
	// AttemptRetentionSeconds is how long a delivery-ledger row (one attempt to send a
	// notification through a channel) is kept before the retention sweep deletes it. The
	// ledger records recipients, which are personal data, so it is kept for a window rather
	// than forever. Unset (0) defaults to 7d, the same window as resolved notification state.
	AttemptRetentionSeconds int
	// RetentionSweepSeconds is how often the retention sweep runs. Unset (0) defaults
	// to hourly; a negative value disables the sweep.
	RetentionSweepSeconds int
	// EscalationSweepSeconds is how often the escalation scheduler (N.D) re-checks open
	// alarms for a due re-notification — the granularity at which per-policy escalation
	// windows are honored. Unset (0) defaults to 60s; a negative value disables timed
	// escalation (an alarm then re-pages only on its event transitions). The scheduler
	// still runs on the default period in that case, because it is also what releases
	// notifications held for quiet hours or a suppression window and what sends pending
	// clear notifications: those are deliveries owed, not escalations.
	EscalationSweepSeconds int
	// DefaultMaxEscalations bounds how many times the scheduler re-pages a single alarm
	// when its matching policy does not set its own MaxEscalations. Escalation is always
	// capped so a lost terminal event (a CLEARED/ACK dropped past the consumer's
	// redelivery cap) can only re-page a bounded number of times. Unset (0) defaults to 5.
	DefaultMaxEscalations int
}

// NewNotificationManagementConfiguration returns a configuration with defaults
// applied. SqlDebug is intentionally left at its zero value (SQL query logging
// OFF): GORM's debug logger interpolates bound parameters into the traced
// statement, which would echo a channel's reversible write-only delivery secret
// (SMTP password / bearer token) into the pod log on every create/rotate —
// defeating the resolver-layer write-only guarantee. Enable it per-environment via
// instance config only for local debugging.
func NewNotificationManagementConfiguration() *NotificationManagementConfiguration {
	cfg := &NotificationManagementConfiguration{}
	cfg.ApplyDefaults()
	return cfg
}

// Default dispatch tunables, applied when a field is left at its zero value.
const (
	defaultDeliverySeconds        = 10
	defaultDeliveryAttempts       = 3
	defaultStateRetentionSeconds  = 7 * 24 * 60 * 60 // 7 days
	defaultRetentionSweepSeconds  = 60 * 60          // hourly
	defaultAttemptRetentionSecs   = 7 * 24 * 60 * 60 // 7 days
	defaultEscalationSweepSeconds = 60               // once a minute
	defaultMaxEscalations         = 5
)

// ApplyDefaults is the ADR-022 decision-1 defaulting hook. It defaults the dispatch
// tunables so a zero-value config (the production load path) yields safe, bounded
// delivery behavior.
func (c *NotificationManagementConfiguration) ApplyDefaults() {
	if c.DeliverySeconds == 0 {
		c.DeliverySeconds = defaultDeliverySeconds
	}
	if c.DeliveryAttempts == 0 {
		c.DeliveryAttempts = defaultDeliveryAttempts
	}
	if c.StateRetentionSeconds == 0 {
		c.StateRetentionSeconds = defaultStateRetentionSeconds
	}
	if c.RetentionSweepSeconds == 0 {
		c.RetentionSweepSeconds = defaultRetentionSweepSeconds
	}
	if c.AttemptRetentionSeconds == 0 {
		c.AttemptRetentionSeconds = defaultAttemptRetentionSecs
	}
	if c.EscalationSweepSeconds == 0 {
		c.EscalationSweepSeconds = defaultEscalationSweepSeconds
	}
	if c.DefaultMaxEscalations == 0 {
		c.DefaultMaxEscalations = defaultMaxEscalations
	}
}

// Validate is the ADR-022 decision-1 validation hook. It fails closed on a tunable
// that would make delivery unsafe (a non-positive timeout would let a hung endpoint
// stall shutdown; fewer than one attempt would never deliver).
func (c *NotificationManagementConfiguration) Validate() error {
	if c.DeliverySeconds < 0 {
		return fmt.Errorf("deliverySeconds must not be negative, got %d", c.DeliverySeconds)
	}
	if c.DeliverySeconds > MaxDurationSeconds {
		return fmt.Errorf("deliverySeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.DeliverySeconds)
	}
	if c.DeliveryAttempts < 1 {
		return fmt.Errorf("DeliveryAttempts must be at least 1, got %d", c.DeliveryAttempts)
	}
	if c.StateRetentionSeconds < 0 {
		return fmt.Errorf("stateRetentionSeconds must not be negative, got %d", c.StateRetentionSeconds)
	}
	if c.StateRetentionSeconds > MaxDurationSeconds {
		return fmt.Errorf("stateRetentionSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.StateRetentionSeconds)
	}
	if c.AttemptRetentionSeconds < 0 {
		return fmt.Errorf("attemptRetentionSeconds must not be negative, got %d", c.AttemptRetentionSeconds)
	}
	if c.AttemptRetentionSeconds > MaxDurationSeconds {
		return fmt.Errorf("attemptRetentionSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.AttemptRetentionSeconds)
	}
	// Negative sweep settings disable the sweeps, so only bound them above.
	if c.RetentionSweepSeconds > MaxDurationSeconds {
		return fmt.Errorf("retentionSweepSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.RetentionSweepSeconds)
	}
	if c.EscalationSweepSeconds > MaxDurationSeconds {
		return fmt.Errorf("escalationSweepSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.EscalationSweepSeconds)
	}
	if c.DefaultMaxEscalations < 1 {
		return fmt.Errorf("DefaultMaxEscalations must be at least 1, got %d", c.DefaultMaxEscalations)
	}
	return nil
}

// DeliveryTimeout returns the per-attempt delivery timeout as a duration.
func (c *NotificationManagementConfiguration) DeliveryTimeout() time.Duration {
	return time.Duration(c.DeliverySeconds) * time.Second
}

// StateRetention returns the cleared-state retention window as a duration.
func (c *NotificationManagementConfiguration) StateRetention() time.Duration {
	return time.Duration(c.StateRetentionSeconds) * time.Second
}

// AttemptRetention returns the delivery-ledger retention window as a duration.
func (c *NotificationManagementConfiguration) AttemptRetention() time.Duration {
	return time.Duration(c.AttemptRetentionSeconds) * time.Second
}

// RetentionSweepInterval returns the retention-sweep tick period as a duration.
func (c *NotificationManagementConfiguration) RetentionSweepInterval() time.Duration {
	return time.Duration(c.RetentionSweepSeconds) * time.Second
}

// EscalationSweepInterval returns the escalation-scheduler tick period as a duration.
func (c *NotificationManagementConfiguration) EscalationSweepInterval() time.Duration {
	return time.Duration(c.EscalationSweepSeconds) * time.Second
}
