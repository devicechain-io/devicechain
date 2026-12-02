// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package model is the automation area's intent resource (ADR-086, IL-4): the stored intent, its
// immutable versions and its event journal, and the operations on them.
//
// It is in two layers, and the line between them is deliberate.
//
// THE STORAGE-FREE CORE (errors.go, lifecycle.go, limits.go, policy.go, publish.go, seam.go): the
// lifecycle transition table, the declaration policy over a digest answer, the candidate filter,
// Phase A of publish against a Seam interface, the typed refusal, and the quota arithmetic Phase B
// applies under its lock. It reads no database, no clock and no configuration. Every input is a
// parameter, the seam is an interface, and the one deadline is the caller's context. It holds no
// GraphQL document: the seam client that speaks to device-management, and its document registry,
// are package seamclient's. It was built and mutation-tested staged under core/intent/publish and moved here
// unchanged.
//
// THE STORAGE LAYER (model_intents.go, api_intents.go): the gorm models, and every lifecycle write
// as one short transaction that reads the tenant's erasure fence, takes the tenant's intent lock,
// re-reads what it decides over, and writes the transition, its event row and its audit row
// together.
//
// THE SHADOW RECONCILER (api_tick.go, evaluate.go, readiness.go, reconciler.go): which intents are
// due and the fenced claim on one (api_tick.go); one evaluation, which only reads the observation
// seam and hands back a single Completion (evaluate.go, over the per-tenant readiness cache in
// readiness.go); and the pass that offers due intents to two workers once the broker boundary is
// held (reconciler.go). Nothing here acts on a device: the only plan mode this build records is
// SHADOW.
//
// The rulings the core applies on questions the design left open (a rejected intersection, which
// of TARGET_TOO_LARGE and CEILING_EXCEEDED wins, the SEAM_BUSY retry) are fields of Rulings, each
// read in exactly one place, so a later ruling flips one value and one test table.
package model
