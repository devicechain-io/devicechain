// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

// FleetManagerCaller is the service-token subject of the fleet manager, the provider-side
// component that asks a provider's user-management whether the sign-ins behind recorded
// approvals still stand.
const FleetManagerCaller = "fleet-manager"

// IdentitySessionStandingDocument is the ONE document a FleetManagerCaller service token may
// send to the admin plane. The admin plane admits that caller's token for nothing else: a
// request whose query is not exactly this string is refused before it is executed, so the
// token reaches no other admin operation whatever authorities it carries.
const IdentitySessionStandingDocument = `query IdentitySessionStanding($sessions: [IdentitySessionInput!]!) { identitySessionStanding(sessions: $sessions) { principal sid qualifies incarnation } }`
