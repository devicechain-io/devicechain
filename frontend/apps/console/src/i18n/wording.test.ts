// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The console says one thing one way. A record's `token` is its "ID" on screen, and "token" is
// only ever a secret; the admin pages say what a thing is for, not how the server is built (see
// CONVENTIONS.md). This fails on an English text that brings an old word back. The other
// languages are translated from it, and sentence case has its own test (sentenceCase.test.ts).

import { describe, expect, it } from 'vitest';

const files = import.meta.glob('./locales/en/*.json', { eager: true }) as Record<
  string,
  { default: Record<string, string> }
>;

const catalog = new Map<string, string>();
for (const [file, mod] of Object.entries(files)) {
  const ns = file.slice(file.lastIndexOf('/') + 1, -'.json'.length);
  for (const [key, value] of Object.entries(mod.default)) catalog.set(`${ns}:${key}`, value);
}

// The secrets that are tokens, by their names. A text using one of these names is about a secret.
const SECRET_NAMES: ReadonlyArray<readonly [RegExp, string]> = [
  [/\baccess tokens?\b/gi, 'the secret a device or an account presents'],
  [/\bbearer tokens?\b/gi, 'the secret an integration sender presents'],
  [/\bidentity tokens?\b/gi, 'the operator sign-in token'],
  [/\bSCIM tokens?\b/gi, 'the secret an identity provider writes a directory with'],
  [/\bsession tokens?\b/gi, 'the secret of an open device connection'],
  [/\btoken endpoint\b/gi, 'the OAuth address that hands out access tokens'],
];

// Every other text that may say "token", with why.
const MAY_SAY_TOKEN: Record<string, string> = {
  'adminSettings:tabTokenMasks': 'the documented name of the setting entity.token_masks and its tab',
  'deviceProfiles:inspectorSecretHandlePlaceholder': 'an example name of a stored secret',
  'devices:accessTokenHint': 'the access token the device presents',
  'devices:rotateTokenConfirm': 'the new access token is shown once',
  'devices:tokenShownOnce': 'the access token just set',
  'devices:setNewToken': 'sets a new access token',
  'devices:tokenValuePlaceholder': 'the box for the access token itself',
  'devices:importPastePlaceholder': 'CSV column names the import reads',
  'facets:importPastePlaceholder': 'CSV column names the import reads',
  'identityProviders:deleteDescription': 'the OAuth token exchange that ends a session',
  'identityProviders:disableDescription': 'the OAuth token exchange that ends a session',
  'identityProviders:tenantsDescription': 'the bearer tokens a SCIM provider presents',
  'integrations:authFailureHint': 'the bearer token the sender presents',
  'integrations:authFailureBadge': 'the bearer token the sender presented was refused',
  'integrations:healthTokenIssued': 'when the bearer token was generated',
  'integrations:rotateAction': 'rotates the bearer token',
  'integrations:revealRotatedTitle': 'the bearer token was rotated',
  'integrations:rotateConfirm': 'the old bearer token stops working',
  'members:saEditDescription': 'access tokens the account already holds',
  'members:saDeleteConfirm': 'access tokens the account obtains and holds',
  'members:saDisabledToast': 'access tokens the account obtains and holds',
  'members:saDisableConfirm': 'access tokens the account obtains and holds',
  'members:saUsingTitle': 'obtaining an access token',
  'members:saUsingDescription': 'the access token is sent as a Bearer token',
  'members:saNoTokenEndpoint': 'service accounts cannot obtain access tokens',
  'tenants:ssoEnableConfirm': 'the refresh of a sign-in token',
};

// Words about how the server is built, and what the console says instead.
const REPLACED: ReadonlyArray<readonly [RegExp, string]> = [
  [/\bdata[- ]plane\b/i, 'inside a tenant'],
  [/\bcontrol[- ]plane\b/i, 'the instance'],
  [/\badmin API\b/i, 'the Admin console'],
  [/\bprincipals?\b/i, 'person or account'],
];

const withoutSlots = (text: string) => text.replace(/\{\{[^}]*\}\}/g, '');
const saysToken = (text: string) =>
  /\btokens?\b/i.test(SECRET_NAMES.reduce((rest, [name]) => rest.replace(name, ''), withoutSlots(text)));
const replacedWords = (text: string) =>
  REPLACED.filter(([word]) => word.test(withoutSlots(text))).map(([word, instead]) => `${word.source} -> ${instead}`);

describe('English wording', () => {
  it('can tell an identifier from a secret', () => {
    expect(saysToken('Device token')).toBe(true);
    expect(saysToken('Enter at least one of the tokens.')).toBe(true);
    expect(saysToken('Copy the access token')).toBe(false);
    expect(saysToken('Delete {{token}}?')).toBe(false);
    expect(saysToken('The access token for this device token')).toBe(true);
    expect(replacedWords('Roles that gate the admin API.')).toHaveLength(1);
  });

  it('reads the catalogs', () => {
    expect(catalog.size).toBeGreaterThan(1000);
  });

  it('calls an identifier "ID"; "token" is only for a secret', () => {
    const offenders = [...catalog]
      .filter(([id, text]) => !(id in MAY_SAY_TOKEN) && saysToken(text))
      .map(([id, text]) => `${id}: ${text}`);
    expect(offenders, 'say "ID", or add the key to MAY_SAY_TOKEN with the reason it is a secret').toEqual([]);
  });

  it('keeps no allowance that is no longer needed', () => {
    const unused = Object.keys(MAY_SAY_TOKEN).filter((id) => !saysToken(catalog.get(id) ?? ''));
    expect(unused).toEqual([]);
  });

  it('does not use the words the console replaced', () => {
    const offenders = [...catalog].flatMap(([id, text]) => replacedWords(text).map((hit) => `${id}: ${hit}`));
    expect(offenders).toEqual([]);
  });
});
