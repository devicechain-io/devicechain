// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The console against a service one release older, as during a rolling upgrade. Each area's
// served schema is built twice: as it is, and with what this release added removed (the release
// before it). A fake server validates every request, document AND variables, against the schema
// it is running and refuses what it does not define, the way the real one does; the operations
// must then work against both.

import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import {
  buildASTSchema,
  getVariableValues,
  Kind,
  parse,
  validate,
  visit,
  type ASTNode,
  type GraphQLSchema,
  type OperationDefinitionNode,
} from 'graphql';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError, SchemaSkewError } from '@devicechain/client';

const { gqlMock } = vi.hoisted(() => ({ gqlMock: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: gqlMock,
}));

import { updateDashboard } from './dashboards';
import { getLatestMeasurements } from './device-state';
import {
  createDetectionRule,
  getCalculatedMetricPlan,
  isDeviceTokenAvailable,
  testMetricFormula,
  updateDetectionRule,
  RuleDoorUnavailableError,
} from './device-management';
import { validateDetectionRule } from './event-processing';
import { getProvisioningProfile, setProvisioningProfileRenewal } from './provisioning';
import { beginSsoLink } from './user-management';
import { refusedAsUnserved, unservedField, unservedInputField } from './rolling-upgrade';

function sdl(area: string): string {
  return readFileSync(resolve(process.cwd(), `../../../backend/services/${area}/graphql/schema.graphql`), 'utf8');
}

function ownerName(ancestors: readonly (ASTNode | readonly ASTNode[])[], kind: Kind): string | undefined {
  for (let i = ancestors.length - 1; i >= 0; i--) {
    const a = ancestors[i];
    if (!Array.isArray(a) && 'kind' in a && a.kind === kind && 'name' in a && a.name) return a.name.value;
  }
  return undefined;
}

// What this release added to each area, removed. Every removal is counted, so a renamed type
// or field fails here instead of leaving an "old" schema identical to the new one.
function before(area: string): GraphQLSchema {
  let removed = 0;
  const drop = () => {
    removed++;
    return null;
  };
  const ast = visit(parse(sdl(area)), {
    FieldDefinition(node, _k, _p, _path, ancestors) {
      const owner = ownerName(ancestors, Kind.OBJECT_TYPE_DEFINITION);
      if (area === 'device-state' && owner === 'LatestMeasurement' && node.name.value === 'textValue') return drop();
      if (area === 'device-management' && node.name.value === 'authoredVia') return drop();
      return undefined;
    },
    InputValueDefinition(node, _k, _p, _path, ancestors) {
      if (area === 'device-management' && node.name.value === 'authoredVia') return drop();
      if (area === 'event-processing' && node.name.value === 'metrics') {
        if (ownerName(ancestors, Kind.FIELD_DEFINITION) === 'validateDetectionRules') return drop();
      }
      return undefined;
    },
    EnumTypeDefinition(node) {
      return area === 'device-management' && node.name.value === 'AuthoredVia' ? drop() : undefined;
    },
    InputObjectTypeDefinition(node) {
      return area === 'event-processing' && node.name.value === 'DetectionMetricInput' ? drop() : undefined;
    },
  });
  const want = { 'device-state': 1, 'device-management': 5, 'event-processing': 2 }[area];
  if (removed !== want) throw new Error(`${area}: removed ${removed} definitions, want ${want}`);
  return buildASTSchema(ast);
}

const AREAS = ['device-state', 'device-management', 'event-processing'] as const;
const current = Object.fromEntries(AREAS.map((a) => [a, buildASTSchema(parse(sdl(a)))]));
const older = Object.fromEntries(AREAS.map((a) => [a, before(a)]));

const renewalPolicy = { x509RenewalEnabled: false, x509RenewalGraceSeconds: 0, x509RetireOnFirstUse: false };
const ANSWERS: Record<string, unknown> = {
  updateDashboard: {
    token: 'board',
    name: 'Overview',
    updatedAt: '2026-12-21T22:00:00Z',
    definition: '{"schemaVersion":3,"canvas":{},"widgets":[]}',
  },
  provisioningProfilesByToken: [{ token: 'meter-fleet', ...renewalPolicy }],
  setProvisioningProfileRenewal: renewalPolicy,
  devicesByToken: [],
  deviceTokenQuarantine: { quarantined: true },
  latestMeasurements: [
    { id: '1', name: 'temp', value: 21.5, occurredTime: 't' },
    { id: '2', name: 'mode', value: null, occurredTime: 't' },
  ],
  createDetectionRule: { id: '1', token: 'r' },
  updateDetectionRule: { id: '1', token: 'r' },
  validateDetectionRules: { valid: true, errors: [], warnings: [] },
  beginSsoLink: { authorizationUrl: 'https://idp/authorize' },
  testMetricFormula: { compileError: null, value: '12' },
  calculatedMetricPlan: { version: 3, calculated: [{ key: 'power' }], measured: [] },
};

// serve answers a request the way a server running schemas does: validation first, refusing with
// the validator's messages in `errors`.
function serve(schemas: Record<string, GraphQLSchema>) {
  gqlMock.mockImplementation(async (area: string, document: unknown, variables: Record<string, unknown>) => {
    const schema = schemas[area];
    const ast = parse(String(document));
    const errors = validate(schema, ast).map((e) => ({ message: e.message }));
    if (errors.length === 0) {
      const op = ast.definitions.find((d): d is OperationDefinitionNode => d.kind === Kind.OPERATION_DEFINITION)!;
      const coerced = getVariableValues(schema, op.variableDefinitions ?? [], variables ?? {});
      if ('errors' in coerced && coerced.errors) errors.push(...coerced.errors.map((e) => ({ message: e.message })));
    }
    if (errors.length > 0) throw new GraphQLRequestError(errors[0].message, 200, errors);
    const field = (ast.definitions[0] as OperationDefinitionNode).selectionSet.selections[0];
    const name = field.kind === Kind.FIELD ? field.name.value : '';
    const answer = name === 'latestMeasurements' && String(document).includes('textValue')
      ? (ANSWERS.latestMeasurements as object[]).map((m, i) => ({ ...m, textValue: i === 1 ? 'eco' : null }))
      : ANSWERS[name];
    return { [name]: answer };
  });
}

const rule = { deviceProfileToken: 'p', name: 'n', description: null, definition: '{}', enabled: true };

beforeEach(() => {
  gqlMock.mockReset();
});

describe.each([
  ['current', current, 1],
  ['one release older', older, 2],
] as const)('against a %s server', (label, schemas, requests) => {
  const upToDate = label === 'current';
  beforeEach(() => serve(schemas));

  it('reads the latest readings, and says when text readings are not served yet', async () => {
    const got = await getLatestMeasurements('d1');
    expect(gqlMock).toHaveBeenCalledTimes(requests);
    expect(got.readings.map((m) => m.value)).toEqual([21.5, null]);
    expect(got.textServed).toBe(upToDate);
    expect(got.readings[1].textValue).toBe(upToDate ? 'eco' : null);
  });

  it.each(['FORM', 'CANVAS'] as const)('saves a %s rule, with its door when the server takes it', async (door) => {
    await updateDetectionRule('r', { ...rule, authoredVia: door });
    await createDetectionRule({ token: 'r', ...rule, authoredVia: door });
    expect(gqlMock).toHaveBeenCalledTimes(2 * requests);
    const sent = gqlMock.mock.calls.map((c) => c[2].request);
    expect(sent[sent.length - 1]).toEqual(upToDate ? { token: 'r', ...rule, authoredVia: door } : { token: 'r', ...rule });
  });

  it('saves a Describe-drafted rule only where its door is recorded', async () => {
    const save = createDetectionRule({ token: 'r', ...rule, authoredVia: 'DESCRIBE' });
    if (upToDate) await save;
    else await expect(save).rejects.toBeInstanceOf(RuleDoorUnavailableError);
    // Never a second request without the door.
    expect(gqlMock).toHaveBeenCalledTimes(1);
  });

  it('validates a rule on a profile with a STRING metric', async () => {
    const got = await validateDetectionRule('r', '{}', false, [{ key: 'mode', dataType: 'STRING' }]);
    expect(got.ok).toBe(true);
    expect(gqlMock).toHaveBeenCalledTimes(requests);
  });
});

describe('dashboard settings during a rolling upgrade', () => {
  const expectedUpdatedAt = '2026-12-21T21:00:00Z';
  const input = {
    name: 'Overview',
    definition: '{"schemaVersion":3,"canvas":{},"widgets":[]}',
    expectedUpdatedAt,
  };

  it.each(['current', 'previous'] as const)('saves an explicit clear against the %s release SDL', async (release) => {
    const dashboardSDL = release === 'current' ? sdl('dashboard-management') : readFileSync(resolve(process.cwd(),
      '../../../backend/core/graphql/testdata/previous-release/dashboard-management/schema.graphql'), 'utf8');
    serve({ 'dashboard-management': buildASTSchema(parse(dashboardSDL)) });

    await expect(updateDashboard('board', { ...input, clearSettings: ['CANVAS_DEPTH', 'BROADCAST'] }))
      .resolves.toEqual(ANSWERS.updateDashboard);
    const variables = { token: 'board', request: { name: input.name, definition: input.definition }, expectedUpdatedAt };
    expect(gqlMock).toHaveBeenCalledTimes(release === 'current' ? 1 : 2);
    expect(gqlMock.mock.calls[0][2]).toEqual({ ...variables, clearSettings: ['CANVAS_DEPTH', 'BROADCAST'] });
    if (release === 'previous') expect(gqlMock.mock.calls[1][2]).toEqual(variables);
    expect(String(gqlMock.mock.lastCall?.[1])).toMatch(/\bname\b/);
  });

  it('sends a save with no clear directly to the previous release', async () => {
    const previous = readFileSync(resolve(process.cwd(),
      '../../../backend/core/graphql/testdata/previous-release/dashboard-management/schema.graphql'), 'utf8');
    serve({ 'dashboard-management': buildASTSchema(parse(previous)) });

    await expect(updateDashboard('board', input)).resolves.toEqual(ANSWERS.updateDashboard);
    expect(gqlMock).toHaveBeenCalledTimes(1);
  });

  // ValidateWithVariables from graph-gophers/graphql-go v1.11.1 emits these against
  // the v1.18.0 dashboard schema. Exercise each diagnostic on its own.
  it.each([
    'Unknown argument "clearSettings" on field "Mutation.updateDashboard".',
    'Unknown type "DashboardSetting".',
  ])('retries the explicit clear on the Go validator refusal %s', async (message) => {
    gqlMock.mockRejectedValueOnce(new GraphQLRequestError(message, 200, [{ message }]))
      .mockResolvedValueOnce({ updateDashboard: ANSWERS.updateDashboard });
    await expect(updateDashboard('board', { ...input, clearSettings: ['CANVAS_DEPTH'] }))
      .resolves.toEqual(ANSWERS.updateDashboard);
    expect(gqlMock).toHaveBeenCalledTimes(2);
    expect(gqlMock.mock.calls[1][2]).toEqual({
      token: 'board', request: { name: input.name, definition: input.definition }, expectedUpdatedAt,
    });
  });

  it('surfaces the server removal refusal without retrying', async () => {
    const refusal = new GraphQLRequestError('reload or preserve the fields', 200, [
      { message: 'reload or preserve the fields', extensions: { code: 'DASHBOARD_SETTING_CLEAR_REQUIRED' } },
    ]);
    gqlMock.mockRejectedValueOnce(refusal);
    await expect(updateDashboard('board', { ...input, clearSettings: ['CANVAS_DEPTH'] })).rejects.toBe(refusal);
    expect(gqlMock).toHaveBeenCalledTimes(1);
  });
});

it('reads and saves certificate renewal settings against the previous release SDL', async () => {
  const previous = readFileSync(resolve(process.cwd(),
    '../../../backend/core/graphql/testdata/previous-release/device-management/schema.graphql'), 'utf8');
  serve({ 'device-management': buildASTSchema(parse(previous)) });

  await expect(getProvisioningProfile('meter-fleet')).resolves.toMatchObject(renewalPolicy);
  await expect(setProvisioningProfileRenewal('meter-fleet', { enabled: false, graceSeconds: 0 }))
    .resolves.toEqual(renewalPolicy);
  expect(gqlMock).toHaveBeenCalledTimes(2);
});

describe.each(['current', 'previous'] as const)('calculated metrics against the %s release SDL', (release) => {
  beforeEach(() => {
    const doc = release === 'current' ? sdl('device-management') : readFileSync(resolve(process.cwd(),
      '../../../backend/core/graphql/testdata/previous-release/device-management/schema.graphql'), 'utf8');
    serve({ 'device-management': buildASTSchema(parse(doc)) });
  });
  const requests = release === 'current' ? 1 : 2;

  it('checks a formula', async () => {
    const vars = { profileToken: 'p', expression: 'metrics["a"] * 2.0', dataType: 'DOUBLE', sample: [{ key: 'a', value: '6' }] };
    const got = await testMetricFormula({ ...vars, windows: [] });
    expect(got.value).toBe('12');
    if (release === 'previous') expect(got.windows).toEqual([]);
    expect(gqlMock).toHaveBeenCalledTimes(requests);
    expect(gqlMock.mock.lastCall?.[2]).toEqual(release === 'current' ? { ...vars, windows: [] } : vars);
  });

  it('reads the plan', async () => {
    const got = await getCalculatedMetricPlan('p', 3);
    expect(got.calculated[0].key).toBe('power');
    if (release === 'previous') expect(got.calculated[0].windows).toEqual([]);
    expect(gqlMock).toHaveBeenCalledTimes(requests);
  });
});

it('propagates another calculated metric failure without a second request', async () => {
  const err = new GraphQLRequestError('Forbidden', 200, [{ message: 'Forbidden' }]);
  gqlMock.mockRejectedValue(err);
  await expect(testMetricFormula({ profileToken: 'p', expression: '1.0', dataType: 'DOUBLE', sample: [] })).rejects.toBe(err);
  await expect(getCalculatedMetricPlan('p')).rejects.toBe(err);
  expect(gqlMock).toHaveBeenCalledTimes(2);
});

describe('checking device token availability', () => {
  const previous = () => readFileSync(resolve(process.cwd(),
    '../../../backend/core/graphql/testdata/previous-release/device-management/schema.graphql'), 'utf8');

  it('asks the previous release, which serves the quarantine query', async () => {
    serve({ 'device-management': buildASTSchema(parse(previous())) });
    await expect(isDeviceTokenAvailable('meter')).resolves.toBe(false);
    expect(gqlMock).toHaveBeenCalledTimes(2);
  });

  it('uses the existing-device lookup when a pod refuses the quarantine query', async () => {
    // A pod older than the quarantine query: the previous release with that query removed.
    // The removal is counted, so a renamed query fails here instead of testing nothing.
    let removed = 0;
    const older = visit(parse(previous()), {
      FieldDefinition(node, _k, _p, _path, ancestors) {
        if (ownerName(ancestors, Kind.OBJECT_TYPE_DEFINITION) !== 'Query' || node.name.value !== 'deviceTokenQuarantine') return undefined;
        removed++;
        return null;
      },
    });
    expect(removed).toBe(1);
    serve({ 'device-management': buildASTSchema(older) });
    await expect(isDeviceTokenAvailable('meter')).resolves.toBe(true);
    expect(gqlMock).toHaveBeenCalledTimes(2);
  });

  it('marks a quarantined token unavailable on the current release', async () => {
    serve(current);
    await expect(isDeviceTokenAvailable('meter')).resolves.toBe(false);
  });

  it('propagates a permission refusal from the quarantine query', async () => {
    const error = new GraphQLRequestError('Forbidden', 200, [{ message: 'Forbidden' }]);
    gqlMock.mockResolvedValueOnce({ devicesByToken: [] }).mockRejectedValueOnce(error);
    await expect(isDeviceTokenAvailable('meter')).rejects.toBe(error);
  });
});

describe('refusedAsUnserved', () => {
  const refusals = [
    unservedField('LatestMeasurement', 'textValue'),
    unservedInputField('DetectionRuleUpdateRequest', 'authoredVia'),
  ];
  const asServer = (message: string) => new GraphQLRequestError(message, 200, [{ message }]);

  it.each([
    // graphql-go, as the service validates.
    'Cannot query field "textValue" on type "LatestMeasurement".',
    'Variable "request" has invalid value.\nField "authoredVia" is not defined by type "DetectionRuleUpdateRequest".',
    // graphql-js, as the client validates under schema negotiation.
    'Expected value of type "DetectionRuleUpdateRequest!" not to include unknown field "authoredVia", found: {}.',
  ])('recognises %s', (message) => {
    expect(refusedAsUnserved(asServer(message), refusals)).toBe(true);
  });

  it('recognises the refusal in any of the errors, and from schema negotiation', () => {
    const message = 'Cannot query field "textValue" on type "LatestMeasurement".';
    expect(refusedAsUnserved(new GraphQLRequestError('x', 200, [{ message: 'x' }, { message }]), refusals)).toBe(true);
    expect(refusedAsUnserved(new SchemaSkewError(`this instance does not serve what this console asked for: ${message}`, 'unsupported', '/api/device-state/graphql'), refusals)).toBe(true);
  });

  it.each([
    asServer('textValue resolver failed'),
    asServer('Forbidden: authoredVia'),
    asServer('Cannot query field "textValue" on type "Other".'),
    new GraphQLRequestError('Cannot query field "textValue" on type "LatestMeasurement".', 0),
    new SchemaSkewError('Cannot query field "textValue" on type "LatestMeasurement".', 'invalid-request', '/x'),
    new Error('Cannot query field "textValue" on type "LatestMeasurement".'),
  ])('does not take another failure for it (%#)', (err) => {
    expect(refusedAsUnserved(err, refusals)).toBe(false);
  });

  it('propagates any other failure without a second request', async () => {
    const err = asServer('Forbidden');
    gqlMock.mockRejectedValue(err);
    await expect(getLatestMeasurements('d1')).rejects.toBe(err);
    await expect(updateDetectionRule('r', { ...rule, authoredVia: 'FORM' })).rejects.toBe(err);
    await expect(validateDetectionRule('r', '{}', false, [{ key: 'mode', dataType: 'STRING' }])).rejects.toBe(err);
    expect(gqlMock).toHaveBeenCalledTimes(3);
  });
});

describe('beginning an SSO link with a step-up', () => {
  const previous = () => readFileSync(resolve(process.cwd(),
    '../../../backend/core/graphql/testdata/previous-release/user-management/schema.graphql'), 'utf8');
  const link = { identityToken: 'id', returnTo: '/', password: 'pw', mfaCode: '123456' };

  // The arguments beginSsoLink binds in the document actually sent. Variables the document does
  // not declare are ignored by the server, so checking the variables alone would pass a
  // document that drops the step-up.
  const boundArguments = (doc: unknown): Record<string, string> => {
    const bound: Record<string, string> = {};
    visit(parse(String(doc)), {
      Field(node) {
        if (node.name.value !== 'beginSsoLink') return;
        for (const arg of node.arguments ?? []) {
          if (arg.value.kind === Kind.VARIABLE) bound[arg.name.value] = arg.value.name.value;
        }
      },
    });
    return bound;
  };

  it('sends the password and code to the current release', async () => {
    serve({ 'user-management': buildASTSchema(parse(sdl('user-management'))) });
    await expect(beginSsoLink(link)).resolves.toBe('https://idp/authorize');
    expect(gqlMock).toHaveBeenCalledTimes(1);
    expect(gqlMock.mock.calls[0][2]).toMatchObject({ password: 'pw', mfaCode: '123456' });
    expect(boundArguments(gqlMock.mock.calls[0][1])).toMatchObject({ password: 'password', mfaCode: 'mfaCode' });
  });

  it('sends the password and code to the previous release, which takes the step-up', async () => {
    serve({ 'user-management': buildASTSchema(parse(previous())) });
    await expect(beginSsoLink(link)).resolves.toBe('https://idp/authorize');
    expect(gqlMock).toHaveBeenCalledTimes(1);
    expect(gqlMock.mock.calls[0][2]).toMatchObject({ password: 'pw', mfaCode: '123456' });
    expect(boundArguments(gqlMock.mock.calls[0][1])).toMatchObject({ password: 'password', mfaCode: 'mfaCode' });
  });

  it('propagates a refusal of the step-up', async () => {
    const error = new GraphQLRequestError('wrong password', 200, [{ message: 'wrong password' }]);
    gqlMock.mockRejectedValueOnce(error);
    await expect(beginSsoLink(link)).rejects.toBe(error);
    expect(gqlMock).toHaveBeenCalledTimes(1);
  });

  it.each(['password', 'mfaCode'])('propagates unsupported step-up arguments without retrying (%s)', async (argument) => {
    const message = `Unknown argument "${argument}" on field "Mutation.beginSsoLink".`;
    const error = new GraphQLRequestError(message, 200, [{ message }]);
    gqlMock.mockRejectedValueOnce(error).mockResolvedValueOnce({
      beginSsoLink: { authorizationUrl: 'https://idp/authorize' },
    });
    await expect(beginSsoLink(link)).rejects.toBe(error);
    expect(gqlMock).toHaveBeenCalledTimes(1);
    expect(gqlMock.mock.calls[0][2]).toMatchObject({ password: 'pw', mfaCode: '123456' });
    expect(boundArguments(gqlMock.mock.calls[0][1])).toMatchObject({ password: 'password', mfaCode: 'mfaCode' });
  });
});
