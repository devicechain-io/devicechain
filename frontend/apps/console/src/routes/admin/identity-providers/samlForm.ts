// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The rules of the SAML screens, on their own. The server decides; these say why beforehand.

import type { SamlConnection, SamlConnectionCreateRequest } from '@/lib/api/saml-connections';
import { idProblem } from './idpForm';

// The server's cap on a metadata document.
export const SAML_METADATA_MAX_BYTES = 256 * 1024;

export interface SamlCreateState {
  name: string;
  token: string;
  tenant: string;
  metadata: string;
}

export function checkMetadata(text: string) {
  if (text.trim() === '') return null;
  // Metadata carries certificates only. A key in it is a mistake that must not leave the browser.
  if (/PRIVATE KEY/i.test(text)) return 'samlMetadataHasKeyError';
  if (new TextEncoder().encode(text).length > SAML_METADATA_MAX_BYTES) return 'samlMetadataTooLargeError';
  return text.trimStart().startsWith('<') ? null : 'samlMetadataNotXmlError';
}

/** The i18n key of the first problem, or null. */
export function validateSamlCreate(s: SamlCreateState) {
  if (s.name.trim() === '') return 'nameRequiredError';
  if (s.tenant === '') return 'samlTenantRequiredError';
  return idProblem(s.token) ?? (s.metadata.trim() === '' ? 'samlMetadataRequiredError' : checkMetadata(s.metadata));
}

export function samlCreateRequest(s: SamlCreateState): SamlConnectionCreateRequest {
  return { token: s.token.trim(), name: s.name.trim(), tenant: s.tenant, metadata: s.metadata };
}

/** What is still missing before people can sign in, as i18n keys, in the order to do it. */
export function samlMissing(c: Pick<SamlConnection, 'ssoUrl' | 'certificates' | 'authnContexts'>) {
  const missing = [];
  if (!c.ssoUrl) missing.push('samlNeedsEndpoint' as const);
  // A certificate counts only once the address is approved, so `trusted` alone would name both.
  if (!c.certificates.some((x) => x.state === 'active' && inValidity(x))) missing.push('samlNeedsCertificate' as const);
  if (c.authnContexts.length === 0) missing.push('samlNeedsContexts' as const);
  return missing;
}

export function inValidity(c: { notBefore: string; notAfter: string }, now = Date.now()): boolean {
  return Date.parse(c.notBefore) <= now && now <= Date.parse(c.notAfter);
}
