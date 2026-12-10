// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package approval is the one canonical approval envelope every change that needs authority will
// share: a digest-bound statement that these people allow this proposer to cause effects of these
// kinds, inside this scope and these bounds, at this rate, under these conditions, until this time.
//
// It is pure: no database, no RPC, no clock of its own. Rows live in the area that owns the
// effect, so consume-and-execute stays atomic there; what is shared is the type, its canonical
// form and digest, the comparison that decides whether an earlier approval may be reused, the
// platform floors no policy may lower, and the one evaluator every kind calls before it acts.
//
// Nothing calls it yet. It is not served: no field, code or constant here is part of a covered
// interface, and the served surfaces say "approval", never "envelope".
//
// The rules it enforces, each with its own test:
//
//   - Fail closed. A missing answer is a hold, never a pass; an unknown kind, class, state or
//     impact is invalid, never read as the mildest one.
//   - Floors. DESTRUCTIVE impact, and a STANDING envelope over RolloutTwoPersonOver devices, need
//     two approvers. Step-up ages, lifetimes and the self-approval rule have compiled limits. A
//     policy may tighten any of them and never loosen one: Validate refuses terms below a floor.
//   - People approve. An approval counts only from a PERSON, bound to a sign-in (sid), with a
//     second factor inside the step-up age, and only while user-management answers that the
//     sign-in still stands. A principal approving twice counts once.
//   - Self-approval is NEVER by default. SOLE_ADMIN_COOLING_OFF lets a sole administrator approve
//     their own request only when user-management answers that exactly one eligible approver
//     exists, the impact is not DESTRUCTIVE, the class is below SAFETY, the cooling-off period has
//     passed since the request, and a typed confirmation repeats the scope count and kind. It
//     counts as one approval, never two.
//   - Reuse. Only SAME or NARROWER terms reuse an approval; WIDER and INCOMPARABLE need a new one.
//   - Deadlines. An admission carries the earliest of the lease deadline, the envelope's expiry,
//     and every condition's evidence age, so a caller can never act on an answer older than its
//     own bound.
package approval
