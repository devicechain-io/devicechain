// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
)

const (
	// InactivityTimeout is the inactivity window in seconds before an INFERRED device is
	// marked inactive. It is one platform-wide value: there is no per-device override.
	InactivityTimeout = 600
	// InactivityRecheckInterval is how often the background monitor re-evaluates
	// device activity.
	InactivityRecheckInterval = 60 // seconds

	// DefaultProjectionWriters is the number of projection writers per replica when unset.
	// More writers contend for the same device rows. In GKE performance round 38,
	// the counts tested above four formed row-lock convoys under sustained load.
	DefaultProjectionWriters = 4
	// DefaultProjectionMaxBatch is the most events one projection writer merges in one
	// transaction: the largest value writerbatch.MaxSize allows, and event-management's
	// persistence default. It was 32, this projection's measured best on a small fleet
	// sending in turn; it is 64 because a batch is split by tenant before it is written,
	// so a multi-tenant mix gets only a fraction of the cap in each upsert (GKE round 26:
	// 15.7 rows per device_states upsert against 30 for one tenant). See
	// ProjectionConfiguration.MaxBatch.
	DefaultProjectionMaxBatch = 64
	// DefaultProjectionLingerMillis is how long a writer holding a batch that is not full
	// waits for more events when projection.lingerMillis is not set. The writers collect
	// one at a time (see ProjectionConfiguration.LingerMillis), so the wait fills ONE batch
	// at the pod's whole rate; at the rates a pod sees, that is the difference between a
	// transaction carrying two events and one carrying thirty.
	DefaultProjectionLingerMillis = 10
	// MaxProjectionCoalesceWindowMillis bounds the extra wait before dispatching a projection write.
	MaxProjectionCoalesceWindowMillis = 500
)

type DeviceStateConfiguration struct {
	RdbConfiguration config.MicroserviceDatastoreConfiguration

	// Projection sizes the writers that merge resolved events into the live state.
	Projection ProjectionConfiguration
}

type DeviceAffinity string

const (
	DeviceAffinityOff DeviceAffinity = "off"
	DeviceAffinityOn  DeviceAffinity = "on"
)

// UnmarshalJSON distinguishes an omitted option from an explicit null or empty
// string, both of which would otherwise look like the zero value at defaulting.
func (m *DeviceAffinity) UnmarshalJSON(raw []byte) error {
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil {
		return fmt.Errorf("projection.deviceAffinity must be off or on: %w", err)
	}
	value := DeviceAffinity(mode)
	if err := value.validate(); err != nil {
		return err
	}
	*m = value
	return nil
}

func (m DeviceAffinity) validate() error {
	if m != DeviceAffinityOff && m != DeviceAffinityOn {
		return fmt.Errorf("projection.deviceAffinity must be off or on, got %q", m)
	}
	return nil
}

// ProjectionConfiguration sizes the writers that merge resolved events into the live state.
// Each writer takes the events already waiting for it, up to MaxBatch, and merges them in
// ONE transaction; an event is acknowledged only after that transaction commits.
// An optional coalescing window can fold a device's members across these batches.
type ProjectionConfiguration struct {
	// DeviceAffinity selects the projection path at startup. It defaults to off.
	DeviceAffinity DeviceAffinity

	// Writers is the number of writers merging events in parallel, each holding one pooled
	// connection while it merges. Unset (0) defaults to DefaultProjectionWriters. It must
	// be below the relational connection pool, which the GraphQL reads and the inactivity
	// monitor share.
	//
	// Batching is what carries capacity on a replicated database: every commit waits for
	// the standby, and a batch pays that wait once for many events. Merges for one device
	// wait for each other (each locks the device's row), so on a small fleet whose devices
	// send in turn more writers can mean more batches waiting on each other's rows: measured
	// in-process on 200 devices, 10 writers merged fewer events a second than 5 (numbers on
	// MaxBatch).
	//
	// In GKE performance round 38, four writers per replica sustained 16,000 and 20,000
	// events per second across two replicas. Six writers hit a row-lock convoy at 16,000
	// and recovered. Ten collapsed at both rates as writers queued on the same rows.
	Writers int

	// MaxBatch caps each input batch before optional coalescing, 1 to writerbatch.MaxSize.
	// Unset (0) defaults to DefaultProjectionMaxBatch; 1 collects one delivery at a time.
	//
	// Measured in-process (BenchmarkProjectionWriters) against TimescaleDB with a synchronous
	// standby, events merged per second, on a fleet of 200 devices sending in turn (the
	// shape the load test drives): one event per transaction, about 85 with 5 writers before
	// batching existed; batched at 32, about 950 with 1 writer, 3500 with 5 and 2600 with 10.
	// At 5 writers, 16 reached about 2000 and 64 about 2700: past 32, concurrent batches
	// share more devices and wait on each other's rows. A fleet where every event is its own
	// device, which no batch ever waits on, did gain from 64 (about 4700 against 3750), which
	// is why the realistic fleet decides.
	//
	// The default is 64. A collected batch is split by tenant and each tenant's share is one
	// upsert, so the cap bounds the rows per upsert divided by the tenants in the batch.
	// Paced at 3,000 events a second against a standby-less TimescaleDB with 5 ms injected
	// per commit (BenchmarkProjectionWriters/paced, DC_BENCH_MAXBATCH), a 25 ms linger over
	// 4 tenants went from 32 to 64 events per transaction (8 to 16 rows per upsert) and 8
	// tenants from 4 to 8, at a median hand-off to acknowledgement near 25 ms higher; at the
	// default 10 ms linger a batch holds only about rate x linger (30) events and the cap
	// does not bind, so 64 changed nothing there. The channel and in-flight bound grow with
	// it (2 x writers x MaxBatch slots, see messageBacklog); the durable's MaxAckPending of
	// 65,536 stays far above that.
	MaxBatch int

	// LingerMillis is how long a writer holding a batch that is not full waits for more
	// events before merging it, 0 to writerbatch.MaxLingerMillis. Unset (nil) defaults to
	// DefaultProjectionLingerMillis. An explicit 0 turns the wait off: a writer merges only
	// what is already waiting, so under light load it finds one event and merges it alone.
	// It is a pointer because 0 is a setting of its own, not "use the default".
	//
	// The writers take turns receiving a batch (one holds the collection token while the
	// rest wait for it), so a lingering writer's batch fills at the whole pod's rate.
	// A batch holds about rate x linger events, up to MaxBatch. The wait costs
	// latency, never throughput. Under a backlog the receive returns a full batch at once
	// and the linger is never paid. It adds at most this much to a live state's freshness.
	LingerMillis *int

	// CoalesceWindowMillis is the maximum additional collection window for folding
	// repeats across batches. Zero (the default) keeps the standard writer path.
	CoalesceWindowMillis int
}

// ApplyDefaults fills the projection settings when they are unset.
// It is the ONE definition of those defaults: the configuration load calls it, and so does
// the processor for a value built in code.
func (p *ProjectionConfiguration) ApplyDefaults() {
	if p.DeviceAffinity == "" {
		p.DeviceAffinity = DeviceAffinityOff
	}
	if p.Writers == 0 {
		p.Writers = DefaultProjectionWriters
	}
	if p.MaxBatch == 0 {
		p.MaxBatch = DefaultProjectionMaxBatch
	}
	if p.LingerMillis == nil {
		l := p.lingerMillis()
		p.LingerMillis = &l
	}
}

// lingerMillis is LingerMillis with an unset value read as the default, so a value built in
// code and never defaulted validates and waits exactly as a loaded one does.
func (p ProjectionConfiguration) lingerMillis() int {
	if p.LingerMillis == nil {
		return DefaultProjectionLingerMillis
	}
	return *p.LingerMillis
}

// Validate bounds the writer count against the pool it draws from, and the batch size and
// linger: rdb.CheckWriterCount and rdb.CheckWriterBatch, the bounds every service whose
// writers batch shares.
func (p ProjectionConfiguration) Validate(pool config.MicroserviceDatastoreConfiguration) error {
	if err := p.DeviceAffinity.validate(); err != nil {
		return err
	}
	if err := rdb.CheckWriterCount("projection.writers", p.Writers, pool); err != nil {
		return err
	}
	if p.CoalesceWindowMillis < 0 || p.CoalesceWindowMillis > MaxProjectionCoalesceWindowMillis {
		return fmt.Errorf("projection.coalesceWindowMillis must be between 0 and %d, got %d",
			MaxProjectionCoalesceWindowMillis, p.CoalesceWindowMillis)
	}
	return rdb.CheckWriterBatch("projection", p.MaxBatch, p.lingerMillis())
}

// Linger is LingerMillis as a duration, the default when it is unset.
func (p ProjectionConfiguration) Linger() time.Duration {
	return time.Duration(p.lingerMillis()) * time.Millisecond
}

// Creates the default device state configuration
func NewDeviceStateConfiguration() *DeviceStateConfiguration {
	cfg := &DeviceStateConfiguration{}
	cfg.ApplyDefaults()
	return cfg
}

// ApplyDefaults is the ADR-022 decision-1 defaulting hook for this service. It
// defaults the projection writer count and batch size (SqlDebug is intentionally left at its zero
// value, SQL query logging off).
func (c *DeviceStateConfiguration) ApplyDefaults() {
	c.Projection.ApplyDefaults()
}

// Validate is the ADR-022 decision-1 validation hook for this service. It bounds the
// projection writer count against the relational connection pool, and the batch settings.
func (c *DeviceStateConfiguration) Validate() error {
	return c.Projection.Validate(c.RdbConfiguration)
}
