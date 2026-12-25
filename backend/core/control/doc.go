// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package control is the vocabulary of an effect's ORIGIN CLASS: how a command or a device
// SHARED write arrived at the platform (ADR-088 C1).
//
// It owns the Class enum and its total order, the Stamp a writer records beside an effect, the
// lenient reader of a stored class (Parse), and the derivation of a class and a writer reference
// from a verified token (FromClaims, WriterFor). It also evaluates resolved claims
// with Admit. Raw verdicts record arbitration. ResolveActionAt (ResolveAction without an
// effect instant) is the sole enforcement boundary: it refuses only for a tenant whose
// activation is verified in ENFORCE.
//
// 🔴 NO CALLER CAN SET THE CLASS. It is derived from the token
// the platform verified, never read from a request. Every arm that cannot show a person acting
// under their own first-party access token answers OPTIMIZATION, the lowest class, and every
// unreadable stored value reads as OPTIMIZATION and "not recorded". Nothing in this package can
// raise a class; Admit relies on exactly that.
//
// EMERGENCY and SAFETY exist so the order is complete, but no derivation here produces them:
// there is no request path that can.
//
// It does no I/O and reads no clock. TestThePackageIsPure holds its imports to core/auth and a
// few pure standard-library packages. command-delivery stamps commands with it (event-processing and user-management also
// call it); device-management stamps SHARED writes in a later slice.
package control
