<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Provider identity contract

The Preview console design supports a dedicated DeviceChain user-management (UM) realm and one optional external OpenID Connect (OIDC) issuer. Both sign-in paths use fleet-owned project grants. This contract precedes browser sign-in and built-in standing integration. Existing API-only installations retain their configured issuer and PEM verification key.

## Trust roots

| Mode | Trusted issuer and keys | Credential |
| --- | --- | --- |
| `builtin` | The exact installed provider UM HTTPS issuer, with independently provisioned keys and a provider-specific TLS trust root. Discovery and JWKS must match the endpoints configured for this realm. | Identity-tier bearer on the API, or first-party ID token for the registered fleet client on the built-in callback. |
| `external` | One explicitly provisioned HTTPS issuer, with its own TLS trust configuration, discovery and signing-key cache. The issuer must assign non-reassignable subjects. | ID token for the configured external client on the external callback. |

Select the issuer, callback, redirect and client from configuration and bind them to the login transaction before reading credentials. Check exact issuer, signature with the corresponding key set, client audience, expiry and nonce before mapping an actor. Keep PKCE S256 and the browser session binding separate from issuer verification. A matching issuer path or `kid` conveys no authority. Reject known managed-instance issuers and shared signing keys across trust domains. Managed-instance registration, request headers and token claims cannot supply a trust root. ID tokens and OAuth access tokens are ineligible for the identity-bearer path.

## Claims and project grants

The built-in ID token carries `iss`, opaque stable `sub`, the single registered `aud`, `nonce`, `iat`, `exp`, `auth_time` and `amr`. Provider UM also signs the current session epoch `sep`, the actual UM session ID `sid`, and the exact canonical sign-in name `dc_principal`. It includes `mfa_time` when the named UM session records authoritative second-factor verification. The additional first-party claims are restricted to the registered fleet login client in the provider profile. The built-in ID token's `sub` comes from the immutable account identity and changes when an account is re-created, even at the same email.

| Credential | `Actor.Issuer` | `Actor.Subject` | `Actor.Incarnation` | `Actor.Sid` |
| --- | --- | --- | --- | --- |
| Built-in identity bearer | Verified provider UM issuer | Signed canonical `sub` | `auth.IdentityIncarnation(sep)` | Signed UM `sid` |
| Built-in ID token | Verified provider UM issuer | Signed `dc_principal` | `auth.IdentityIncarnation(sep)` | Signed UM `sid` |
| External ID token | Verified external issuer | Exact external `sub` | `oidc1.` followed by the configured external client ID | Fleet-generated session ID |

Built-in browser actors and bearers resolve to the same grant tuple for the same incarnation. Fleet grants name `(project, issuer, subject, incarnation, permission)`. `sid` identifies a sign-in for standing and is independent of the random browser binding. Fresh grants are required after an account is re-created or its epoch rotates. External `email`, group membership and first-party claim names asserted by an external issuer confer no built-in identity or authorization.

Built-in browser standing uses the exact issuer, canonical principal and real UM session ID, with an incarnation match. Unavailable standing fails closed. External sessions rely on bounded expiry and current fleet grants. `mfa_time` measures when the factor was verified, independent of `iat`, `auth_time` and browser login time. Future approval requires trusted built-in evidence with both `otp` and `mfa` in `amr`, a present, non-future `mfa_time` and fresh standing. Recovery-code sign-in and external assertions cannot supply approval evidence.

## Refusal responses

| Condition | Response |
| --- | --- |
| Missing or invalid API credential, wrong token class or trust root, missing identity binding, or failed required standing | HTTP 401 `Unauthorized`. Bearer requests receive `WWW-Authenticate: Bearer`. |
| Authenticated actor lacks the exact project grant, including after re-creation or under a different issuer | HTTP 404 `NotFound`, the same response as for a missing resource in the project. |
| Project grant lookup fails | HTTP 503 `InventoryUnavailable`. |
| An otherwise authorized caller asks to launch an instance or execute an operation | HTTP 501 `NotExecutableInThisBuild`. |

The browser callback answers with one generic sign-in failure redirect and creates no session when the flow, issuer, key or required claims fail. Later browser wiring uses the same project-grant refusals after session establishment.

Preview grants authorize inventory, collected usage (`usage:read`), adoption planning and acceptance separately. Acceptance needs `adoption:accept` and records observe-only adoption. Capabilities enumerate zero executable actions. Management activation requires a separate explicit authorization and has no served Preview route.

The signed [fixtures](../internal/provideridentitytest/fixtures.go) cover a managed token with a similar issuer path, a managed token with the exact built-in issuer, audience and `kid` signed by another key, a re-created account using the same email, and an external account asserting the built-in email. [Contract tests](identity_contract_test.go) exercise the fixture projections and the existing API refusal boundary.
