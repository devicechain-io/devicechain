// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { Page } from '@playwright/test';
import { readFileSync, readdirSync } from 'node:fs';
import {
  buildSchema, execute, getNamedType, isAbstractType, isEnumType, isListType, isNonNullType, isScalarType,
  parse, type GraphQLFieldResolver, type GraphQLSchema,
} from 'graphql';

export type ReviewState = 'populated' | 'empty' | 'refused';

const src = new URL('../src/', import.meta.url);
const app = readFileSync(new URL('App.tsx', src), 'utf8');
// Include the index routes, public routes and both named layouts. The two splats are
// represented by the registry families and by an unknown URL that redirects home.
const paths = app.split('<Route path="/admin"').flatMap((part, index) =>
  [...part.matchAll(/<Route path="([^"*]+)"/g)].map(([, path]) =>
    path.startsWith('/') ? path : `${index ? '/admin' : ''}/${path}`),
);
const registry = readFileSync(new URL('routes/resources.ts', src), 'utf8');
const families = [...registry.matchAll(/from '@\/routes\/([^']+)\/resource'/g)].map(([, folder]) => {
  const resource = readFileSync(new URL(`routes/${folder}/resource.tsx`, src), 'utf8');
  const path = /\bbasePath: '([^']+)'/.exec(resource)?.[1];
  if (!path) throw new Error(`Missing registry capture path for ${folder}`);
  return [path, `${path}/:token`];
});
export const reviewRoutes = [...new Set([...paths, '/admin', ...families.flat(), '/unknown-review-route'])];

const detailTokens: Record<string, string> = {
  '/admin/tenants': 'harbor-operations', '/admin/tiers': 'operations', '/admin/roles': 'operator',
  '/roles': 'operator', '/devices': 'pier-04', '/dashboards': 'cold-chain-overview',
};

export function reviewPath(route: string, state: ReviewState) {
  if (route === '/invitation' && state !== 'empty') return `${route}#code=review-invite`;
  if (route === '/login/sso/complete' && state === 'populated') return `${route}?linked=1`;
  if (route === '/login/sso/complete' && state === 'refused') return `${route}?code=review-sso`;
  return route.replace(':scope', 'tenant').replace(':email', route === '/members/:email' ? 'observer%40example.test' : 'mira%40example.test')
    .replace(':token', detailTokens[route.replace(/\/(?::scope\/)?\:token$/, '')] ?? 'north-harbor');
}

const directory = new URL('../public/published-sdl/', import.meta.url);
const schemas = new Map<string, GraphQLSchema>();
const areas = readdirSync(directory).filter((file) => file.endsWith('.graphql'));
const enabledAreas = [...new Set([
  ...areas.map((file) => file.replace(/(?:-admin|-settings)?\.graphql$/, '')),
  'update-management',
])];

function schemaFor(area: string) {
  const name = area.replace(/\//g, '-');
  const cached = schemas.get(name);
  if (cached) return cached;
  const file = name === 'update-management'
    ? new URL('../../../../backend/services/update-management/graphql/schema.graphql', import.meta.url)
    : new URL(`${name}.graphql`, directory);
  const schema = buildSchema(readFileSync(file, 'utf8'));
  schemas.set(name, schema);
  return schema;
}

const names: Record<string, string[]> = {
  Device: ['Pier 04 temperature sensor', 'North gate reader', 'Pump house pressure monitor'],
  DashboardSummary: ['Cold-chain overview', 'Harbor operations', 'Pump station health'],
  Tenant: ['Harbor Operations', 'North Coast Logistics', 'River District Utilities'],
  AdminTenant: ['Harbor Operations', 'North Coast Logistics', 'River District Utilities'],
  AdminTenantTier: ['Operations', 'Monitoring', 'Evaluation'],
  TenantRole: ['Operator', 'Observer', 'Maintainer'],
  AdminRole: ['Operator', 'Observer', 'Maintainer'],
  Asset: ['Cold storage bay 4', 'North pier gate', 'Pump house 2'],
  Customer: ['Harbor Foods', 'North Coast Logistics', 'Seaway Services'],
  Area: ['North pier', 'Cold storage', 'South terminal'],
};
const locations = ['North harbor', 'West terminal', 'South pier'];
const date = '2026-11-18T08:42:00Z';
const setupFields = new Set(['functionalAreas', 'me', 'ssoProviders', 'publicSsoProviders']);

interface FixtureRecord { index: number; token?: string; noResults?: boolean }
interface FixtureContext { state: ReviewState; route: string }

function fixtureValue(name: string, scalar: string, parent: string, row: FixtureRecord, context: FixtureContext) {
  const { index } = row;
  const populated = context.state === 'populated';
  const label = (names[parent] ?? locations)[index % 3];
  if (name === 'token' || name === 'id') return row.token ?? label.toLowerCase().replace(/ /g, '-');
  if (name === 'name' || name === 'title' || name === 'displayName') return label;
  if (name === 'description') return populated ? 'Equipment and environmental monitoring at the waterfront.' : null;
  if (name === 'email' || name === 'username') return ['operator', 'observer', 'maintainer'][index % 3] + '@example.test';
  if (name === 'firstName') return ['Console', 'Fleet', 'Site'][index % 3];
  if (name === 'lastName') return ['Operator', 'Observer', 'Maintainer'][index % 3];
  if (name === 'tenant' || name === 'tenantToken') return 'harbor-operations';
  if (name === 'tier' || name === 'tierToken') return 'operations';
  if (name === 'purgeState' && parent === 'AdminTenant') return index === 2 ? 'purging' : 'active';
  if (name === 'purgeEpoch' && parent === 'AdminTenant') return index === 2 ? date : null;
  // A building holds one place for a device, and the console keys each place by it.
  if (name === 'deviceToken') return parent === 'Placement' && index ? `pier-0${4 + index}` : 'pier-04';
  if (name === 'deviceTypeToken' || name === 'deviceType') return 'temperature-sensor';
  if (name === 'profileToken') return 'cold-chain';
  if (name === 'memberType' && parent === 'EntityGroup') {
    return /^\/(area|asset|customer|device)-groups/.exec(context.route)?.[1] ?? 'device';
  }
  if (name === 'scope' && parent === 'AdminRole') return 'tenant';
  if (name === 'identityToken' || name === 'accessToken' || name === 'refreshToken') return sessionToken();
  if (name === 'definition') return JSON.stringify({ version: 1, title: 'Cold-chain overview',
    widgets: ['Cold storage temperature', 'Pump discharge pressure', 'North gate battery'].map((title, column) => ({
      id: `reading-${column + 1}`, type: 'gauge', options: { title, min: 0, max: 100 },
      layout: { base: { mode: 'grid', col: column * 4, row: 0, cols: 4, rows: 3 } },
    })),
  });
  if (name === 'key' && parent === 'Setting') return ['branding.title', 'login.sessionMinutes', 'fleet.auditEnabled'][index % 3];
  if (name === 'value' && parent === 'Setting') return JSON.stringify(['DeviceChain', 30, true][index % 3]);
  if (name === 'geometry' && parent === 'GeoFence') return JSON.stringify({ kind: 'POLYGON_2D', geometry: {
    type: 'Polygon', coordinates: [[[-71.053, 42.36], [-71.052, 42.36], [-71.052, 42.361], [-71.053, 42.36]]],
  } });
  if (name === 'timezone' && parent === 'MaintenanceWindow') return 'America/New_York';
  if (name === 'slots' && parent === 'MaintenanceWindow') return JSON.stringify([{ day: 'MONDAY', start: '03:00', durationMinutes: 90 }]);
  if (name === 'kind' && parent.includes('Provider')) return 'openai-compatible';
  if (name === 'status' || name === 'state') return 'ACTIVE';
  if (name === 'defaultLocale' || name === 'locale') return 'en';
  if (parent.includes('Opening') && (name === 'start' || name === 'end')) {
    const day = String(index + 20).padStart(2, '0');
    return `2026-12-${day}T${name === 'start' ? '08:00' : '09:30'}:00Z`;
  }
  if (name.endsWith('At') || /DateTime|Timestamp/.test(scalar)) return new Date(Date.parse(date) - index * 26 * 3_600_000).toISOString();
  return undefined;
}

const fieldResolver: GraphQLFieldResolver<FixtureRecord, FixtureContext> = (source, args, context, info) => {
  const { fieldName: name, returnType, parentType } = info;
  const required = isNonNullType(returnType);
  const outer = required ? returnType.ofType : returnType;
  const type = getNamedType(returnType);
  const root = !info.path.prev;
  const index = source?.index ?? 0;

  if (name === 'functionalAreas') return enabledAreas;
  if (name === 'beginSso') return null;
  if (root && context.state === 'refused' && !setupFields.has(name) &&
      !(name === 'tenant' && !['/branding', '/basemap', '/locale'].includes(context.route))) {
    throw new Error('The review service refused this request.');
  }
  if (isListType(outer)) {
    if (name === 'roles' && isScalarType(type)) return ['operator'];
    if (name === 'authorities' && isScalarType(type)) return ['device:read', 'device-state:read'];
    if (context.state === 'empty') return [];
    if (isScalarType(type) || isEnumType(type)) return [];
    if (name === 'entityGroupsByToken' && Array.isArray(args.tokens)) {
      return args.tokens.map((token: string, row: number) => ({ index: row, token }));
    }
    if (name === 'refusalCounts' && parentType.name === 'CommandBatch') return [{ index: 1 }];
    if (name === 'refusals' && parentType.name === 'CommandBatch') return [{ index: 0 }, { index: 1 }];
    if (name === 'results' && source?.noResults) return [];
    // One window of each role, as the service gives them.
    if (name === 'windowResults') return [{ index: 0 }, { index: 1 }];
    return [0, 1, 2].map((row) => ({ index: row }));
  }
  if (isEnumType(type)) {
    const values = type.getValues();
    if (name === 'scope') return (values.find((value) => /^tenant$/i.test(value.name)) ?? values[0]).value;
    // Later rows walk the vocabulary, so a list shows its different status words and colours.
    if (index > 0 && !root) return values[index % values.length].value;
    const preferred = /^(ACTIVE|ENABLED|READY|SUCCEEDED|PUBLISHED|ONLINE|OPEN|MEDIUM|STANDARD)$/i;
    return (values.find((value) => preferred.test(value.name)) ?? values[0]).value;
  }
  if (isScalarType(type)) {
    if (type.name === 'Boolean') {
      if (parentType.name === 'AdminTenant' && name === 'enabled') return index !== 2;
      return /^(enabled|instanceEnabled|active|available|canRead|canWrite|allowed|superuser|configured)/i.test(name);
    }
    if (['Int', 'Float', 'Long'].includes(type.name)) {
      if (parentType.name === 'CommandBatch' && name === 'resolved') return 24;
      if (parentType.name === 'CommandBatch' && name === 'accepted') return 22;
      if (name === 'port') return 443;
      if (name === 'latitude') return 42.36;
      if (name === 'longitude') return -71.05;
      if (name === 'pageStart') return context.state === 'populated' ? 1 : 0;
      if (name === 'pageEnd' || name === 'totalRecords') return context.state === 'populated' ? 3 : 0;
      if (!required && !['publishedVersion', 'version', 'revision'].includes(name)) return null;
      return context.state === 'populated' ? index + 1 : 0;
    }
    if (/^(JSON|JSONObject)$/.test(type.name)) return {};
    const value = fixtureValue(name, type.name, parentType.name, { ...source, index }, context);
    if (value !== undefined) return value;
    if (!required) return null;
    return name.toLowerCase().includes('url') ? 'https://harbor.example.test' : `review-${name}${index || ''}`;
  }
  if (root && !required && context.state === 'empty' && (args.token || args.email || args.id)) return null;
  if (!required && /Override$|^(draft|deletedBy|branding|basemap)$/.test(name)) return null;
  const concrete = isAbstractType(type) ? info.schema.getPossibleTypes(type) : [];
  return {
    index,
    token: args.token ?? (root && name === 'tenant' ? 'harbor-operations' : undefined),
    // No rollout is paused. Home reads the paused and the running ones apart and lists them together.
    noResults: name === 'updateRollouts' && args.criteria?.state === 'PAUSED',
    __typename: (concrete.find(({ name }) => name === 'Device') ?? concrete[0])?.name,
  };
};

export function sessionToken(tenant = 'harbor-operations', authorities = ['*'], more: object = {}) {
  // A local display fixture. Every network request is handled by Playwright.
  const claims = { tenant, username: 'operator@example.test', roles: ['operator'], authorities, typ: 'access', exp: 2_100_000_000, ...more };
  return `fixture.${Buffer.from(JSON.stringify(claims)).toString('base64url')}.fixture`;
}

export async function reviewResponse(area: string, body: { query: string; operationName?: string; variables?: Record<string, unknown> },
  state: ReviewState, route: string) {
  return execute({
    schema: schemaFor(area), document: parse(body.query), operationName: body.operationName,
    variableValues: body.variables, fieldResolver,
    contextValue: { state, route } satisfies FixtureContext,
  });
}

export const publicRoutes = new Set(['/login', '/login/sso/complete', '/invitation']);

export async function navigateReview(page: Page, requested: string, inApp: boolean) {
  if (inApp) {
    // Use the router's Back/Forward entry point while retaining the current mocked session.
    await page.evaluate((url) => {
      history.pushState({ idx: (history.state?.idx ?? 0) + 1, key: url }, '', url);
      window.dispatchEvent(new PopStateEvent('popstate', { state: history.state }));
    }, requested);
  } else {
    await page.goto(requested, { waitUntil: 'domcontentloaded' });
  }
}

export async function prepareReview(page: Page, initialRoute: string, state: ReviewState, language: string, theme: string, baseURL: string, authorities?: string[], claims?: object) {
  let route = initialRoute;
  const api: { operation: string; errors: string[] }[] = [];
  const errors: string[] = [];
  const pending = new Set<string>();
  let nextRequest = 0;
  let lastResponse = Date.now();
  page.on('pageerror', (error) => errors.push(error.message));
  await page.routeWebSocket('**/api/**', (socket) => {
    socket.onMessage((message) => {
      const request = JSON.parse(String(message));
      if (request.type === 'connection_init') socket.send(JSON.stringify({ type: 'connection_ack' }));
    });
  });
  const origin = new URL(baseURL).origin;
  await page.route('**/*', async (intercept) => {
    const url = new URL(intercept.request().url());
    if (url.origin !== origin) return intercept.abort();
    if (!url.pathname.startsWith('/api/')) return intercept.continue();
    const area = /^\/api\/(.+)\/graphql$/.exec(url.pathname)?.[1];
    if (!area || intercept.request().method() !== 'POST') return intercept.fulfill({ status: 404 });
    const body = intercept.request().postDataJSON();
    const operation = body.operationName ?? /(?:query|mutation)\s+(\w+)/.exec(body.query)?.[1] ?? 'anonymous';
    const key = `${operation}:${nextRequest++}`;
    pending.add(key);
    let result;
    try {
      result = await reviewResponse(area, body, state, route);
    } catch (error) {
      result = { errors: [{ message: `Review fixture: ${String(error)}` }] };
    }
    api.push({ operation, errors: result.errors?.map(({ message }) => message) ?? [] });
    try {
      await intercept.fulfill({ json: result });
    } finally {
      pending.delete(key);
      lastResponse = Date.now();
    }
  });
  await page.addInitScript(({ admin, anonymous, language, theme, token, route, state }) => {
    localStorage.setItem('dc.locale', language);
    localStorage.setItem('dc-theme', theme);
    if (!anonymous) {
      localStorage.setItem('dc-identity', JSON.stringify({ identityToken: token, superuser: admin,
        memberships: [{ tenant: 'harbor-operations', roles: ['operator'], ssoRequired: false }], method: 'password' }));
      if (!admin) localStorage.setItem('dc-auth', JSON.stringify({ accessToken: token, refreshToken: token }));
    }
    if (route === '/login/sso/complete' && state !== 'empty') {
      sessionStorage.setItem('dc-sso-pending', JSON.stringify({ verifier: 'local-review-fixture' }));
    }
  }, { admin: route.startsWith('/admin'), anonymous: publicRoutes.has(route), language, theme, token: sessionToken(undefined, authorities, claims), route, state });
  return {
    api, errors, quiet: () => pending.size === 0 && Date.now() - lastResponse > 140,
    begin(nextRoute: string) {
      route = nextRoute;
      api.length = 0;
      errors.length = 0;
      lastResponse = Date.now();
    },
  };
}
