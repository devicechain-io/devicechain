// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ledger

// DriverProtocol is the lowest engine protocol that may drive an operation. Every driver claim,
// reconciler pass, deadline pass and retention pass works only operations whose protocol is at
// most its own build's SupportedDriverProtocol, so a pod of an older release never works an
// operation a newer release defined.
type DriverProtocol int32

// SupportedDriverProtocol is the highest protocol this build's engine can drive.
const SupportedDriverProtocol DriverProtocol = 2

// StandingApprovalProtocol is what ProtocolFeatures.StandingApproval requires. Protocol 5 is taken by
// the handoff of commands to command-delivery.
const StandingApprovalProtocol DriverProtocol = 6

// OutcomeProtocol reserves a separate driver for evidence-dependent outcomes.
const OutcomeProtocol DriverProtocol = 7

// ControlClaimsSupported describes posting and settlement capability only.
// It neither enables enforcement nor proves that every writer has upgraded.
const ControlClaimsSupported = true

// ProtocolFeatures names what an operation uses that an older engine would mishandle silently.
// An older engine would post such an operation without maintaining its counters, ignore its wave
// gates, or apply a config.set effect or settlement rule to a different kind of line.
type ProtocolFeatures struct {
	Outcome bool
	// StandingApproval marks a bulk change an intent started under a standing approval. An engine
	// that does not know it would post the lines without asking whether that approval still stands.
	StandingApproval bool
	// CommandHandoff marks lines command-delivery carries out.
	CommandHandoff bool
	OTAAssignment  bool
	Counters       bool
	Waves          bool
	Snapshot       bool
	MultiKey       bool
	KindDispatch   bool
	ControlClaims  bool
}

// RequiredProtocol is the ONE place an operation's protocol is decided. A creator must call it
// and store the answer; nothing may default it, because a defaulted protocol is a wrong one the
// first time a release adds a feature. The column has no default and refuses less than 1.
func RequiredProtocol(f ProtocolFeatures) DriverProtocol {
	if f.Outcome {
		return OutcomeProtocol
	}
	if f.StandingApproval {
		return StandingApprovalProtocol
	}
	// Only a build with the command peer wired knows how to hand these lines over and settle them.
	if f.CommandHandoff {
		return 5
	}
	// OTA handoffs are distinct from claims-bound facets. Device Management
	// advertises OTA only after its peer and compatible workloads are ready.
	if f.OTAAssignment {
		return 4
	}
	// Kind dispatch already needs protocol 2. A claims-bound facet must
	// be distinguishable from those legacy reservations even after policy
	// loss. Protocol 3 stays above the advertised ceiling while dormant.
	if f.KindDispatch && f.ControlClaims {
		return 3
	}
	if f.Counters || f.Waves || f.Snapshot || f.MultiKey || f.KindDispatch || f.ControlClaims {
		return 2
	}
	return 1
}

// Drivable reports whether an engine of this build may drive an operation of protocol p.
func Drivable(p DriverProtocol) bool { return p >= 1 && p <= SupportedDriverProtocol }
