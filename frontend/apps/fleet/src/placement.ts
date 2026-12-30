// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { ProviderClient, ProviderError, readiness } from './provider';
import type { Binding, Instance, Placement, PlacementReservation } from './contract.generated';

// The public addresses a reservation pins. The provider checks them against the same observation.
export function origins({ spec }: Instance) {
  const https = spec?.tls && spec.host ? 'https://' + spec.host : undefined;
  const exposed = spec?.mqttExposure === 'gateway' || spec?.mqttExposure === 'loadbalancer';
  return https && exposed && spec?.mqttHost ? { https, mqtt: `mqtts://${spec.mqttHost}:8883` } : undefined;
}

export const canHost = (instance: Instance) =>
  instance.mode === 'observeOnly' && readiness(instance) === 'ready' && origins(instance) !== undefined;

export const sameBinding = (a: Binding, b: Binding) => a.clusterId === b.clusterId &&
  a.enrollmentUid === b.enrollmentUid && a.instanceName === b.instanceName && a.instanceUid === b.instanceUid;

// An answer counts only when it is about exactly what was sent.
export const answers = (saved: Placement, sent: PlacementReservation) => sameBinding(saved.binding, sent.binding) &&
  (['id', 'token', 'instanceId', 'name', 'tier', 'requestId'] as const).every(key => saved[key] === sent[key]);

/**
 * The customer's link, for every place that shows or copies it. Only the provider can judge the exact
 * instance the tenant was placed on. A verdict that is missing or contradicts itself gives no link.
 */
export function customerLink({ pending, retiredAt, https, binding, home }: Placement) {
  const instance = home?.instance;
  if (pending || retiredAt || home?.link !== 'available' || !instance || !sameBinding(instance.binding, binding) ||
      readiness(instance) !== 'ready') return undefined;
  return https.startsWith('https://') && URL.canParse(https) && new URL(https).origin === https ? https : undefined;
}

// The values are quoted for a POSIX shell. The token, tier and host grammars need no quotes.
export const createCommand = ({ token, name = '', tier }: Placement, host: string) =>
  `dcctl tenant create --server ${host} --tls --id ${token} --name '${name.replaceAll("'", `'\\''`)}' --tier ${tier}` +
  ' --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"';

/** The provider's own refusal. Anything else (no answer, a server error, an unreadable one) leaves the outcome unknown. */
export function refusal(error: unknown) {
  const code = error instanceof ProviderError ? error.code : undefined;
  return ['InvalidRequest', 'StaleBinding', 'PlacementConflict', 'NotFound', 'Unauthorized'].find(known => known === code);
}

export async function allInstances(client: ProviderClient, query: { ready?: 'True' }, signal: AbortSignal) {
  const items: Instance[] = [];
  let after: string | undefined;
  do {
    const page = await client.listInstances({ ...query, after, limit: 100 }, signal);
    items.push(...page.items);
    after = page.nextAfter;
  } while (after);
  return items;
}
