// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package publish is the storage-free core of publishing an intent (ADR-086, IL-4): the
// lifecycle transition table, the declaration policy over a digest answer, the candidate filter,
// Phase A of publish against a Seam interface, the typed refusal, and the quota arithmetic
// Phase B applies under its lock.
//
// It reads no database, no clock and no configuration. Every input is a parameter, the seam is an
// interface, and the one deadline is the caller's context. It holds no GraphQL document: the
// seam client that speaks to device-management, and its document registry, are IL-4b's, and they
// cannot exist before device-management serves the seam.
//
// STAGING LOCATION. The automation area (backend/services/automation) does not exist on the
// branch this is built on, so the package lives under core/intent for now. It is written to
// move into backend/services/automation/model unchanged once that module exists; nothing outside
// this directory imports it, and nothing should.
//
// The rulings it applies on questions the design left open (a rejected intersection, which of
// TARGET_TOO_LARGE and CEILING_EXCEEDED wins, the SEAM_BUSY retry) are fields of Rulings, each
// read in exactly one place, so a later ruling flips one value and one test table.
package publish
