// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package replaycoverage is the vocabulary of failed-event replay's per-tenant coverage
// inventory: who owns an ingest route, what class of route it is, and whether that class can
// ever be proven to charge the tenant's shared reading budget.
//
// The ledger that holds the inventory, and is the single authority on whether a tenant's
// coverage is current, lives in event-management (model/replay_coverage.go). The route owners
// (event-sources, device-management, sparkplug-ingest, lwm2m-ingest) are the source of the
// facts: each declares its routes for a tenant and invalidates a route BEFORE changing it. The
// ledger never infers coverage from traffic, so an idle route counts exactly like a busy one.
//
// event-sources calls it (its coverage package); the other owners' hooks come in later slices.
// While replay is locked off (readingquota.RequireReplayActivation) LoadActivatedClient returns
// nil and no owner calls anything.
package replaycoverage

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Owner is the area that controls an ingest route and must invalidate it before changing it.
type Owner string

const (
	OwnerEventSources     Owner = "event-sources"
	OwnerDeviceManagement Owner = "device-management"
	OwnerSparkplug        Owner = "sparkplug-ingest"
	OwnerLwM2M            Owner = "lwm2m-ingest"
)

var owners = []Owner{OwnerDeviceManagement, OwnerEventSources, OwnerLwM2M, OwnerSparkplug}

// Owners returns every route owner, in ascending order.
func Owners() []Owner { return slices.Clone(owners) }

// Valid reports whether o is a known route owner.
func (o Owner) Valid() bool { return slices.Contains(owners, o) }

// Class is what kind of ingest path a route is.
type Class string

// Provable classes can carry a proof that the route charges the tenant's reading budget, and
// only their own owner may declare them: an area cannot vouch for a path it does not control.
const (
	// ClassDeviceMQTT is the MQTT gateway's message store: a device's QoS 1 publish on its own
	// broker-authenticated connection, the copy the broker acknowledged it on, charged when read.
	ClassDeviceMQTT Class = "device-mqtt"
	// ClassBoundHTTP is HTTP ingest that publishes readings only after a device credential is
	// verified and the readings are bound to the budget (refused when it cannot verify).
	ClassBoundHTTP Class = "bound-http"
	// ClassAssertedCapture is the platform broker's capture stream, whose every subject the
	// broker grant confines to the publishing device or gateway, charged when read.
	ClassAssertedCapture Class = "asserted-capture"
	// ClassDeviceAuth is a device-auth binding that admits a tenant's devices.
	ClassDeviceAuth Class = "device-auth"
	// ClassSparkplugHost is an authorized Sparkplug host mapping.
	ClassSparkplugHost Class = "sparkplug-host"
	// ClassLwM2MServer is an authorized LwM2M server mapping.
	ClassLwM2MServer Class = "lwm2m-server"
)

// Blocked classes publish readings that nothing charges to the tenant's budget today (the
// coverage ruling of 12-05). Any owner may declare one, because declaring a blocker can only
// make the verdict stricter, and the ledger refuses every proof for one: a tenant with a
// blocked route is not covered, whatever else it has.
const (
	// ClassUnboundHTTP is HTTP without a bound credential (device auth optional or disabled,
	// or a verifier that is unknown or stale).
	ClassUnboundHTTP Class = "unbound-http"
	// ClassIntegration is an inbound integration (OriginIntegration).
	ClassIntegration Class = "integration"
	// ClassUnassertedCapture is a capture subject whose publisher is not asserted.
	ClassUnassertedCapture Class = "unasserted-capture"
	// ClassRawUplink is the raw-uplink / payload-decoder route.
	ClassRawUplink Class = "raw-uplink"
	// ClassExternalMQTT is an external MQTT source.
	ClassExternalMQTT Class = "external-mqtt"
	// ClassNoSourceCapability is a route the owner serves for the tenant with no mounted
	// reading-quota source capability.
	ClassNoSourceCapability Class = "no-source-capability"
)

var provableClasses = map[Class]Owner{
	ClassDeviceMQTT:      OwnerEventSources,
	ClassBoundHTTP:       OwnerEventSources,
	ClassAssertedCapture: OwnerEventSources,
	ClassDeviceAuth:      OwnerDeviceManagement,
	ClassSparkplugHost:   OwnerSparkplug,
	ClassLwM2MServer:     OwnerLwM2M,
}

var blockedClasses = []Class{
	ClassExternalMQTT, ClassIntegration, ClassNoSourceCapability,
	ClassRawUplink, ClassUnassertedCapture, ClassUnboundHTTP,
}

// BlockedClasses returns the classes that always block a tenant, in ascending order.
func BlockedClasses() []Class { return slices.Clone(blockedClasses) }

// ProvableClasses returns the classes a proof can cover, in ascending order.
func ProvableClasses() []Class {
	out := make([]Class, 0, len(provableClasses))
	for c := range provableClasses {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// Provable reports whether a route of class c can ever be proven covered.
func (c Class) Provable() bool { _, ok := provableClasses[c]; return ok }

// Blocked reports whether a route of class c always blocks its tenant.
func (c Class) Blocked() bool { return slices.Contains(blockedClasses, c) }

// ErrInvalidRoute is wrapped by every refusal of Route.Validate.
var ErrInvalidRoute = errors.New("replay coverage: invalid route")

// MaxKeyLen bounds a route key, the owner-scoped name of one route.
const MaxKeyLen = 200

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)

// Route is one ingest path that can carry a tenant's readings, idle or not.
type Route struct {
	Owner Owner
	// Key names the route within its owner (a listener, a capture subject, an integration).
	// It is stable across changes to the route; a change of class keeps the key.
	Key   string
	Class Class
	// Bypassable marks a route that can change without passing the owner's invalidation hook,
	// such as mounted configuration replaced by a rollout. Its proofs do not survive the census
	// of a NEW process (or of one whose lease lapsed) that declares it, so the route must be
	// proven again after every restart of a replica that serves it. A live process's renewal
	// keeps them: that is sound only because no owner changes a bypassable route inside one
	// process (none reloads mounted configuration in place). An owner that ever does must
	// call the hook for it, or the change is a bypass the ledger cannot see.
	Bypassable bool
	// Binding names the credential binding the route admits readings through (a verifier and
	// its version, say), opaque to the ledger; empty for a route with none. A rebind keeps the
	// key, class and bypassability, so the binding is what lets a census tell the route before
	// a rebind from the route after it. It follows the key rules (ValidateKey) when set.
	Binding string
}

// Validate refuses a route the ledger must not record.
func (r Route) Validate() error {
	if !r.Owner.Valid() {
		return fmt.Errorf("%w: unknown owner %q", ErrInvalidRoute, r.Owner)
	}
	if err := ValidateKey(r.Key); err != nil {
		return err
	}
	if r.Binding != "" {
		if err := ValidateKey(r.Binding); err != nil {
			return fmt.Errorf("%w: binding: %w", ErrInvalidRoute, err)
		}
	}
	if owner, provable := provableClasses[r.Class]; provable {
		if owner != r.Owner {
			return fmt.Errorf("%w: %s cannot declare a %s route, which only %s controls", ErrInvalidRoute, r.Owner, r.Class, owner)
		}
		return nil
	}
	if !r.Class.Blocked() {
		return fmt.Errorf("%w: unknown class %q", ErrInvalidRoute, r.Class)
	}
	return nil
}

// ValidateKey refuses a route or stream key the ledger must not record.
func ValidateKey(key string) error {
	if len(key) == 0 || len(key) > MaxKeyLen || !keyPattern.MatchString(key) {
		return fmt.Errorf("%w: key %q must be 1 to %d of letters, digits and . _ : / -, starting with a letter or digit",
			ErrInvalidRoute, key, MaxKeyLen)
	}
	return nil
}

// Replica names one running process of a route owner. An owner runs several replicas, and during
// a rolling upgrade they serve DIFFERENT configurations, so each replica's census speaks only for
// itself: the owner's route set is the union of its replicas' sets, and a route leaves the
// inventory only when no replica the ledger still holds declares it.
type Replica struct {
	// Name is stable for the life of the pod (its hostname), so a restarted container replaces
	// the census of the process it follows, which cannot be running any more.
	Name string
	// Incarnation is the process's start time in Unix nanoseconds. A later process of the same
	// Name has a larger one, and a census or departure from an earlier one is refused, so a late
	// request from a dead process can never shrink what its successor declared.
	Incarnation int64
}

// Validate refuses a replica the ledger must not record.
func (r Replica) Validate() error {
	if err := ValidateKey(r.Name); err != nil {
		return fmt.Errorf("%w: replica name: %w", ErrInvalidRoute, err)
	}
	if r.Incarnation <= 0 {
		return fmt.Errorf("%w: replica %s has no incarnation", ErrInvalidRoute, r.Name)
	}
	return nil
}

// The ledger's replica lease. A replica's census counts for ReplicaLease after it was taken or
// last renewed, by the database clock; an owner renews by taking its census again, for every
// tenant, at least every RenewEvery. A census identical to the live one renews without moving the
// tenant's inventory revision.
//
// A replica whose lease has run out is NOT forgotten: the ledger cannot tell a dead process from
// a live one it cannot hear, so the routes it declared stay in the inventory and its owner blocks
// coverage (replica-expired) until the replica renews, departs, is replaced by a later process of
// the same name, or has been expired for ReplicaQuarantine, after which the next change to its
// owner's inventory forgets it. A replica that stops cleanly departs (Client.Depart) after it has
// stopped serving, so a rollout never waits for the quarantine.
//
// The quarantine is the one place staleness makes coverage look MORE current: a live replica the
// ledger has not heard for ReplicaQuarantine is forgotten with the routes only it declared. That
// is why a replica tracks its own lease (Client.Lapsed) and, once a tenant has lapsed, reports
// that tenant's coverage blocked until a census succeeds again (see Client.Census).
const (
	ReplicaLease      = 15 * time.Minute
	RenewEvery        = 5 * time.Minute
	ReplicaQuarantine = 24 * time.Hour
)
