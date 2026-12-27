// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Form, Link, useLoaderData, useNavigation } from 'react-router-dom';
import { ProviderError, type ProviderClient, segment } from './provider';
import { Fields } from './ui';
import { Button } from './components/ui/button';
import { HiddenField } from './components/ui/fields';
import type { Instance } from './contract.generated';

export function canReview({ mode, connected, stale, desiredGeneration, binding }: Instance) {
  return mode === 'discovered' && connected === true && stale === false && desiredGeneration > 0 &&
    Boolean(binding.clusterId && binding.enrollmentUid && binding.instanceUid && binding.instanceName);
}

export async function loadPlan(
  { client, signal }: { client: ProviderClient; signal: AbortSignal },
  id: string,
  project: string,
) {
  const instance = await client.getInstance(id, signal);
  if (instance.id !== id || !canReview(instance)) {
    throw new ProviderError('staleBinding');
  }
  const { binding } = instance;
  const plan = await client.planAdoption(binding, signal);
  if (plan.action !== 'adopt' || plan.mode !== 'observeOnly' || plan.project !== project ||
      plan.expectedGeneration !== instance.desiredGeneration ||
      (instance.spec?.imageVersion !== undefined && plan.release !== instance.spec.imageVersion) ||
      plan.binding.clusterId !== binding.clusterId || plan.binding.instanceName !== binding.instanceName ||
      plan.binding.instanceUid !== binding.instanceUid || plan.binding.enrollmentUid !== binding.enrollmentUid) {
    throw new ProviderError('staleBinding');
  }
  if (!Number.isFinite(Date.parse(plan.expiresAt)) || !/^[0-9a-f]{64}$/.test(plan.digest)) {
    throw new ProviderError('unavailable');
  }
  return { id, plan };
}

export function PlanReview() {
  const { t, i18n } = useTranslation();
  const { plan, id } = useLoaderData<typeof loadPlan>();
  const navigation = useNavigation();
  const expires = Date.parse(plan.expiresAt);
  const expiration = new Date(expires).toLocaleString(i18n.language, { dateStyle: 'medium', timeStyle: 'long' });
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setTimeout(() => setNow(Date.now()), Math.max(0, expires - Date.now()));
    return () => window.clearTimeout(timer);
  }, [expires]);
  const areas = (values?: string[]) => values ? values.join(', ') || t('none') : t('health.unknown');
  return (
    <>
      <Link className="link block w-fit text-sm" to={`/projects/${segment(plan.project)}/instances/${segment(id)}`}>
        {plan.binding.instanceName}
      </Link>
      <h1>{t('plan')}</h1>
      <section className="panel p-6">
        <h2>{t('modes.observeOnly')}</h2>
        <p className="my-3 text-sm text-muted-foreground">{t('observeOnly')}</p>
        {now >= expires && <p role="status" className="text-warning">{t('expired')}</p>}
        <Fields rows={[
          [t('expires'), <time dateTime={plan.expiresAt}>{expiration}</time>],
          [t('digest'), <code>{plan.digest}</code>],
          [t('projectId'), plan.project],
          [t('cluster'), plan.binding.clusterId],
          [t('instance'), plan.binding.instanceName],
          [t('instanceUid'), plan.binding.instanceUid],
          [t('enrollmentUid'), plan.binding.enrollmentUid],
          [t('generation'), plan.expectedGeneration],
          [t('release'), plan.release],
          [t('areas'), areas(plan.resolvedAreas)],
          [t('missing'), areas(plan.areaDiff?.missing)],
          [t('additional'), areas(plan.areaDiff?.additional)],
        ]} />
        {now < expires && (
          <Form method="post" className="mt-5">
            <HiddenField name="digest" value={plan.digest} />
            <Button type="submit" disabled={navigation.state !== 'idle'}>{t('accept')}</Button>
          </Form>
        )}
      </section>
    </>
  );
}
